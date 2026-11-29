package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	dialogueProtocol   = uint32(0x53565032)
	abortDialogue      = ^uint32(0)
	dialogueStateFrame = 5
	dialogueEnded      = 0
	learningContinues  = 2
	maxLearningReplies = 5
	learningDuration   = 5 * time.Minute
)

type learningCard struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Aliases []string `json:"aliases"`
	Facts   []string `json:"facts"`
	Sources []string `json:"sources"`
	Opening string   `json:"opening"`
	Hints   []string `json:"hints"`
	Example string   `json:"example"`
	Review  string   `json:"review"`
}

type learningMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type learningSummary struct {
	Date   string `json:"日期"`
	Topic  string `json:"主题"`
	Method string `json:"方法"`
	Review string `json:"复习点"`
}

type learningReply struct {
	Comment  string `json:"comment"`
	Question string `json:"question"`
	Progress string `json:"progress"`
	Method   string `json:"method"`
}

type learningResult struct {
	spoken string
	state  byte
}

type learningRound struct {
	dialogue    uint64
	started     time.Time
	deadline    time.Time
	timer       *time.Timer
	choices     [2]int
	reviewFirst bool
	card        *learningCard
	messages    []learningMessage
	replies     int
	hints       int
	method      string
}

type learningMode struct {
	mu          sync.Mutex
	skill       string
	cards       []learningCard
	summaryPath string
	round       *learningRound
	finished    uint64
}

func loadLearning(root string) (*learningMode, error) {
	dir := filepath.Join(root, "learning")
	skill, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "cards.json"))
	if err != nil {
		return nil, err
	}
	var cards []learningCard
	if err := json.Unmarshal(data, &cards); err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(skill)) == "" || len(cards) != 4 {
		return nil, errors.New("learning assets are incomplete")
	}
	seen := make(map[string]bool)
	for _, card := range cards {
		if card.ID == "" || seen[card.ID] || card.Title == "" || len(card.Aliases) == 0 ||
			len(card.Facts) < 2 || len(card.Facts) > 3 || len(card.Sources) == 0 ||
			len(card.Hints) != 2 || card.Opening == "" || card.Example == "" || card.Review == "" {
			return nil, errors.New("invalid learning card")
		}
		seen[card.ID] = true
	}
	return &learningMode{skill: string(skill), cards: cards, summaryPath: filepath.Join(
		root, "main", ".picoclaw", "workspace", "notes", "学习摘要.jsonl")}, nil
}

func learningCommand(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			return -1
		}
		return r
	}, text)
}

func startLearning(text string) bool {
	switch strings.TrimPrefix(learningCommand(text), "你好夏普") {
	case "一起找证据", "开始一起找证据", "请一起找证据":
		return true
	}
	return false
}

func stopLearning(text string) bool {
	switch strings.TrimPrefix(learningCommand(text), "我") {
	case "不玩了", "结束学习", "今天就到这里":
		return true
	}
	return isHangup(text)
}

func (m *learningMode) previousCard() (int, bool) {
	f, err := os.Open(m.summaryPath)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	reader := bufio.NewScanner(f)
	var last learningSummary
	for reader.Scan() {
		var line learningSummary
		if json.Unmarshal(reader.Bytes(), &line) == nil && line.Topic != "" {
			last = line
		}
	}
	for i, card := range m.cards {
		if card.Title == last.Topic {
			return i, true
		}
	}
	return 0, false
}

