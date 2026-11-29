package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	address     = "127.0.0.1:18797"
	endpoint    = "http://" + address + "/mcp"
	runner      = "/data/zsk-smart-speaker/terminal/run/shell.sock"
	terminalUID = 19998
	maxCommand  = 8192
	maxOutput   = 32768
)

type input struct {
	Command string `json:"command" jsonschema:"在独立 /work 运行的 POSIX shell 命令或脚本"`
}

type output struct {
	ExitCode  int    `json:"exit_code"`
	Text      string `json:"output"`
	Truncated bool   `json:"truncated"`
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	if os.Getuid() != terminalUID || os.Geteuid() != terminalUID || len(os.Args) != 2 {
		return errors.New("terminal controller requires its ordinary execution identity")
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
	_ = os.Stdin.Close()
	if err != nil {
		return err
	}
	var config struct {
		Token string `json:"local_token"`
	}
	if len(raw) > 4096 || json.Unmarshal(raw, &config) != nil || len(config.Token) < 32 {
		return errors.New("invalid terminal authentication configuration")
	}
	switch os.Args[1] {
	case "check":
		return check(config.Token)
	case "serve":
		return serve(config.Token)
	default:
		return errors.New("unknown terminal controller operation")
	}
}

func serve(token string) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "sharp-terminal", Version: "1.0.0"}, nil)
	slot := make(chan struct{}, 1)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "run_terminal",
		Description: "在夏普本地的独立工作区 terminal/ 中运行 POSIX shell，工作目录为 /work。可使用 sh、python3、ls、find、grep 等命令。设备操作用 sharp-device，查看本机设备技能或运行 sharp-device --help。每次执行最多 10 秒，返回退出状态和合并输出。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in input) (*mcp.CallToolResult, output, error) {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			return nil, output{}, errors.New("终端正在执行另一条任务")
		}
		result, err := runCommand(ctx, in.Command)
		if err != nil {
			return nil, output{}, err
		}
		return nil, result, nil
	})
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		expected := "Bearer " + token
		if subtle.ConstantTimeCompare([]byte(expected), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		transport.ServeHTTP(w, r)
	})
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	log.Print("SHARP_TERMINAL_MCP_READY")
	httpServer := http.Server{Handler: mux, ReadHeaderTimeout: 4 * time.Second}
	return httpServer.Serve(listener)
}

func runCommand(ctx context.Context, command string) (output, error) {
	if strings.TrimSpace(command) == "" || len(command) > maxCommand ||
		strings.ContainsRune(command, 0) || !utf8.ValidString(command) {
		return output{}, errors.New("传入一条有效的 UTF-8 shell 命令，长度不超过 8192 字节")
	}
	ctx, cancel := context.WithTimeout(ctx, 17*time.Second)
	defer cancel()
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", runner)
	if err != nil {
		return output{}, errors.New("工作区终端不可用")
	}
	defer conn.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer closeOnCancel()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return output{}, errors.New("无法设置终端执行时限")
	}

	var request bytes.Buffer
	_ = binary.Write(&request, binary.BigEndian, uint32(len(command)))
	request.WriteString(command)
	if _, err = io.Copy(conn, &request); err != nil {
		return output{}, errors.New("向终端提交命令失败")
	}

	var response [3]uint32
	if err = binary.Read(conn, binary.BigEndian, &response); err != nil {
		return output{}, errors.New("读取终端返回失败")
	}
	if response[1] > maxOutput {
		return output{}, errors.New("终端返回长度超出上限")
	}
	body := make([]byte, response[1])
	if _, err = io.ReadFull(conn, body); err != nil {
		return output{}, errors.New("终端输出不完整")
	}
	return output{ExitCode: int(response[0]), Text: strings.ToValidUTF8(string(body), "�"),
		Truncated: response[2] != 0}, nil
}

type authTransport string

func (token authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(req)
}

func check(token string) error {
	web := &http.Client{Timeout: 10 * time.Second}
	response, err := web.Get(endpoint)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("unexpected unauthenticated status %d", response.StatusCode)
	}
	fmt.Println("MCP_UNAUTHENTICATED_401")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "terminal-check", Version: "1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{Transport: authTransport(token)}, MaxRetries: -1,
	}, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "run_terminal" {
		return errors.New("terminal tool is missing")
	}
	call := func(command string) (output, error) {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "run_terminal", Arguments: map[string]any{"command": command},
		})
		if err != nil {
			return output{}, err
		}
		if result.IsError {
			return output{}, errors.New("terminal check returned tool error")
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return output{}, err
		}
		var o output
		if err = json.Unmarshal(raw, &o); err != nil {
			return output{}, err
		}
		return o, nil
	}

	var nonce [6]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	name := ".terminal-check-" + hex.EncodeToString(nonce[:])
	steps := []struct {
		cmd, want string
	}{
		{"pwd; ls -a -- .", "/work"},
		{"mkdir -- " + name + ` && printf '%s\n' 'printf "rows=%s\n" "$(wc -l < fixture.txt)"' > ` + name + "/count.sh && printf '%s\n' one two three > " + name + "/fixture.txt", ""},
		{"cd " + name + " && sh count.sh", "rows=3"},
		{"test ! -e /proc && test ! -e /dev/input && test ! -e /dev/mem && test ! -e /system && test ! -e /data && test ! -e ../AGENTS.md && test -z \"$(command -v ssh)\" && test -z \"$(command -v wget)\" && echo WORKSPACE_ONLY", "WORKSPACE_ONLY"},
		{"python3 -c 'import json, sqlite3, secrets; assert len(secrets.token_bytes(8)) == 8; print(json.dumps([1, 2, 3]))'", "[1, 2, 3]"},
		{"sharp-device camera list", "\"cameras\""},
		{"sharp-device torch status", "\"brightness\""},
		{"(sleep 2; echo failed > " + name + "/leak) & echo BACKGROUND_STARTED", "BACKGROUND_STARTED"},
	}
	defer call("rm -r -- " + name)
	for _, step := range steps {
		result, err := call(step.cmd)
		if err != nil {
			return err
		}
		if result.ExitCode != 0 || !strings.Contains(result.Text, step.want) {
			return fmt.Errorf("terminal fixture failed with status %d and output %q", result.ExitCode, result.Text)
		}
	}
	time.Sleep(2400 * time.Millisecond)
	result, err := call("test ! -e " + name + "/leak && echo CHILDREN_REAPED")
	if err != nil {
		return err
	}
	if result.ExitCode != 0 || !strings.Contains(result.Text, "CHILDREN_REAPED") {
		return errors.New("background process remained after terminal task")
	}
	fmt.Println("MCP_TERMINAL_OK rows=3 WORKSPACE_ONLY CHILDREN_REAPED")
	return nil
}
