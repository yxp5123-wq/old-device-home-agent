package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

const (
	api          = "https://api.deepseek.com"
	localSocket  = "@zsk.sharp.voice.v1"
	picoURL      = "ws://127.0.0.1:18794/pico/ws"
	modelListen  = "127.0.0.1:18795"
	realSession  = "sharp-voice"
	maxRecording = 40 * 16000 * 2
)

type settings struct {
	AppUID     uint32 `json:"app_uid"`
	LocalToken string `json:"local_token"`
	CAPath     string `json:"ca_path"`
	StateDir   string `json:"state_dir"`
}

type voiceServer struct {
	config   settings
	key      string
	cloud    *http.Client
	tls      *tls.Config
	usage    *os.File
	journal  *os.File
	turnID   atomic.Value
	mode     atomic.Value
	turnLock chan struct{}
	learning *learningMode
}

func main() {
	if err := run(); err != nil {
		log.Printf("sharp-voice: %v", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) == 2 && os.Args[1] == "receipt-hook" {
		return runReceiptHook(os.Stdin, os.Stdout)
	}
	if len(os.Args) == 2 && os.Args[1] == "prepare-search" && os.Geteuid() == 0 {
		return prepareSearchConfigs()
	}
	if len(os.Args) < 3 || os.Getuid() != 9999 {
		return errors.New("expected UID 9999 and serve or smoke plus settings file")
	}
	raw, err := os.ReadFile(os.Args[2])
	if err != nil {
		return err
	}
	var cfg settings
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	if cfg.AppUID < 10000 || len(cfg.LocalToken) < 32 {
		return errors.New("invalid local identity")
	}
	roots, err := os.ReadFile(cfg.CAPath)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(roots) {
		return errors.New("empty trusted CA bundle")
	}
	tlsConfig := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	server := &voiceServer{config: cfg, tls: tlsConfig, turnLock: make(chan struct{}, 1),
		cloud: &http.Client{
			Transport:     &http.Transport{TLSClientConfig: tlsConfig, DialContext: dialProvider},
			Timeout:       55 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	server.mode.Store("off")
	server.turnID.Store("")
	if os.Args[1] == "search-check" && len(os.Args) == 3 {
		return server.checkSearch()
	}
	sysKey, err := bufio.NewReader(io.LimitReader(os.Stdin, 1024)).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	server.key = strings.TrimSpace(sysKey)
	_ = os.Stdin.Close()
	if len(server.key) < 12 || strings.ContainsAny(server.key, " \r\n\t") {
		return errors.New("API credential unavailable")
	}
	if os.Args[1] == "search-serve" && len(os.Args) == 3 {
		return server.serveSearch()
	}
	if os.Args[1] == "smoke" {
		return server.smoke(os.Args[3:])
	}
	if os.Args[1] != "serve" || len(os.Args) != 3 {
		return errors.New("unknown command")
	}

	server.learning, err = loadLearning(filepath.Dir(filepath.Dir(cfg.StateDir)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Print("LEARNING_ASSETS_INVALID")
	}
	server.usage, err = os.OpenFile(filepath.Join(cfg.StateDir, "voice-usage.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer server.usage.Close()
	server.journal, err = os.OpenFile(filepath.Join(cfg.StateDir, "voice-turns.jsonl"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer server.journal.Close()
	listener, err := net.Listen("tcp4", modelListen)
	if err != nil {
		return err
	}
	defer listener.Close()
	socket, err := net.ListenUnix("unix", &net.UnixAddr{Name: localSocket, Net: "unix"})
	if err != nil {
		return err
	}
	defer socket.Close()
	proxy := &http.Server{Handler: http.HandlerFunc(server.proxyModel), ReadHeaderTimeout: 5 * time.Second}
	go proxy.Serve(listener)
	defer proxy.Close()
	log.Print("READY")
	for {
		connection, err := socket.AcceptUnix()
		if err != nil {
			return err
		}
		if !matchesApp(connection, cfg.AppUID) {
			connection.Close()
			continue
		}
		select {
		case server.turnLock <- struct{}{}:
			go func() {
				defer func() { <-server.turnLock }()
				defer connection.Close()
				if err := server.handleTurn(connection); err != nil {
					log.Printf("VOICE_ERROR %v", err)
					_ = sendFrame(connection, 3, nil)
				}
			}()
		default:
			connection.Close()
		}
	}
}

func matchesApp(c *net.UnixConn, uid uint32) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	match := false
	err = raw.Control(func(fd uintptr) {
		peer, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		match = e == nil && peer != nil && peer.Uid == uid
	})
	return err == nil && match
}

func sendFrame(w io.Writer, kind byte, data []byte) error {
	header := [5]byte{kind}
	binary.BigEndian.PutUint32(header[1:], uint32(len(data)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := w.Write(data)
	return err
}

func readDialogueHeader(input io.Reader) (uint64, uint32, error) {
	var size uint32
	if err := binary.Read(input, binary.BigEndian, &size); err != nil {
		return 0, 0, err
	}
	if size != dialogueProtocol {
		return 0, size, nil
	}
	var dialogue uint64
	if err := binary.Read(input, binary.BigEndian, &dialogue); err != nil {
		return 0, 0, err
	}
	if dialogue == 0 {
		return 0, 0, errors.New("invalid dialogue identity")
	}
	if err := binary.Read(input, binary.BigEndian, &size); err != nil {
		return 0, 0, err
	}
	return dialogue, size, nil
}

func (v *voiceServer) handleTurn(conn *net.UnixConn) (turnErr error) {
	start := time.Now()
	_ = conn.SetDeadline(start.Add(110 * time.Second))
	dialogue, size, err := readDialogueHeader(conn)
	if err != nil {
		return err
	}
	if dialogue != 0 && v.learning != nil {
		defer func() {
			if turnErr != nil {
				v.learning.end(dialogue)
			}
		}()
	}
	if dialogue != 0 && size == abortDialogue {
		if v.learning != nil {
			v.learning.end(dialogue)
		}
		return sendFrame(conn, 4, nil)
	}
	if size > maxRecording || size%2 != 0 {
		return errors.New("invalid command audio length")
	}
	audio := make([]byte, size)
	if _, err := io.ReadFull(conn, audio); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 105*time.Second)
	defer cancel()
	go func() {
		var unused [1]byte
		_, _ = conn.Read(unused[:])
		cancel()
	}()
	mode := v.readMode()
	v.mode.Store(mode)
	v.turnID.Store(strconv.FormatInt(start.UnixNano(), 10))
	defer v.turnID.Store("")
	if size == 0 {
		if handled, err := v.learningTurn(ctx, conn, dialogue, "", true); handled {
			return err
		}
		return v.idleHangup(ctx, conn)
	}
	text, duration, err := v.transcribe(ctx, audio)
	if err != nil {
		return err
	}
	log.Printf("ASR_DONE ms=%d duration_ms=%d", time.Since(start).Milliseconds(), duration)
	v.record(map[string]any{"event": "asr", "duration_ms": duration, "mode": mode})
	if commandText(text) == "你好夏普" {
		return sendFrame(conn, 2, nil)
	}
	if handled, err := v.learningTurn(ctx, conn, dialogue, text, false); handled {
		return err
	}
	if isHangup(text) {
		log.Print("DIALOGUE_HANGUP")
		return sendFrame(conn, 4, nil)
	}
	return v.replyToTranscript(ctx, conn, text, start)
}

func (v *voiceServer) replyToTranscript(ctx context.Context, output io.Writer, text string, start time.Time) error {
	if err := v.writeEvent(v.journal, map[string]any{"role": "user", "text": text}); err != nil {
		return fmt.Errorf("save transcript: %w", err)
	}
	var responseBytes int
	deliver := func(pcm []byte) error {
		if responseBytes == 0 {
			log.Printf("FIRST_PCM ms=%d", time.Since(start).Milliseconds())
		}
		responseBytes += len(pcm)
		return sendFrame(output, 1, pcm)
	}
	answer, endListening, err := v.conversation(ctx, text, realSession, deliver)
	if answer != "" {
		if archiveErr := v.writeEvent(v.journal, map[string]any{"role": "assistant", "text": answer}); archiveErr != nil {
			return fmt.Errorf("save answer: %w", archiveErr)
		}
	}
	if err != nil {
		return err
	}
	if responseBytes == 0 {
		return errors.New("empty synthesized answer")
	}
	log.Printf("VOICE_DONE pcm_bytes=%d ms=%d", responseBytes, time.Since(start).Milliseconds())
	return finishVoiceTurn(output, endListening)
}

func commandText(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
}

func isHangup(text string) bool {
	switch commandText(text) {
	case "挂断", "挂断电话", "挂电话", "请挂断", "请挂断电话", "结束对话", "结束通话",
		"关闭", "关闭对话", "退下", "闭嘴", "停下", "停一下", "停止", "停止播报", "别说了", "退出对话":
		return true
	default:
		return false
	}
}

func (v *voiceServer) idleHangup(ctx context.Context, conn *net.UnixConn) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	phrases := make(chan string, 1)
	phrases <- "我先挂断了。"
	close(phrases)
	if err := v.synthesize(ctx, phrases, func(pcm []byte) error {
		return sendFrame(conn, 1, pcm)
	}); err != nil {
		log.Printf("DIALOGUE_IDLE_PROMPT %v", err)
	}
	return sendFrame(conn, 2, nil)
}

func (v *voiceServer) readMode() string {
	raw, _ := os.ReadFile(filepath.Join(v.config.StateDir, "voice-effort"))
	choice := strings.TrimSpace(string(raw))
	if choice == "low" || choice == "high" {
		return choice
	}
	return "off"
}

func (v *voiceServer) record(fields map[string]any) {
	if v.usage != nil && v.writeEvent(v.usage, fields) != nil {
		log.Print("usage_write_failed")
	}
}

func (v *voiceServer) writeEvent(file *os.File, fields map[string]any) error {
	fields["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	fields["turn_id"] = v.turnID.Load().(string)
	line, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if _, err = file.Write(append(line, '\n')); err != nil {
		return err
	}
	return file.Sync()
}

func (v *voiceServer) post(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+v.key)
	req.Header.Set("Content-Type", contentType)
	return v.cloud.Do(req)
}

func wave(pcm []byte) []byte {
	b := make([]byte, 44+len(pcm))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(pcm)))
	copy(b[44:], pcm)
	var peakRMS float64
	for start := 0; start+640 <= len(pcm); start += 640 {
		var squares float64
		for i := start; i < start+640; i += 2 {
			value := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
			squares += value * value
		}
		peakRMS = math.Max(peakRMS, math.Sqrt(squares/320))
	}
	if peakRMS >= 25 && peakRMS < 1000 {
		gain := math.Min(12, 1000/peakRMS)
		for i := 0; i < len(pcm); i += 2 {
			value := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) * gain
			binary.LittleEndian.PutUint16(b[44+i:], uint16(int16(math.Max(-32768, math.Min(32767, value)))))
		}
	}
	return b
}

func (v *voiceServer) transcribe(ctx context.Context, pcm []byte) (string, int, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "command.wav")
	if err != nil {
		return "", 0, err
	}
	if _, err = file.Write(wave(pcm)); err != nil {
		return "", 0, err
	}
	if err = form.Close(); err != nil {
		return "", 0, err
	}
	r, err := v.post(ctx, "/v1/tools/asr", form.FormDataContentType(), &body)
	if err != nil {
		return "", 0, fmt.Errorf("ASR request: %w", err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return "", 0, fmt.Errorf("ASR HTTP %d", r.StatusCode)
	}
	var asr struct {
		Text     string `json:"text"`
		Duration int    `json:"duration_ms"`
	}
	if err = json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&asr); err != nil {
		return "", 0, err
	}
	asr.Text = strings.TrimSpace(asr.Text)
	if asr.Text == "" {
		return "", asr.Duration, errors.New("empty transcription")
	}
	return asr.Text, asr.Duration, nil
}

func (v *voiceServer) proxyModel(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	expect := "Bearer " + v.config.LocalToken
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(expect)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	var payload map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&payload); err != nil || payload == nil {
		http.Error(w, "invalid payload", 400)
		return
	}
	if payload["stream"] == true {
		payload["stream_options"] = map[string]bool{"include_usage": true}
	}
	mode := v.mode.Load().(string)
	if mode == "off" {
		payload["thinking"] = map[string]string{"type": "disabled"}
		delete(payload, "reasoning_effort")
	} else {
		payload["thinking"] = map[string]string{"type": "enabled"}
		payload["reasoning_effort"] = mode
	}
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "invalid payload", 400)
		return
	}
	upstream, err := v.post(r.Context(), "/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Print("MODEL_TRANSPORT_ERROR")
		http.Error(w, "model unavailable", 502)
		return
	}
	defer upstream.Body.Close()
	if upstream.StatusCode != 200 {
		log.Printf("MODEL_HTTP %d", upstream.StatusCode)
		http.Error(w, "model provider error", upstream.StatusCode)
		return
	}
	media := upstream.Header.Get("Content-Type")
	w.Header().Set("Content-Type", media)
	if !strings.Contains(media, "text/event-stream") {
		raw, err := io.ReadAll(io.LimitReader(upstream.Body, 8<<20))
		if err != nil {
			http.Error(w, "model read failed", 502)
			return
		}
		v.recordUsage(raw, mode)
		_, _ = w.Write(raw)
		return
	}
	reader := bufio.NewReader(upstream.Body)
	flusher := w.(http.Flusher)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				v.recordUsage(bytes.TrimSpace(data), mode)
			}
			if _, writeErr := w.Write(line); writeErr != nil {
				return
			}
			flusher.Flush()
		}
		if err != nil {
			return
		}
	}
}

