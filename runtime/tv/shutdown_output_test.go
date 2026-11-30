package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestShutdownOutputDetectsDispatchWhileProcessIsStillRunning(t *testing.T) {
	const childEnv = "SHARP_TV_SHUTDOWN_OUTPUT_TEST"
	if os.Getenv(childEnv) == "child" {
		fmt.Fprintln(os.Stdout, "SHARP_TV_SHUTDOWN_DISPATCH")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestShutdownOutputDetectsDispatchWhileProcessIsStillRunning$")
	cmd.Env = append(os.Environ(), childEnv+"=child")
	mark := make(chan struct{}, 1)
	output := &shutdownOutput{sent: mark}
	cmd.Stdout, cmd.Stderr = output, output
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-mark:
		select {
		case err := <-done:
			t.Fatalf("child exited before its stdin was closed: %v", err)
		default:
		}
	case err := <-done:
		t.Fatalf("child exited before the dispatch callback: %v", err)
	case <-ctx.Done():
		_ = input.Close()
		<-done
		t.Fatal("dispatch marker was not reported while the child was active")
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
