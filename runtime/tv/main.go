package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	base        = "/data/zsk-smart-speaker/tv-control"
	adbPath     = "/system/bin/adb"
	program     = "/data/zsk-smart-speaker/bin/sharp-tv-mcp"
	model       = "KKHi3751V551E"
	tvShell     = "CLASSPATH=/data/local/tmp/zsk-sharp-tv.jar app_process /system/bin SharpTv"
	irApp       = "/data/data/cn.local.sharpremote"
	irSocket    = "@zsk.sharp.remote.v1"
	voiceConfig = "/data/zsk-smart-speaker/voice/local.json"
	mcpAddress  = "127.0.0.1:18810"
)

var (
	hdmiPattern = regexp.MustCompile("^HDMI[12]$")
	sourceText  = regexp.MustCompile("^[[:upper:][:digit:]_]{1,40}$")
)

type noArgs struct{}
type powerArgs struct {
	ReplyMode string `json:"reply_mode,omitempty" jsonschema:"单项明确语音操作用 direct，复合请求或需要工具结果时省略"`
}
type adbArgs struct {
	Command string `json:"command" jsonschema:"在已登记的康佳电视上执行的 ADB shell 命令"`
}
type powerJobArgs struct {
	ID string `json:"id" jsonschema:"电视开关机技能返回的操作编号"`
}
type inputArgs struct {
	Input     string `json:"input" jsonschema:"目标输入源 HDMI1 或 HDMI2"`
	ReplyMode string `json:"reply_mode,omitempty" jsonschema:"单项明确语音操作用 direct，其他请求省略"`
}
type result struct {
	Verified   bool        `json:"verified"`
	Outcome    string      `json:"outcome"`
	Screen     string      `json:"screen,omitempty"`
	Input      string      `json:"input,omitempty"`
	Target     string      `json:"target,omitempty"`
	Error      string      `json:"error,omitempty"`
	Pending    string      `json:"pending,omitempty"`
	Output     string      `json:"output,omitempty"`
	ADBOffline bool        `json:"adb_offline,omitempty"`
	Audio      *audioState `json:"audio,omitempty"`
	App        *tvApp      `json:"app,omitempty"`
	Apps       []tvApp     `json:"apps,omitempty"`
}

func fail(outcome, message string) result {
	return result{Outcome: outcome, Error: message}
}

func readPrivate(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0007 != 0 || info.Size() > 4096 {
		return nil, errors.New("unexpected private configuration file")
	}
	return io.ReadAll(io.LimitReader(file, 4097))
}

func authorization() (string, error) {
	raw, err := readPrivate(voiceConfig)
	if err != nil {
		return "", err
	}
	var config struct {
		Token string `json:"local_token"`
	}
	if json.Unmarshal(raw, &config) != nil || len(config.Token) < 32 {
		return "", errors.New("invalid local authentication configuration")
	}
	return "Bearer " + config.Token, nil
}

type television struct {
	address string
	mac     string
}

func settings() (television, error) {
	rawAddr, err := readPrivate(filepath.Join(base, "address"))
	if err != nil {
		return television{}, err
	}
	addr, err := netip.ParseAddrPort(strings.TrimSpace(string(rawAddr)))
	if err != nil || !addr.Addr().Is4() || !addr.Addr().IsPrivate() || addr.Port() != 5555 {
		return television{}, errors.New("invalid private television ADB address")
	}
	rawMAC, err := readPrivate(filepath.Join(base, "identity"))
	if err != nil {
		return television{}, err
	}
	mac, err := net.ParseMAC(strings.TrimSpace(string(rawMAC)))
	if err != nil || len(mac) != 6 {
		return television{}, errors.New("missing verified television identity")
	}
	return television{address: addr.String(), mac: mac.String()}, nil
}

func adbCommand(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, adbPath, args...)
	command.Env = append(os.Environ(),
		"ANDROID_ADB_SERVER_PORT=15039",
		"ADB_VENDOR_KEYS=/data/sbm303sh-easytier/.android/adbkey",
	)
	command.WaitDelay = 300 * time.Millisecond
	return command
}

func adb(parent context.Context, limit time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	command := adbCommand(ctx, args...)
	raw, err := command.CombinedOutput()
	output := strings.TrimSpace(strings.ReplaceAll(string(raw), "\r", ""))
	if ctx.Err() != nil {
		return output, ctx.Err()
	}
	return output, err
}

func (t television) shell(ctx context.Context, limit time.Duration, command string) (string, error) {
	return adb(ctx, limit, "-s", t.address, "shell", command)
}

