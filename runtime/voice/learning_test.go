package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newLearningTest(t *testing.T) *learningMode {
	t.Helper()
	mode, err := loadLearning(".")
	if err != nil {
		t.Fatal(err)
	}
	mode.summaryPath = filepath.Join(t.TempDir(), "notes", "学习摘要.jsonl")
	t.Cleanup(func() {
		mode.mu.Lock()
		defer mode.mu.Unlock()
		mode.finishLocked()
	})
	return mode
}

func TestLearningRoundAndReview(t *testing.T) {
	mode := newLearningTest(t)
	ctx := context.Background()
	unexpectedModel := func(context.Context, []learningMessage) (learningReply, error) {
		t.Fatal("local choices and hints must not request a model response")
		return learningReply{}, nil
	}
	step := func(id uint64, text string, ask learningAsk) learningResult {
		t.Helper()
		result, handled := mode.route(ctx, id, text, false, ask)
		if !handled {
			t.Fatalf("learning dialogue %d escaped its route", id)
		}
		return result
	}

	if _, handled := mode.route(ctx, 1, "我们聊海龟", false, unexpectedModel); handled {
		t.Fatal("ordinary conversation triggered a learning round")
	}
	start := step(1, "你好夏普，一起找证据！", unexpectedModel)
	if start.state != learningContinues || !strings.Contains(start.spoken, "海龟，还是鲸鲨") {
		t.Fatalf("unexpected opening: %#v", start)
	}
	if result := step(1, "我想要海龟。", unexpectedModel); result.spoken != mode.cards[0].Opening {
		t.Fatalf("unexpected card: %#v", result)
	}
	for i := range mode.cards[0].Hints {
		result := step(1, "我不知道。", unexpectedModel)
		if !strings.Contains(result.spoken, mode.cards[0].Hints[i]) || countQuestions(result.spoken) != 1 {
			t.Fatalf("bad hint %d: %s", i, result.spoken)
		}
	}
	if result := step(1, "我不会", unexpectedModel); !strings.Contains(result.spoken, mode.cards[0].Facts[0]) ||
		!strings.HasSuffix(result.spoken, mode.cards[0].Example) {
		t.Fatalf("explanation after two hints missing: %s", result.spoken)
	}
	marker := "我刚才猜错了，我会用录像看看它有没有浮上来。"
	ask := func(ctx context.Context, messages []learningMessage) (learningReply, error) {
		if messages[len(messages)-1].Content != marker || !strings.Contains(messages[0].Content, "fisheries.noaa.gov") {
			t.Fatal("the verified card or current hypothesis did not reach the model")
		}
		return learningReply{Comment: "录像能让我们看到前后发生的事",
			Question: "你要在录像里找什么线索", Progress: "ok", Method: "revise"}, nil
	}
	if result := step(1, marker, ask); countQuestions(result.spoken) != 1 {
		t.Fatalf("not a single question: %s", result.spoken)
	}
	if result := step(1, "不玩了！", unexpectedModel); result.state != dialogueEnded || mode.round != nil {
		t.Fatal("child could not end the session")
	}
	durable, err := os.ReadFile(mode.summaryPath)
	if err != nil {
		t.Fatal(err)
	}
	var summary map[string]string
	if err := json.Unmarshal(durable, &summary); err != nil || len(summary) != 4 ||
		summary["主题"] != "海龟" || summary["方法"] != "修正想法" ||
		summary["复习点"] != mode.cards[0].Review || bytes.Contains(durable, []byte(marker)) {
		t.Fatalf("unexpected durable summary: %s, %v", durable, err)
	}
	// A delayed packet from a finished lesson must stay off the adult route.
	step(1, "我还在吗", unexpectedModel)
	step(2, "一起找证据", unexpectedModel)
	if result := step(2, "海龟", unexpectedModel); result.spoken != mode.cards[0].Review {
		t.Fatalf("expected review first: %s", result.spoken)
	}
}

func TestLearningStopsAtLimitAndOnError(t *testing.T) {
	mode := newLearningTest(t)
	ctx := context.Background()
	oneQuestion := func(context.Context, []learningMessage) (learningReply, error) {
		return learningReply{Progress: "ok", Question: "还有什么可以观察", Method: "reason"}, nil
	}
	mode.route(ctx, 8, "一起找证据", false, oneQuestion)
	mode.route(ctx, 8, "鲸鲨", false, oneQuestion)
	for i := 0; i < maxLearningReplies; i++ {
		out, handled := mode.route(ctx, 8, "名字还不能证明", false, oneQuestion)
		if !handled || (out.state == dialogueEnded) != (i == maxLearningReplies-1) {
			t.Fatalf("wrong turn limit at %d", i)
		}
	}
	mode.route(ctx, 9, "一起找证据", false, oneQuestion)
	mode.route(ctx, 9, "第一个", false, oneQuestion)
	failedModel := func(context.Context, []learningMessage) (learningReply, error) {
		return learningReply{}, errors.New("test outage")
	}
	result, handled := mode.route(ctx, 9, "再说一次", false, failedModel)
	if !handled || result.state != dialogueEnded || mode.round != nil {
		t.Fatal("model error left the learning conversation open")
	}
	mode.route(ctx, 10, "一起找证据", false, oneQuestion)
	result, handled = mode.route(ctx, 10, "", true, oneQuestion)
	if !handled || result.state != dialogueEnded {
		t.Fatal("idle timeout did not close learning")
	}
	mode.route(ctx, 11, "一起找证据", false, oneQuestion)
	mode.mu.Lock()
	mode.round.deadline = time.Now().Add(-time.Second)
	mode.mu.Unlock()
	result, handled = mode.route(ctx, 11, "第一个", false, oneQuestion)
	if !handled || result.state != dialogueEnded || mode.round != nil {
		t.Fatal("expired session still accepted more learning")
	}
}

func TestLearningRejectsExtraQuestions(t *testing.T) {
	if _, ok := formatLearningReply(learningReply{Comment: "你看见了吗？", Question: "你看见了什么"}); ok {
		t.Fatal("accepted two questions")
	}
	if result, ok := formatLearningReply(learningReply{Comment: "可以继续观察", Question: "你在图上看到什么？"}); !ok ||
		result != "可以继续观察。你在图上看到什么？" {
		t.Fatalf("unexpected single question: %s", result)
	}
}

func TestDialogueHeaders(t *testing.T) {
	var data bytes.Buffer
	binary.Write(&data, binary.BigEndian, uint32(512))
	id, size, err := readDialogueHeader(&data)
	if err != nil || id != 0 || size != 512 {
		t.Fatalf("legacy header: %d %d %v", id, size, err)
	}
	binary.Write(&data, binary.BigEndian, dialogueProtocol)
	binary.Write(&data, binary.BigEndian, uint64(27))
	binary.Write(&data, binary.BigEndian, abortDialogue)
	id, size, err = readDialogueHeader(&data)
	if err != nil || id != 27 || size != abortDialogue {
		t.Fatalf("versioned header: %d %d %v", id, size, err)
	}
}

func countQuestions(s string) int {
	return strings.Count(s, "？") + strings.Count(s, "?")
}