func (v *voiceServer) recordUsage(raw []byte, mode string) {
	var result struct {
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(raw, &result) == nil && len(result.Usage) > 0 && string(result.Usage) != "null" {
		v.record(map[string]any{"event": "model", "mode": mode, "usage": result.Usage})
		log.Printf("MODEL_USAGE mode=%s %s", mode, result.Usage)
	}
}

type picoEvent struct {
	Kind    string `json:"type"`
	Session string `json:"session_id"`
	Payload struct {
		Content     string          `json:"content"`
		Kind        string          `json:"kind"`
		MessageID   string          `json:"message_id"`
		Placeholder bool            `json:"placeholder"`
		Thought     bool            `json:"thought"`
		Context     json.RawMessage `json:"context_usage"`
	} `json:"payload"`
}

func (v *voiceServer) conversation(ctx context.Context, request, session string, audio func([]byte) error) (string, bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	header := http.Header{"Authorization": []string{"Bearer " + v.config.LocalToken}}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, res, err := dialer.DialContext(ctx, picoURL+"?session_id="+session, header)
	if err != nil {
		if res != nil {
			res.Body.Close()
			return "", false, fmt.Errorf("Pico gateway HTTP %d", res.StatusCode)
		}
		return "", false, fmt.Errorf("Pico gateway: %w", err)
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopClose()
	conn.SetReadLimit(1 << 20)
	payload := map[string]any{"content": request, "voice_receipts": true}
	if err = conn.WriteJSON(map[string]any{
		"type": "message.send", "session_id": session,
		"id":      strconv.FormatInt(time.Now().UnixNano(), 10),
		"payload": payload,
	}); err != nil {
		return "", false, err
	}

	phrases := make(chan string, 64)
	synthesized := make(chan error, 1)
	go func() {
		err := v.synthesize(ctx, phrases, audio)
		synthesized <- err
		if err != nil {
			cancel()
		}
	}()
	answer, receipts, err := readAnswer(conn, session, phrases)
	close(phrases)
	if err != nil {
		cancel()
	}
	voiceErr := <-synthesized
	if voiceErr != nil && (err == nil || !errors.Is(voiceErr, context.Canceled)) {
		return answer, false, voiceErr
	}
	if err != nil {
		return answer, false, err
	}
	for _, receipt := range receipts {
		if receipt.Pending == "" {
			continue
		}
		if notice := v.waitTVPower(ctx, receipt.Pending, receipt.Notice, receipt.Success); notice != "" {
			additional := make(chan string, 1)
			additional <- notice
			close(additional)
			if err := v.synthesize(ctx, additional, audio); err != nil {
				return answer, false, err
			}
			answer += "\n" + notice
		}
	}
	return answer, len(receipts) == 1 && receipts[0].End, nil
}

func readAnswer(conn *websocket.Conn, session string, phrases chan<- string) (string, []skillReceipt, error) {
	var current, spoken, messageID string
	var delivered []skillReceipt
	queue := func(value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil
		}
		select {
		case phrases <- value:
			return nil
		default:
			return errors.New("answer exceeds speech queue")
		}
	}
	finish := func() (string, []skillReceipt, error) {
		parts := make([]string, 0, len(delivered)+1)
		for _, r := range delivered {
			parts = append(parts, r.Text)
		}
		if current != "" {
			parts = append(parts, current)
		}
		rest, _ := strings.CutPrefix(current, spoken)
		return strings.Join(parts, "\n"), delivered, queue(rest)
	}
	for {
		var event picoEvent
		if err := conn.ReadJSON(&event); err != nil {
			return "", nil, err
		}
		if event.Kind == "error" {
			return "", nil, errors.New("Pico returned an error")
		}
		if event.Session != session {
			continue
		}
		p := event.Payload
		if event.Kind == "voice_turn.done" {
			for i := range delivered {
				delivered[i].End = false
			}
			if !strings.HasPrefix(p.Content, spoken) {
				spoken = ""
			}
			current = p.Content
			return finish()
		}
		if event.Kind == "tool_receipts.done" {
			if len(delivered) > 0 {
				current, spoken = "", ""
				return finish()
			}
			return "", nil, errors.New("skill turn ended without a receipt")
		}
		if event.Kind == "message.delete" && p.MessageID == messageID {
			current, spoken, messageID = "", "", ""
			continue
		}
		if (event.Kind != "message.create" && event.Kind != "message.update") || p.Thought || p.Placeholder || p.Kind != "" || p.Content == "" {
			continue
		}
		if receipt, ok := parseSkillReceipt(p.Content); ok {
			delivered = append(delivered, receipt)
			if err := queue(receipt.Text); err != nil {
				return "", nil, err
			}
			continue
		}
		if p.MessageID != messageID {
			current, spoken, messageID = "", "", p.MessageID
		}
		current = p.Content
		rest, consistent := strings.CutPrefix(current, spoken)
		if !consistent {
			return "", nil, errors.New("Pico revised spoken text")
		}
		for cut := speechBoundary(rest); cut > 0; cut = speechBoundary(rest) {
			if err := queue(rest[:cut]); err != nil {
				return "", nil, err
			}
			spoken += rest[:cut]
			rest = rest[cut:]
		}
	}
}

func speechBoundary(s string) int {
	count := 0
	for i, r := range s {
		count++
		if strings.ContainsRune("。！？!?\n", r) || count >= 65 && strings.ContainsRune("，、；,;", r) || count >= 180 {
			return i + len(string(r))
		}
	}
	return 0
}

func (v *voiceServer) synthesize(ctx context.Context, phrases <-chan string, deliver func([]byte) error) error {
	var first string
	select {
	case <-ctx.Done():
		return ctx.Err()
	case value, ok := <-phrases:
		if !ok {
			return nil
		}
		first = value
	}
	dialer := websocket.Dialer{TLSClientConfig: v.tls, NetDialContext: dialProvider, HandshakeTimeout: 12 * time.Second}
	auth := http.Header{"Authorization": []string{"Bearer " + v.key}}
	ws, res, err := dialer.DialContext(ctx, "wss://api.deepseek.com/v1/tools/tts?voice_id=stella&format=pcm", auth)
	if err != nil {
		if res != nil {
			res.Body.Close()
			return fmt.Errorf("TTS WebSocket HTTP %d", res.StatusCode)
		}
		return fmt.Errorf("TTS WebSocket: %w", err)
	}
	defer ws.Close()
	ws.SetReadLimit(1 << 20)
	closeOnCancel := context.AfterFunc(ctx, func() { ws.Close() })
	defer closeOnCancel()
	done := make(chan struct{})
	defer close(done)
	send := make(chan error, 1)
	go func() {
		chars := 0
		write := func(text string) error {
			for _, r := range text {
				chars++
				if unicode.Is(unicode.Han, r) {
					chars++
				}
			}
			_ = ws.SetWriteDeadline(time.Now().Add(7 * time.Second))
			return ws.WriteJSON(map[string]string{"event": "text", "text": text})
		}
		if err := write(first); err != nil {
			send <- err
			ws.Close()
			return
		}
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case phrase, ok := <-phrases:
				if !ok {
					_ = ws.SetWriteDeadline(time.Now().Add(7 * time.Second))
					err := ws.WriteJSON(map[string]string{"event": "finish_text"})
					if err == nil {
						v.record(map[string]any{"event": "tts", "estimated_billed_chars": chars})
					}
					send <- err
					if err != nil {
						ws.Close()
					}
					return
				}
				if err := write(phrase); err != nil {
					send <- err
					ws.Close()
					return
				}
			}
		}
	}()
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			select {
			case writeErr := <-send:
				if writeErr != nil {
					return fmt.Errorf("TTS send: %w", writeErr)
				}
			default:
			}
			return fmt.Errorf("TTS receive: %w", err)
		}
		if kind == websocket.BinaryMessage && len(data) > 0 {
			if len(data)%2 != 0 {
				return errors.New("TTS odd PCM byte count")
			}
			for len(data) > 0 {
				n := min(len(data), 32768)
				if err := deliver(data[:n]); err != nil {
					return err
				}
				data = data[n:]
			}
		}
		if kind == websocket.TextMessage {
			var notice struct {
				Event string `json:"event"`
				Code  string `json:"code"`
			}
			if json.Unmarshal(data, &notice) == nil && notice.Event == "finish" {
				if notice.Code != "success" {
					return errors.New("TTS did not finish successfully")
				}
				return nil
			}
		}
	}
}

