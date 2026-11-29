package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixtureTime = "2026-11-25T01:30:00Z"

func fixtureConfig(t *testing.T) config {
	t.Helper()
	root := t.TempDir()
	cfg := config{Journal: filepath.Join(root, "voice-turns.jsonl"),
		Usage: filepath.Join(root, "voice-usage.jsonl"), StateDir: filepath.Join(root, "state"),
		Workspace: filepath.Join(root, "workspace")}
	if err := os.Mkdir(cfg.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, cfg.Journal, "")
	return cfg
}

func mustWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func msg(id, role, value string) string {
	e := event{TurnID: id, Role: role, Text: value, Time: fixtureTime}
	data, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	return string(data) + "\n"
}

func simpleClassifier(ctx context.Context, turns []turn, topics map[string]*topic) ([]entry, error) {
	result := make([]entry, 0, len(turns))
	for _, item := range turns {
		result = append(result, entry{TurnID: item.ID, Title: "灯具采购", Kind: "用户决定",
			Summary: "用户选定暖色灯具。", Files: []string{"notes/catalogue.md", "notes/fake.md", "../secret", "notes/escaped"}})
	}
	return result, nil
}

func TestIncrementalArchivePreservesOriginalAndLinks(t *testing.T) {
	cfg := fixtureConfig(t)
	mustWrite(t, filepath.Join(cfg.Workspace, "notes", "catalogue.md"), "灯具清单")
	mustWrite(t, filepath.Join(cfg.Workspace, "notes", "fake.md"), "不在源文字中")
	mustWrite(t, filepath.Join(filepath.Dir(cfg.Workspace), "secret"), "外部文件")
	if err := os.Symlink(filepath.Join(filepath.Dir(cfg.Workspace), "secret"),
		filepath.Join(cfg.Workspace, "notes", "escaped")); err != nil {
		t.Fatal(err)
	}
	one := msg("101", "user", "第一轮暂未答复。") +
		msg("102", "user", "按 notes/catalogue.md 选暖色。notes/escaped 不是附件。") +
		msg("102", "assistant", "已记下。")
	waiting := msg("103", "user", "下轮继续。")
	mustWrite(t, cfg.Journal, one+waiting+`{"partial":`)
	a := archivist{Config: cfg, Classify: simpleClassifier}
	initial, err := a.run(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if initial.Archived != 1 || initial.Skipped != 1 ||
		initial.Cursor.Offset != int64(len(one)) || initial.Cursor.TurnID != "102" {
		t.Fatalf("incorrect initial progress %+v", initial.Cursor)
	}
	index := mustRead(t, filepath.Join(cfg.Workspace, "memory", "archive", "index.md"))
	if !strings.Contains(index, "灯具采购") {
		t.Fatal("missing topic index")
	}
	for _, topic := range initial.Topics {
		raw := mustRead(t, filepath.Join(cfg.Workspace, "memory", "archive", "topics", topic.ID+".md"))
		if !strings.Contains(raw, "../../../notes/catalogue.md") || strings.Contains(raw, "fake.md") ||
			strings.Contains(raw, "notes/escaped") || !strings.Contains(raw, "../turns/102.md") {
			t.Fatal("file provenance check failed")
		}
	}
	if !strings.Contains(mustRead(t, filepath.Join(cfg.Workspace, "memory", "archive", "turns", "102.md")), "按 notes/catalogue.md") {
		t.Fatal("raw turn rendering missing")
	}
	eventual := one + waiting + msg("103", "assistant", "会继续。")
	mustWrite(t, cfg.Journal, eventual)
	final, err := a.run(context.Background(), "2026-11-25T09")
	if err != nil {
		t.Fatal(err)
	}
	if final.Archived != 2 || final.Cursor.TurnID != "103" || len(final.Topics) != 1 ||
		mustRead(t, cfg.Journal) != eventual {
		t.Fatal("incremental run changed old source or duplicated the topic")
	}
	var hit bytes.Buffer
	if err := lookup(cfg, &hit, "灯具"); err != nil || !strings.Contains(hit.String(), "灯具采购") {
		t.Fatal("lookup failed", err)
	}
	if ready, err := status(cfg, "101"); err != nil || ready.Ready {
		t.Fatal("incomplete turn passed compaction gate", err)
	}
	if ready, err := status(cfg, "103"); err != nil || !ready.Ready || ready.Pending {
		t.Fatal("completed turn not ready", err)
	}
	var marker committedMarker
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(cfg.StateDir, "committed.json"))), &marker); err != nil ||
		marker.TurnID != "103" || marker.Offset != int64(len(eventual)) {
		t.Fatalf("incorrect committed marker %+v", marker)
	}
}

