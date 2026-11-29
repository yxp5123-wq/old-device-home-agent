package main

import (
	"context"
	"testing"
	"time"
)

func TestShutdownConfirmsDuringOpenShell(t *testing.T) {
	sent := make(chan struct{}, 1)
	finished := make(chan string, 1)
	out := &shutdownOutput{sent: sent}
	_, _ = out.Write([]byte("SHARP_TV_SHUTDOWN_"))
	_, _ = out.Write([]byte("DISPATCH\n"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	acked := 0
	probes := 0
	got := awaitShutdown(ctx, func(context.Context) bool { probes++; return false },
		sent, finished, func() { acked++ }, time.Millisecond, 3*time.Millisecond)
	if !got.ADBOffline || acked != 1 || probes < 2 {
		t.Fatalf("receipt=%+v acks=%d probes=%d", got, acked, probes)
	}
}

func TestShutdownReportsRejectionAfterDispatch(t *testing.T) {
	sent := make(chan struct{}, 1)
	finished := make(chan string, 1)
	sent <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got := awaitShutdown(ctx, func(context.Context) bool { return true }, sent, finished,
		func() { finished <- "SHARP_TV_SHUTDOWN_DISPATCH\nSecurityException" },
		time.Millisecond, 3*time.Millisecond)
	if got.Outcome != "shutdown_rejected" {
		t.Fatalf("unexpected receipt: %+v", got)
	}
}

func TestPowerJobsAckOnceAndKeepWatching(t *testing.T) {
	op := make(chan struct{}, 1)
	op <- struct{}{}
	jobs := newPowerJobs(op)
	finished := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ack := jobs.run(ctx, "shutdown", time.Second, func(ctx context.Context, sent func()) result {
		sent()
		sent()
		select {
		case <-finished:
			return result{Outcome: "shutdown_offline", ADBOffline: true}
		case <-ctx.Done():
			return fail("timeout", "未确认")
		}
	})
	if ack.Outcome != "dispatched" || ack.Pending == "" {
		t.Fatalf("no early receipt: %+v", ack)
	}
	j, ok := jobs.get(ack.Pending)
	if !ok || j.Done {
		t.Fatalf("unexpected early state: %+v", j)
	}
	if len(op) != 1 {
		t.Fatal("hardware operation slot released before confirmation")
	}
	close(finished)
	for i := 0; i < 50; i++ {
		j, _ = jobs.get(ack.Pending)
		if j.Done && j.Result.ADBOffline {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("background confirmation was lost")
}