func (v *voiceServer) smoke(args []string) error {
	if len(args) != 2 {
		return errors.New("smoke expects raw PCM path and test code")
	}
	pcm, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 105*time.Second)
	defer cancel()
	transcript, _, err := v.transcribe(ctx, pcm)
	if err != nil {
		return err
	}
	if !strings.Contains(transcript, "小米粥") {
		return errors.New("smoke ASR phrase mismatch")
	}
	log.Print("SMOKE_ASR_OK")
	bytes := 0
	audio := func(pcm []byte) error { bytes += len(pcm); return nil }
	session := "sharp-integration-smoke"
	answer, _, err := v.conversation(ctx, transcript+" 本条是测试，先答原问题，再记住校验数字 "+args[1]+"，用两句回答。", session, audio)
	if err != nil {
		return err
	}
	if answer == "" || bytes == 0 {
		return errors.New("smoke initial answer empty")
	}
	log.Printf("SMOKE_FIRST_TURN pcm_bytes=%d", bytes)
	bytes = 0
	answer, _, err = v.conversation(ctx, "刚才请你记住的校验数字是什么？只回答数字。", session, audio)
	if err != nil {
		return err
	}
	if !strings.Contains(answer, args[1]) || bytes == 0 {
		return errors.New("smoke context result mismatch")
	}
	log.Printf("SMOKE_FOLLOWUP pcm_bytes=%d", bytes)
	return nil
}
