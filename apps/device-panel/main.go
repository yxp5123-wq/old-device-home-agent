package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	commandUID    = 19997
	serverSocket  = "/data/zsk-smart-speaker/terminal/device/socket"
	androidSocket = "@zsk.sharp.device.android.v1"
	torchBase     = "/sys/class/leds/led:flash_torch/"
	torchNode     = torchBase + "brightness"
	triggerNode   = torchBase + "trigger"
	maxPhoto      = 8 * 1024 * 1024
)

type request struct {
	Op      string `json:"op"`
	Name    string `json:"name,omitempty"`
	Level   int    `json:"level,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
}

type status struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Bytes int    `json:"bytes,omitempty"`
}

func isPeer(conn *net.UnixConn, allowed ...uint32) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	err = raw.Control(func(fd uintptr) {
		cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if err == nil {
			for _, uid := range allowed {
				ok = ok || uid == cred.Uid
			}
		}
	})
	return err == nil && ok
}

func dial(address string) (*net.UnixConn, error) {
	conn, err := net.DialTimeout("unix", address, time.Second)
	if err != nil {
		return nil, err
	}
	return conn.(*net.UnixConn), nil
}

func readHeader(reader *bufio.Reader) ([]byte, status, error) {
	var state status
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return nil, state, err
	}
	err = json.Unmarshal(line, &state)
	if state.Bytes < 0 || state.Bytes > maxPhoto || (!state.OK && state.Bytes != 0) {
		err = errors.New("invalid device response length")
	}
	return line, state, err
}

type torch struct {
	mu         sync.Mutex
	timer      *time.Timer
	generation uint64
	trigger    string
	active     bool
}

func currentBrightness() (int, error) {
	value, err := os.ReadFile(torchNode)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(value)))
}

func writeBrightness(level int) error {
	return writeLED(torchNode, strconv.Itoa(level))
}

func writeLED(path, value string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(file, value)
	return errors.Join(err, file.Close())
}

func selectedTrigger() (string, error) {
	data, err := os.ReadFile(triggerNode)
	if err != nil {
		return "", err
	}
	for _, value := range strings.Fields(string(data)) {
		if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
			return value[1 : len(value)-1], nil
		}
	}
	return "", errors.New("cannot read torch trigger")
}

func (t *torch) turnOff(original string) error {
	if err := writeBrightness(0); err != nil {
		return err
	}
	selected, err := selectedTrigger()
	if err != nil {
		return err
	}
	if selected != original {
		if err := writeLED(triggerNode, original); err != nil {
			return err
		}
	}
	t.active = false
	return nil
}

func (t *torch) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.timer != nil {
		t.timer.Stop()
	}
	if t.active {
		if err := t.turnOff(t.trigger); err != nil {
			fmt.Fprintln(os.Stderr, "torch shutdown:", err)
		}
	}
}

func (t *torch) set(level, seconds int) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if level < 0 || level > 200 || (level > 0 && (seconds < 1 || seconds > 3600)) {
		return 0, errors.New("torch expects brightness 1–200 and duration 1–3600 seconds, or off")
	}
	if !t.active {
		trigger, err := selectedTrigger()
		if err != nil {
			return 0, err
		}
		t.trigger = trigger
	}
	if level == 0 {
		if err := t.turnOff(t.trigger); err != nil {
			return 0, err
		}
	} else {
		if err := writeBrightness(level); err != nil {
			return 0, err
		}
		t.active = true
	}
	t.generation++
	if t.timer != nil {
		t.timer.Stop()
	}
	if level > 0 {
		generation := t.generation
		t.timer = time.AfterFunc(time.Duration(seconds)*time.Second, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.generation == generation {
				if err := t.turnOff(t.trigger); err != nil {
					fmt.Fprintln(os.Stderr, "torch auto-off:", err)
				}
			}
		})
	}
	return currentBrightness()
}

func handle(conn *net.UnixConn, appUID uint32, light *torch) {
	defer conn.Close()
	if !isPeer(conn, 0, commandUID) {
		return
	}
	_ = conn.SetDeadline(time.Now().Add(9 * time.Second))
	err := serveRequest(conn, appUID, light)
	if err != nil {
		_ = json.NewEncoder(conn).Encode(status{Error: err.Error()})
	}
}

func serveRequest(conn *net.UnixConn, appUID uint32, light *torch) error {
	line, err := bufio.NewReaderSize(conn, 512).ReadSlice('\n')
	if err != nil {
		return err
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return err
	}
	switch req.Op {
	case "torch", "torch-status":
		var level int
		if req.Op == "torch" {
			level, err = light.set(req.Level, req.Seconds)
		} else {
			level, err = currentBrightness()
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(conn).Encode(map[string]any{
			"ok": true, "brightness": level, "maximum": 200, "seconds": req.Seconds,
		})
	case "sensors", "sensor", "cameras", "photo", "battery":
	default:
		return errors.New("unknown device operation")
	}
	app, err := dial(androidSocket)
	if err != nil {
		return fmt.Errorf("Android device service unavailable: %w", err)
	}
	defer app.Close()
	if !isPeer(app, appUID) {
		return errors.New("unexpected Android device service identity")
	}
	_ = app.SetDeadline(time.Now().Add(8 * time.Second))
	if err := json.NewEncoder(app).Encode(req); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(app, 8192)
	header, state, err := readHeader(reader)
	if err != nil {
		return err
	}
	if _, err = conn.Write(header); err != nil {
		return nil
	}
	if state.Bytes > 0 {
		_, _ = io.CopyN(conn, reader, int64(state.Bytes))
	}
	return nil
}

func serve(appUID uint32) error {
	if os.Getuid() != 0 || appUID < 10000 || appUID == commandUID {
		return errors.New("device service needs root and the Android application's UID")
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: serverSocket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chown(serverSocket, 0, commandUID); err != nil {
		return err
	}
	if err := os.Chmod(serverSocket, 0660); err != nil {
		return err
	}
	var light torch
	defer light.close()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	go func() {
		<-signals
		listener.Close()
	}()
	fmt.Println("SHARP_DEVICE_READY")
	for {
		conn, err := listener.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		handle(conn, appUID, &light)
	}
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "expected Android application UID")
		os.Exit(2)
	}
	uid, err := strconv.ParseUint(os.Args[1], 10, 32)
	if err == nil {
		err = serve(uint32(uid))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
