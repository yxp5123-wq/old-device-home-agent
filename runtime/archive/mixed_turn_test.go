package main

import (
	"context"
	"fmt"
	"testing"
)

func TestMixedTurnIDsUseJournalOrderAndKeepOriginalRecords(t *testing.T) {
	cfg := fixtureConfig(t)
	ctx := context.Background()
	const initialID = "1000"
	const webID = "a0123456789bcdef0123456789bcdef0"
	const laterVoiceID = "403"
	const nextWebID = "b0123456789bcdef0123456789bcdef0"
	pair := func(id string) string {
		return msg(id, "user", "请查状态。") + msg(id, "assistant", "收到。")
	}
	usage := func(id string) string {
		return fmt.Sprintf(`{"event":"model","turn_id":%q,"usage":{"prompt_tokens":128000}}`+"\n", id)
	}
	older := pair(initialID)
	mustWrite(t, cfg.Journal, older)
	a := archivist{Config: cfg, Classify: simpleClassifier}
	if _, err := a.run(ctx, ""); err != nil {
		t.Fatal(err)
	}
	mixed := older + pair(webID)
	mustWrite(t, cfg.Journal, mixed)
	mustWrite(t, cfg.Usage, usage(initialID)+usage(webID)+usage(nextWebID))
	current, err := status(cfg, "")
	if err != nil || current.ThresholdTurn != webID {
		t.Fatalf("web turn following a numeric cursor was missed: %+v, %v", current, err)
	}
	if state, err := status(cfg, webID); err != nil || state.Ready {
		t.Fatalf("uncommitted web turn accepted: %+v, %v", state, err)
	}
	result, err := a.run(ctx, "2026-11-30T06")
	if err != nil || result.Archived != 2 || result.Cursor.TurnID != webID {
		t.Fatalf("mixed archive did not commit: %+v, %v", result.Cursor, err)
	}
	for _, id := range []string{initialID, webID} {
		if state, err := status(cfg, id); err != nil || !state.Ready {
			t.Fatalf("committed turn %s not ready: %+v, %v", id, state, err)
		}
	}
	mixed += pair(laterVoiceID) + msg(nextWebID, "user", "等待回复。")
	mustWrite(t, cfg.Journal, mixed)
	mustWrite(t, cfg.Usage, usage(initialID)+usage(webID)+usage(laterVoiceID)+usage(nextWebID))
	current, err = status(cfg, "")
	if err != nil || current.ThresholdTurn != laterVoiceID {
		t.Fatalf("threshold included archived or unfinished events: %+v, %v", current, err)
	}
	if _, err := status(cfg, "../invalid"); err == nil {
		t.Fatal("invalid turn ID was accepted")
	}
	if got := mustRead(t, cfg.Journal); got != mixed {
		t.Fatal("the original journal was changed")
	}
}