func TestRetryAfterPublishFailureUsesPreparedBatch(t *testing.T) {
	cfg := fixtureConfig(t)
	mustWrite(t, cfg.Journal, msg("202", "user", "选暖色。")+msg("202", "assistant", "好。"))
	bad := filepath.Join(cfg.Workspace, "memory", "archive", "topics")
	mustWrite(t, bad, "模拟目录不可用")
	calls := 0
	a := archivist{Config: cfg, Classify: func(ctx context.Context, turns []turn, topics map[string]*topic) ([]entry, error) {
		calls++
		return simpleClassifier(ctx, turns, topics)
	}}
	if _, err := a.run(context.Background(), ""); err == nil {
		t.Fatal("expected publication error")
	}
	if s, err := status(cfg, "202"); err != nil || s.Ready || !s.Pending || s.Offset != 0 {
		t.Fatal("failed publication advanced cursor", s, err)
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	updated, err := a.run(context.Background(), "")
	if err != nil || updated.Archived != 1 || calls != 1 {
		t.Fatal("recovery must use prepared work", updated.Archived, calls, err)
	}
	if s, err := status(cfg, "202"); err != nil || !s.Ready || s.Pending {
		t.Fatal("commit did not settle", s, err)
	}
	if _, err := a.run(context.Background(), ""); err != nil || calls != 1 {
		t.Fatal("nothing new should be sent after restart", calls, err)
	}
}

func TestRecoveryAfterProgressBeforeMarker(t *testing.T) {
	cfg := fixtureConfig(t)
	raw := msg("301", "user", "选定。") + msg("301", "assistant", "好。")
	mustWrite(t, cfg.Journal, raw)
	a := archivist{Config: cfg, Classify: simpleClassifier}
	state, err := a.run(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cfg.StateDir, "committed.json")); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(cfg.StateDir, "pending.json"), prepared{To: state}); err != nil {
		t.Fatal(err)
	}
	a.Classify = nil
	if _, err := a.run(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, filepath.Join(cfg.StateDir, "committed.json")); !strings.Contains(got, `"turn_id":"301"`) {
		t.Fatal("lost committed marker")
	}
	mustWrite(t, cfg.Journal, strings.Replace(raw, "好。", "坏。", 1))
	if _, err := status(cfg, "301"); err == nil {
		t.Fatal("modified source was accepted")
	}
}

func TestThresholdChecksCompletedTurnAndIgnoresOtherUsage(t *testing.T) {
	cfg := fixtureConfig(t)
	mustWrite(t, cfg.Journal, msg("401", "user", "第一问。")+msg("401", "assistant", "已回答。")+msg("402", "user", "尚未回答。"))
	mustWrite(t, cfg.Usage, `{"event":"model","turn_id":"401","usage":{"prompt_tokens":127950,"completion_tokens":50}}
{"event":"model","turn_id":"402","usage":{"prompt_tokens":200000,"completion_tokens":0}}
{"event":"web_search","turn_id":"401","usage":{"prompt_tokens":200000,"completion_tokens":420}}`+"\n")
	got, err := status(cfg, "")
	if err != nil || !got.ThresholdReached || got.ThresholdTurn != "401" || got.ThresholdTokens != 128000 {
		t.Fatal("threshold not based on full settled turn", got, err)
	}
	if got := scheduledSlot(time.Date(2026, 11, 25, 0, 59, 0, 0, time.UTC)); got != "" {
		t.Fatal("scheduled before 09:00 Taipei")
	}
	if got := scheduledSlot(time.Date(2026, 11, 25, 8, 0, 0, 0, time.UTC)); got != "2026-11-25T16" {
		t.Fatal("scheduled slot mismatch", got)
	}
}

func TestDeepSeekJSONAndCredentialMaskWithSyntheticFixture(t *testing.T) {
	secret := "sk-fixture-only-0123456789"
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(body, []byte(secret)) ||
			!bytes.Contains(body, []byte("json_object")) ||
			r.Header.Get("Authorization") != "Bearer synthetic-test-key" {
			t.Error("request formatting or credential redaction failed")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"entries\":[{\"turn_id\":\"501\",\"kind\":\"普通讨论\",\"topic_title\":\"合成测试\",\"summary\":\"这是测试记录。\",\"files\":[]}]}"}}]}`)
	}))
	defer s.Close()
	d := deepSeek{Client: s.Client(), URL: s.URL, Key: "synthetic-test-key"}
	got, err := d.classify(context.Background(), []turn{{ID: "501", User: secret, Assistant: "合成答复"}}, nil)
	if err != nil || calls != 1 || len(got) != 1 || got[0].Title != "合成测试" {
		t.Fatal("synthetic vendor protocol failed", got, calls, err)
	}
}
