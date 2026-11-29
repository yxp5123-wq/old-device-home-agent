package main

import (
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type hangupASR struct{}

func (hangupASR) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: 200,
		Body:       io.NopCloser(strings.NewReader(`{"text":"挂断。","duration_ms":100}`)),
		Header:     make(http.Header),
	}, nil
}

func TestHangupOnlyForStandaloneCommands(t *testing.T) {
	for command, expected := range map[string]bool{
		"挂断。": true, " 请挂断电话！ ": true, "结束通话": true,
		"挂断以后还可以继续吗？": false, "请别挂断": false,
		"你上次为什么说挂断？": false, "": false,
		"关闭。": true, "退下": true, "闭嘴！": true, "停一下": true, "别说了": true,
		"关闭电视": false, "帮我关闭灯": false, "他说闭嘴": false, "停止加热": false,
	} {
		if got := isHangup(command); got != expected {
			t.Errorf("isHangup(%q) = %v; want %v", command, got, expected)
		}
	}
}

func TestHangupResponseEndsTheConversation(t *testing.T) {
	addr := &net.UnixAddr{Name: filepath.Join(t.TempDir(), "voice"), Net: "unix"}
	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	phone, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer phone.Close()
	connection, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := phone.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	server := &voiceServer{cloud: &http.Client{Transport: hangupASR{}}}
	done := make(chan error, 1)
	go func() { done <- server.handleTurn(connection) }()
	// A two-byte PCM block is enough for the synthetic transcription.
	if _, err := phone.Write([]byte{0, 0, 0, 2, 0, 0}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 5)
	if _, err := io.ReadFull(phone, reply); err != nil {
		t.Fatal(err)
	}
	if string(reply) != string([]byte{4, 0, 0, 0, 0}) {
		t.Fatalf("expected end-of-conversation frame, got %v", reply)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
