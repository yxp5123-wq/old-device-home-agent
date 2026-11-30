package main

import (
	"bytes"
	"context"
	"net"
	"strings"
	"time"
)

const shutdownCommand = "echo SHARP_TV_SHUTDOWN_DISPATCH; svc power shutdown"

func (t television) portOpen(ctx context.Context) bool {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", t.address)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func pause(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func shutdownDispatchFailure(output string) result {
	if strings.Contains(output, "SecurityException") ||
		strings.Contains(output, "Failed to shutdown") ||
		strings.Contains(output, "not found") {
		return fail("shutdown_rejected", "电视端未接受正常关机指令")
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "SHARP_TV_SHUTDOWN_DISPATCH" {
			return result{}
		}
	}
	return fail("shutdown_dispatch_unconfirmed", "无法确认电视收到关机指令")
}

// shutdownOutput sees the marker as soon as adb writes it, even if the shell
// stays open while the television shuts down.
type shutdownOutput struct {
	buffer bytes.Buffer
	sent   chan<- struct{}
	seen   bool
}

func (o *shutdownOutput) Write(data []byte) (int, error) {
	n, err := o.buffer.Write(data)
	if !o.seen && shutdownDispatchFailure(o.buffer.String()).Outcome == "" {
		o.seen = true
		o.sent <- struct{}{}
	}
	return n, err
}

func shutdownWithReceipt(ctx context.Context, tv television, dispatched func()) result {
	shellCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	sent := make(chan struct{}, 1)
	finished := make(chan string, 1)
	go func() {
		out := &shutdownOutput{sent: sent}
		cmd := adbCommand(shellCtx, "-s", tv.address, "shell", shutdownCommand)
		cmd.Stdout, cmd.Stderr = out, out
		_ = cmd.Run()
		finished <- out.buffer.String()
	}()
	return awaitShutdown(ctx, tv.portOpen, sent, finished, dispatched, time.Second, 3*time.Second)
}

func awaitShutdown(ctx context.Context, probe func(context.Context) bool, sent <-chan struct{},
	finished <-chan string, dispatched func(), interval, offlineFor time.Duration,
) result {
	select {
	case <-sent:
	case output := <-finished:
		if r := shutdownDispatchFailure(output); r.Outcome != "" {
			return r
		}
		finished = nil
	case <-ctx.Done():
		return fail("shutdown_dispatch_unconfirmed", "无法确认电视收到关机指令")
	}
	if dispatched != nil {
		dispatched()
	}

	var offlineSince time.Time
	for ctx.Err() == nil {
		select {
		case output := <-finished:
			if r := shutdownDispatchFailure(output); r.Outcome != "" {
				return r
			}
			finished = nil
		default:
		}
		if probe(ctx) {
			offlineSince = time.Time{}
		} else if offlineSince.IsZero() {
			offlineSince = time.Now()
		} else if time.Since(offlineSince) >= offlineFor && ctx.Err() == nil {
			return result{Outcome: "shutdown_offline", ADBOffline: true}
		}
		if !pause(ctx, interval) {
			break
		}
	}
	return fail("shutdown_unconfirmed", "已向电视提交正常关机指令，ADB 离线尚未确认")
}

func (t television) bootComplete(ctx context.Context) bool {
	out, err := t.shell(ctx, 2*time.Second, "getprop sys.boot_completed")
	return err == nil && out == "1"
}

type powerCommands struct {
	// Calls are serialized by the MCP server, including across tool names.
	lastWakeAttempt time.Time
}

func (p *powerCommands) wake(ctx context.Context, tv television) result {
	return p.wakeWithReceipt(ctx, tv, nil)
}

func (p *powerCommands) wakeWithReceipt(ctx context.Context, tv television, dispatched func()) result {
	status := tv.ready(ctx)
	canEmit := false
	alreadyOn := false
	if status.Verified {
		screen := currentScreen(ctx, tv)
		alreadyOn = screen.Verified && screen.Screen == "ON" && tv.bootComplete(ctx)
		if screen.Verified {
			switch screen.Screen {
			case "OFF", "DOZE", "DOZE_SUSPEND":
				canEmit = true
			}
		}
	} else if status.Outcome == "unexpected_device" {
		return status
	} else {
		canEmit = !tv.portOpen(ctx)
	}
	if alreadyOn {
		p.lastWakeAttempt = time.Time{}
		return result{Verified: true, Outcome: "already_on", Screen: "ON"}
	}
	if err := ctx.Err(); err != nil {
		return fail("wake_unconfirmed", "还未确认电视亮屏")
	}

	sent := false
	var emitErr error
	if canEmit && time.Since(p.lastWakeAttempt) >= 65*time.Second {
		p.lastWakeAttempt = time.Now()
		emitErr = ir(ctx, "send")
		sent = true
		if emitErr == nil && dispatched != nil {
			dispatched()
		}
	}
	for ctx.Err() == nil {
		if tv.portOpen(ctx) {
			status := tv.ready(ctx)
			if status.Outcome == "unexpected_device" {
				return status
			}
			if status.Verified {
				screen := currentScreen(ctx, tv)
				if screen.Verified && screen.Screen == "ON" && tv.bootComplete(ctx) {
					p.lastWakeAttempt = time.Time{}
					return result{Verified: true, Outcome: "wake_confirmed", Screen: "ON"}
				}
			}
		}
		if !pause(ctx, 1800*time.Millisecond) {
			break
		}
	}
	if sent && emitErr == nil {
		return fail("wake_unconfirmed", "夏普已发一次红外，尚未确认电视亮屏")
	}
	if sent && emitErr != nil {
		return fail("wake_unconfirmed", "红外发射回执缺失，尚未确认电视亮屏")
	}
	return fail("wake_unconfirmed", "尚未确认电视亮屏")
}