func (t television) ready(ctx context.Context) result {
	out, _ := adb(ctx, 1800*time.Millisecond, "-s", t.address, "get-state")
	if out != "device" {
		_, _ = adb(ctx, 2200*time.Millisecond, "connect", t.address)
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return fail("unreachable", "电视 ADB 连接超时")
		}
	}
	out, err := t.shell(ctx, 2200*time.Millisecond, `getprop ro.product.device; for f in /sys/class/net/wlan0/address /sys/class/net/eth0/address; do if [ -r "$f" ]; then cat "$f"; fi; done`)
	identity := strings.Fields(out)
	if err != nil || len(identity) < 2 {
		return fail("unreachable", "ADB 暂不可用，电视电源和输入源状态未知")
	}
	matches := false
	for _, observed := range identity[1:] {
		matches = matches || strings.EqualFold(observed, t.mac)
	}
	if identity[0] != model || !matches {
		return fail("unexpected_device", "这个地址上的设备与登记的康佳电视身份不符")
	}
	return result{Verified: true, Outcome: "device_confirmed"}
}

func lookup(output, key string) string {
	prefix := key + "="
	for _, line := range strings.Split(output, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func currentScreen(ctx context.Context, tv television) result {
	out, err := tv.shell(ctx, 2500*time.Millisecond,
		"dumpsys power | grep 'Display Power: state='")
	if err == nil {
		_, state, found := strings.Cut(out, "Display Power: state=")
		state = strings.TrimSpace(state)
		if found && (state == "ON" || state == "OFF" || state == "DOZE" || state == "DOZE_SUSPEND") {
			return result{Verified: true, Outcome: "screen_read", Screen: state}
		}
	}
	return fail("state_unavailable", "电视 ADB 可用，但未读到显示电源状态")
}

func sourceAction(ctx context.Context, tv television, target string) result {
	command := tvShell + " read"
	if target != "" {
		command = tvShell + " select " + target
	}
	out, err := tv.shell(ctx, 4500*time.Millisecond, command)
	source := lookup(out, "SHARP_TV_SOURCE")
	if err != nil || !sourceText.MatchString(source) || source == "UNKNOWN" {
		return fail("source_unavailable", "没有读到可确认的电视输入源")
	}
	if target == "" {
		return result{Verified: true, Outcome: "input_read", Input: source}
	}
	outcome := lookup(out, "SHARP_TV_RESULT")
	if source == target && (outcome == "confirmed" || outcome == "already_selected") {
		return result{Verified: true, Outcome: outcome, Input: source, Target: target}
	}
	return result{Outcome: "not_confirmed", Input: source, Target: target, Error: "电视回读未确认目标输入源"}
}

func irUID() (uint32, uint32, error) {
	info, err := os.Stat(irApp)
	if err != nil {
		return 0, 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || stat.Uid < 10000 {
		return 0, 0, errors.New("cannot identify the IR application")
	}
	return stat.Uid, stat.Gid, nil
}

func internalIR(operation string) error {
	uid, _, err := irUID()
	if err != nil || uint32(os.Geteuid()) != uid {
		return errors.New("IR sender requires the existing remote app identity")
	}
	key := byte(0x0b)
	if operation == "probe" {
		key = 0xff
	}
	conn, err := net.DialTimeout("unix", irSocket, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err = conn.Write([]byte{key}); err != nil {
		return err
	}
	var response [1]byte
	if count, err := conn.Read(response[:]); err != nil || count != 1 || response[0] != 1 {
		return errors.New("IR service did not return a success receipt")
	}
	return nil
}

func ir(ctx context.Context, operation string) error {
	uid, gid, err := irUID()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, program, "ir-child", operation)
	command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid}}
	return command.Run()
}

func serve(auth string) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "sharp-tv", Version: "1.2.0"}, nil)
	operation := make(chan struct{}, 1)
	var power powerCommands
	jobs := newPowerJobs(operation)
	withTV := func(ctx context.Context, limit time.Duration, run func(context.Context, television) result) result {
		select {
		case operation <- struct{}{}:
			defer func() { <-operation }()
		default:
			return fail("busy", "电视工具正在执行另一条命令")
		}
		tv, err := settings()
		if err != nil {
			return fail("configuration_error", "夏普上的电视地址或身份配置有误")
		}
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		return run(ctx, tv)
	}
	logResult := func(action string, reply result) result {
		log.Printf("tv_tool=%s outcome=%s verified=%t", action, reply.Outcome, reply.Verified)
		return reply
	}
	withADB := func(ctx context.Context, run func(context.Context, television) result) result {
		return withTV(ctx, 10*time.Second, func(ctx context.Context, tv television) result {
			if state := tv.ready(ctx); !state.Verified {
				return state
			}
			return run(ctx, tv)
		})
	}
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_status", Description: "通过夏普本机 ADB 读取康佳电视的屏幕电源状态。ADB 连不上时返回未知。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, result, error) {
		return nil, logResult("status", withADB(ctx, currentScreen)), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_report_status", Description: "独立查看康佳电视的屏幕状态并直接播报实读回执。需要进一步使用状态数据时，可调用 tv_status。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, result, error) {
		return nil, logResult("report_status", withADB(ctx, currentScreen)), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_get_input", Description: "向康佳电视读取当前输入源，返回电视实读值。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, result, error) {
		return nil, logResult("get_input", withADB(ctx, func(ctx context.Context, tv television) result {
			return sourceAction(ctx, tv, "")
		})), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_select_input", Description: "直接指定康佳电视的 HDMI 口，并以电视回读确认结果。已在目标源时保持原状。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input inputArgs) (*mcp.CallToolResult, result, error) {
		target := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(input.Input), " ", ""))
		if !hdmiPattern.MatchString(target) {
			return nil, fail("invalid_input", "请指定电视支持的 HDMI1 或 HDMI2"), nil
		}
		return nil, logResult("select_input", withADB(ctx, func(ctx context.Context, tv television) result {
			power := currentScreen(ctx, tv)
			if !power.Verified {
				return power
			}
			if power.Screen != "ON" {
				return fail("screen_not_on", fmt.Sprintf("电视屏幕状态为 %s，尚未改变输入源", power.Screen))
			}
			return sourceAction(ctx, tv, target)
		})), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_shutdown", Description: "通过夏普直连 ADB 让康佳电视执行正常关机（svc power shutdown）。关闭已接入的康佳电视。技能只发一次，发出后直接快答并后台核查。用于可以独立回执的关电视任务。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ powerArgs) (*mcp.CallToolResult, result, error) {
		run := func(ctx context.Context, tv television, dispatched func()) result {
			if state := tv.ready(ctx); !state.Verified {
				return state
			}
			reply := shutdownWithReceipt(ctx, tv, dispatched)
			if reply.ADBOffline {
				power.lastWakeAttempt = time.Time{}
			}
			return reply
		}
		return nil, logResult("shutdown", jobs.start(ctx, "shutdown", 31*time.Second, run)), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_wake", Description: "打开已接入的康佳电视。技能确认当前状态，发出时快答并后台核查。用于可以独立回执的开电视任务。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ powerArgs) (*mcp.CallToolResult, result, error) {
		return nil, logResult("wake", jobs.start(ctx, "wake", 63*time.Second, power.wakeWithReceipt)), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_audio", Description: "读取或调整康佳电视音量与静音。read 返回当前读数供后续处理。相对增减用 adjust 和格数，技能负责读取当前值、执行和播报回读结果。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in audioArgs) (*mcp.CallToolResult, result, error) {
		return nil, logResult("audio", withADB(ctx, func(ctx context.Context, tv television) result {
			return audioAction(ctx, tv, in)
		})), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_apps", Description: "在康佳电视查找已安装的可打开应用、查询前台应用、打开指定应用并确认前台。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, result, error) {
		return nil, logResult("apps", withADB(ctx, func(ctx context.Context, tv television) result {
			return appsAction(ctx, tv, in)
		})), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_adb_shell", Description: "通用设备工具。在夏普已登记和认证的康佳电视上执行一条 ADB shell 命令，返回实际输出。没有现成技能时可以用它查接口或执行操作。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in adbArgs) (*mcp.CallToolResult, result, error) {
		command := strings.TrimSpace(in.Command)
		if command == "" || len(command) > 2048 || strings.ContainsRune(command, 0) {
			return nil, fail("invalid_command", "请提供有效的电视 ADB shell 命令"), nil
		}
		return nil, logResult("adb_shell", withADB(ctx, func(ctx context.Context, tv television) result {
			out, err := tv.shell(ctx, 6*time.Second, command)
			runes := []rune(out)
			if len(runes) > 8000 {
				out = string(runes[:8000]) + "\n[输出已截断]"
			}
			if err != nil {
				return result{Outcome: "adb_command_failed", Error: err.Error(), Output: out}
			}
			return result{Outcome: "adb_command_completed", Verified: true, Output: out}
		})), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "tv_power_result", Description: "用操作编号查看电视开关机技能的后台核查结果。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in powerJobArgs) (*mcp.CallToolResult, result, error) {
		job, ok := jobs.get(in.ID)
		if !ok {
			return nil, fail("receipt_unavailable", "未找到该电视操作的回执"), nil
		}
		if !job.Done {
			return nil, result{Outcome: "pending", Pending: in.ID}, nil
		}
		return nil, job.Result, nil
	})
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /power-jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(auth), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		job, ok := jobs.get(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(job)
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(auth), []byte(r.Header.Get("Authorization"))) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		transport.ServeHTTP(w, r)
	})
	listener, err := net.Listen("tcp4", mcpAddress)
	if err != nil {
		return err
	}
	log.Print("SHARP_TV_MCP_READY")
	return (&http.Server{Handler: mux, ReadHeaderTimeout: 4 * time.Second}).Serve(listener)
}

func run() error {
	if len(os.Args) == 3 && os.Args[1] == "ir-child" && (os.Args[2] == "probe" || os.Args[2] == "send") {
		return internalIR(os.Args[2])
	}
	if os.Geteuid() != 0 || len(os.Args) != 2 {
		return errors.New("TV tool must start through the phone's maintenance entry")
	}
	switch os.Args[1] {
	case "ir-check":
		return ir(context.Background(), "probe")
	case "register":
		return register()
	case "check":
		return check()
	case "serve":
		auth, err := authorization()
		if err != nil {
			return err
		}
		return serve(auth)
	default:
		return errors.New("unexpected TV tool entry")
	}
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
