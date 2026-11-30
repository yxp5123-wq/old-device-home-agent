package main

import (
	"bytes"
	"context"
	"encoding/json"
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
			send("message.create", map[string]any{"content": skillReceiptMarker + `{"text":"电视音量是12。","end":true}`})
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
		if err != nil || answer != tc.want || len(receipts) != 1 || receipts[0].End == tc.multi || len(phrases) < 1 || <-phrases != "电视音量是12。" {
			t.Fatalf("answer %q, receipts %+v, error %v", answer, receipts, err)
		}
	}
}

func TestPowerWatcherReportsReadback(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"done":true,"result":{"adb_offline":true}}`, "已确认"},
		{`{"done":true,"result":{"verified":true}}`, "已确认"},
		{`{"done":true,"result":{"error":"电视拒绝了指令。"}}`, "电视拒绝了指令。"},
		{`{"done":true,"result":{}}`, "未确认"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer mock" {
				t.Error("missing authorization")
			}
			_, _ = w.Write([]byte(tc.body))
		}))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got := waitTVPowerJob(ctx, server.Client(), server.URL, "mock", "未确认", "已确认", time.Millisecond)
		cancel()
		server.Close()
		if got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}

func TestReceiptHookUsesDirectVoicePowerReadback(t *testing.T) {
	const job = "0123456789abcdef0123456789abcdef"
	const request = `{"tool":"mcp_sharp_tv_tv_shutdown","arguments":{"reply_mode":"direct"},"context":{"inbound":{"channel":"pico","raw":{"voice_receipts":"true"}}},"result":{"for_llm":"{\"outcome\":\"dispatched\",\"pending\":\"` + job + `\"}"}}`
	view := formatTVToolResult([]byte(request))
	var result struct {
		ForLLM  string `json:"for_llm"`
		ForUser string `json:"for_user"`
		Handled bool   `json:"response_handled"`
	}
	if err := json.Unmarshal(view["result"], &result); err != nil {
		t.Fatal(err)
	}
	receipt, ok := parseSkillReceipt(result.ForUser)
	if !ok || !result.Handled || !strings.Contains(result.ForLLM, job) || !receipt.End ||
		receipt.Pending != job || receipt.Text != "已发送关机指令。" || receipt.Success != "已确认电视关机。" {
		t.Fatalf("unexpected result or receipt: %+v %+v", result, receipt)
	}
	for _, alternate := range []string{
		strings.Replace(request, `"direct"`, `"continue"`, 1),
		strings.Replace(request, `"pico"`, `"cli"`, 1),
		strings.Replace(request, `"true"`, `"false"`, 1),
	} {
		if view := formatTVToolResult([]byte(alternate)); view != nil {
			t.Fatal("non-direct request changed")
		}
	}
}

func TestVoiceEndsListeningAfterAudioFrames(t *testing.T) {
	var output bytes.Buffer
	if err := sendFrame(&output, 1, []byte{0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := finishVoiceTurn(&output, true); err != nil {
		t.Fatal(err)
	}
	want := []byte{1, 0, 0, 0, 2, 0, 0, 5, 0, 0, 0, 1, 0, 2, 0, 0, 0, 0}
	if !bytes.Equal(output.Bytes(), want) {
		t.Fatalf("voice sent %v, want %v", output.Bytes(), want)
	}
	output.Reset()
	if err := finishVoiceTurn(&output, false); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.Bytes(), want[len(want)-5:]) {
		t.Fatalf("ordinary turn sent %v", output.Bytes())
	}
}