func (m *learningMode) saveSummary(summary learningSummary) error {
	if err := os.MkdirAll(filepath.Dir(m.summaryPath), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(m.summaryPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	return json.NewEncoder(file).Encode(summary)
}

func (m *learningMode) finishLocked() {
	round := m.round
	if round == nil {
		return
	}
	m.round = nil
	m.finished = round.dialogue
	round.timer.Stop()
	if round.card == nil || round.replies == 0 {
		return
	}
	method := round.method
	if method == "" {
		method = "本轮未观察到"
	}
	summary := learningSummary{
		Date:  round.started.In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02"),
		Topic: round.card.Title, Method: method, Review: round.card.Review,
	}
	if err := m.saveSummary(summary); err != nil {
		logLearning("LEARNING_SUMMARY_SAVE_FAILED")
	}
}

func (m *learningMode) end(dialogue uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.round != nil && m.round.dialogue == dialogue {
		m.finishLocked()
	}
}

func (m *learningMode) selectCard(round *learningRound, text string) (int, bool) {
	word := learningCommand(text)
	for _, prefix := range []string{"我想聊", "我想选", "我想看", "我想要", "我选", "我要", "我们聊", "讲讲"} {
		word = strings.TrimPrefix(word, prefix)
	}
	word = strings.TrimSuffix(word, "吧")
	for choice, index := range round.choices {
		for _, alias := range m.cards[index].Aliases {
			if word == alias {
				return index, true
			}
		}
		if choice == 0 && (word == "第一个" || word == "1" || word == "一") ||
			choice == 1 && (word == "第二个" || word == "2" || word == "二") {
			return index, true
		}
	}
	return 0, false
}

func (m *learningMode) questionFor(round *learningRound) string {
	return "今天想聊" + m.cards[round.choices[0]].Title + "，还是" +
		m.cards[round.choices[1]].Title + "？"
}

func learningDone(round *learningRound) learningResult {
	if round.card == nil || round.replies == 0 {
		return learningResult{"今天先到这里，下次再一起找线索。", dialogueEnded}
	}
	if round.method != "" {
		return learningResult{"刚才我们练习了" + round.method + "。今天先到这里。", dialogueEnded}
	}
	return learningResult{"今天找到了一些线索。还没弄清楚的，下次再想。", dialogueEnded}
}

func logLearning(event string) {
	// Only fixed event names belong in durable logs.
	log.Printf("%s", event)
}

type learningAsk func(context.Context, []learningMessage) (learningReply, error)

func (m *learningMode) route(ctx context.Context, dialogue uint64, text string, idle bool, ask learningAsk) (learningResult, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.round != nil && m.round.dialogue != dialogue {
		m.finishLocked()
	}
	if dialogue == 0 {
		return learningResult{}, false
	}
	if m.round == nil {
		if dialogue == m.finished {
			return learningResult{state: dialogueEnded}, true
		}
		if !startLearning(text) {
			return learningResult{}, false
		}
		previous, review := m.previousCard()
		now := time.Now()
		round := &learningRound{dialogue: dialogue, started: now, deadline: now.Add(learningDuration),
			choices: [2]int{previous, (previous + 1) % len(m.cards)}, reviewFirst: review}
		m.round = round
		round.timer = time.AfterFunc(learningDuration, func() { m.end(dialogue) })
		logLearning("LEARNING_STARTED")
		return learningResult{"好，我们开始一起找证据。" + m.questionFor(round), learningContinues}, true
	}
	round := m.round
	if idle || stopLearning(text) || !time.Now().Before(round.deadline) {
		result := learningDone(round)
		m.finishLocked()
		return result, true
	}
	if round.card == nil {
		index, ok := m.selectCard(round, text)
		if !ok {
			return learningResult{m.questionFor(round), learningContinues}, true
		}
		round.card = &m.cards[index]
		question := round.card.Opening
		if round.reviewFirst && index == round.choices[0] {
			question = round.card.Review
		}
		round.messages = []learningMessage{{Role: "assistant", Content: question}}
		return learningResult{question, learningContinues}, true
	}
	result, valid := m.learn(ctx, round, text, ask)
	if !valid {
		m.finishLocked()
		return result, true
	}
	round.replies++
	if round.replies >= maxLearningReplies || !time.Now().Before(round.deadline) {
		result = learningDone(round)
		m.finishLocked()
	}
	return result, true
}

func learningMethod(method string) string {
	switch method {
	case "observe":
		return "观察"
	case "reason":
		return "说理由"
	case "verify":
		return "想验证办法"
	case "revise":
		return "修正想法"
	default:
		return ""
	}
}

func stuckInLearning(text string) bool {
	switch learningCommand(text) {
	case "不知道", "我不知道", "不会", "我不会", "不知道呀", "我不知道呀", "想不出来", "我想不出来", "不会呀", "我不会呀", "给我个提示", "给个提示", "提示一下":
		return true
	}
	return false
}

func hintFor(round *learningRound) string {
	if round.hints >= len(round.card.Hints) {
		round.hints = 0
		return strings.Join(round.card.Facts, "") + round.card.Example
	}
	hint := round.card.Hints[round.hints]
	round.hints++
	return hint + round.card.Review
}

func formatLearningReply(reply learningReply) (string, bool) {
	comment := strings.TrimSpace(reply.Comment)
	question := strings.TrimRight(strings.TrimSpace(reply.Question), "？?")
	if question == "" || strings.ContainsAny(question+comment, "？?\r\n") ||
		utf8.RuneCountInString(comment+question) > 105 {
		return "", false
	}
	last, _ := utf8.DecodeLastRuneInString(comment)
	if comment != "" && !strings.ContainsRune("。！!", last) {
		comment += "。"
	}
	return comment + question + "？", true
}

func (m *learningMode) learn(ctx context.Context, round *learningRound, text string, ask learningAsk) (learningResult, bool) {
	round.messages = append(round.messages, learningMessage{Role: "user", Content: text})
	var say string
	if stuckInLearning(text) {
		say = hintFor(round)
	} else {
		card, _ := json.Marshal(round.card)
		rules := m.skill + "\n本轮卡片：" + string(card) +
			"\n只输出 JSON。comment 是简短回应，question 只放一个问题，progress 只能是 ok、stuck 或 outside，" +
			"method 只填孩子这句话实际展示的 observe、reason、verify、revise 或 none。" +
			"\n例如 {\"comment\":\"你说出了一个线索。\",\"question\":\"还有什么可以观察\",\"progress\":\"ok\",\"method\":\"observe\"}"
		messages := append([]learningMessage{{Role: "system", Content: rules}}, round.messages...)
		ctx, cancel := context.WithDeadline(ctx, round.deadline)
		defer cancel()
		reply, err := ask(ctx, messages)
		if err != nil {
			logLearning("LEARNING_MODEL_FAILED")
			return learningResult{"这次先到这里，我们下次再接着找证据。", dialogueEnded}, false
		}
		switch reply.Progress {
		case "outside":
			say = "这张卡片还没有这条信息。你觉得还需要找什么线索？"
		case "stuck":
			say = hintFor(round)
		case "ok":
			var valid bool
			if say, valid = formatLearningReply(reply); valid {
				round.hints = 0
				if method := learningMethod(reply.Method); method != "" {
					round.method = method
				}
			} else {
				say = hintFor(round)
			}
		default:
			say = hintFor(round)
		}
	}
	round.messages = append(round.messages, learningMessage{Role: "assistant", Content: say})
	return learningResult{say, learningContinues}, true
}

func (v *voiceServer) askLearning(ctx context.Context, messages []learningMessage) (learningReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var reply learningReply
	body, err := json.Marshal(map[string]any{
		"model": "deepseek-flash", "thinking": map[string]string{"type": "disabled"},
		"response_format": map[string]string{"type": "json_object"}, "max_tokens": 256,
		"messages": messages,
	})
	if err != nil {
		return reply, err
	}
	response, err := v.post(ctx, "/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		return reply, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("learning provider HTTP %d", response.StatusCode)
	}
	var output searchResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 128<<10)).Decode(&output); err != nil {
		return reply, err
	}
	if len(output.Usage) > 0 && string(output.Usage) != "null" {
		v.record(map[string]any{"event": "learning_model", "usage": output.Usage})
	}
	if len(output.Choices) != 1 || output.Choices[0].Finish != "stop" {
		return reply, errors.New("incomplete learning response")
	}
	if err := json.Unmarshal([]byte(output.Choices[0].Message.Content), &reply); err != nil {
		// Blank/invalid structured content falls back to the vetted card's clue.
		return learningReply{Progress: "stuck"}, nil
	}
	return reply, nil
}

func (v *voiceServer) speakLearning(ctx context.Context, w io.Writer, result learningResult, versioned bool) error {
	if result.spoken != "" {
		phrases := make(chan string, 1)
		phrases <- result.spoken
		close(phrases)
		if err := v.synthesize(ctx, phrases, func(pcm []byte) error { return sendFrame(w, 1, pcm) }); err != nil {
			return err
		}
	}
	if versioned {
		if err := sendFrame(w, dialogueStateFrame, []byte{result.state}); err != nil {
			return err
		}
	}
	return sendFrame(w, 2, nil)
}

func (v *voiceServer) learningTurn(ctx context.Context, w io.Writer, dialogue uint64, text string, idle bool) (bool, error) {
	if v.learning != nil {
		if result, ok := v.learning.route(ctx, dialogue, text, idle, v.askLearning); ok {
			return true, v.speakLearning(ctx, w, result, true)
		}
	}
	if startLearning(text) {
		spoken := "学习资料还没有就绪。请大人检查后再试。"
		if dialogue == 0 {
			spoken = "这个语音版本还没有学习入口。请大人更新后再试。"
		}
		return true, v.speakLearning(ctx, w, learningResult{spoken, dialogueEnded}, dialogue != 0)
	}
	return false, nil
}
