package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSkillReceiptCanFinishOrContinueWithAnotherTool(t *testing.T) {
	for _, tc := range []struct {
		multi bool
		want  string
	}{
		{false, "电视音量是12。"},
		{true, "电视音量是12。\n已把结果存进笔记。"},
	} {
		const session = "test-session"
		upgrader := websocket.Upgrader{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			send := func(kind string, payload map[string]any) {
				_ = ws.WriteJSON(map[string]any{"type": kind, "session_id": session, "payload": payload})
			}
			send("typing.stop", nil)
			send("message.create", map[string]any{"content": skillReceiptMarker + `{"text":"电视音量是12。"}`})
			if tc.multi {
				send("message.create", map[string]any{"content": "我先存笔记。", "context_usage": map[string]any{"tokens": 100}})
				send("typing.stop", nil)
				send("voice_turn.done", map[string]any{"content": "已把结果存进笔记。"})
			} else {
				send("tool_receipts.done", nil)
			}
		}))
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		phrases := make(chan string, 4)
		answer, receipts, err := readAnswer(conn, session, phrases)
		conn.Close()
		server.Close()
		if err != nil || answer != tc.want || len(receipts) != 1 || len(phrases) < 1 || <-phrases != "电视音量是12。" {
			t.Fatalf("answer %q, receipts %+v, error %v", answer, receipts, err)
		}
	}
}

func TestPowerWatcherReportsOnlyAnomaly(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"done":true,"result":{"adb_offline":true}}`, ""},
		{`{"done":true,"result":{"verified":true}}`, ""},
		{`{"done":true,"result":{"error":"电视拒绝了指令。"}}`, "电视拒绝了指令。"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer mock" {
				t.Error("missing authorization")
			}
			_, _ = w.Write([]byte(tc.body))
		}))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got := waitTVPowerJob(ctx, server.Client(), server.URL, "mock", "未确认", time.Millisecond)
		cancel()
		server.Close()
		if got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}
