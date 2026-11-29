package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const maxLine = 4 << 20
const maxTurns = 12

type cursor struct {
	Offset int64  `json:"offset"`
	Length int    `json:"anchor_length"`
	SHA    string `json:"anchor_sha256"`
	TurnID string `json:"turn_id"`
}

type event struct {
	TurnID string   `json:"turn_id"`
	Time   string   `json:"time"`
	Role   string   `json:"role"`
	Text   string   `json:"text"`
	Files  []string `json:"artifacts,omitempty"`
}

type turn struct {
	ID        string
	Start     int64
	End       int64
	Time      string
	User      string
	Assistant string
	Files     []string
}

type batch struct {
	Next    cursor
	Skipped int
	Turns   []turn
}

func anchorAt(line []byte, end int64, id string) cursor {
	h := sha256.Sum256(line)
	return cursor{Offset: end, Length: len(line), SHA: hex.EncodeToString(h[:]), TurnID: id}
}

func verifyAnchor(f *os.File, c cursor, end int64) error {
	if c.Offset < 0 || c.Offset > end {
		return errors.New("原始对话已截断，须人工核对归档进度")
	}
	if c.Offset == 0 {
		return nil
	}
	if c.Length <= 0 || c.Length > maxLine || int64(c.Length) > c.Offset {
		return errors.New("归档进度的原始记录锚点无效")
	}
	p := make([]byte, c.Length)
	if _, err := f.ReadAt(p, c.Offset-int64(c.Length)); err != nil {
		return err
	}
	if anchorAt(p, c.Offset, c.TurnID).SHA != c.SHA {
		return errors.New("原始对话锚点已变化，须人工核对归档进度")
	}
	return nil
}

func lineFrom(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			return nil, errors.New("原始记录的一行超过大小限制")
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}

func parseEvent(line []byte) (event, error) {
	var e event
	if err := json.Unmarshal(line, &e); err != nil {
		return e, errors.New("原始记录格式错误")
	}
	t, err := strconv.ParseUint(e.TurnID, 10, 64)
	if err != nil || t == 0 || (e.Role != "user" && e.Role != "assistant") ||
		strings.TrimSpace(e.Text) == "" {
		return e, errors.New("原始记录字段错误")
	}
	if _, err = time.Parse(time.RFC3339Nano, e.Time); err != nil {
		return e, errors.New("原始记录时间无效")
	}
	return e, nil
}

func readBatch(f *os.File, end int64, c cursor) (batch, error) {
	b := batch{Next: c}
	if err := verifyAnchor(f, c, end); err != nil {
		return b, err
	}
	reader := bufio.NewReader(io.NewSectionReader(f, c.Offset, end-c.Offset))
	var pending *turn
	var pendingCursor cursor
	offset := c.Offset
	for len(b.Turns) < maxTurns {
		line, err := lineFrom(reader)
		if err == io.EOF {
			// A partial line or a user event at the tail may be in flight.
			break
		}
		if err != nil {
			return b, err
		}
		start := offset
		offset += int64(len(line))
		e, err := parseEvent(line)
		if err != nil {
			return b, fmt.Errorf("偏移 %d: %w", start, err)
		}
		switch e.Role {
		case "user":
			if pending != nil {
				if pending.ID == e.TurnID {
					return b, errors.New("原始记录含重复的用户消息")
				}
				// The voice server serializes turns. A newer user event means the older
				// question ended without an answer. Its original is preserved in the journal.
				b.Next = pendingCursor
				b.Skipped++
			}
			pending = &turn{ID: e.TurnID, Start: start, Time: e.Time,
				User: e.Text, Files: e.Files}
			pendingCursor = anchorAt(line, offset, b.Next.TurnID)
		case "assistant":
			if pending == nil || pending.ID != e.TurnID {
				return b, errors.New("原始记录中答复缺少对应问题")
			}
			pending.Assistant = e.Text
			pending.Files = append(pending.Files, e.Files...)
			pending.End = offset
			b.Turns = append(b.Turns, *pending)
			b.Next = anchorAt(line, offset, pending.ID)
			pending = nil
		}
	}
	return b, nil
}

func usageTrigger(path string, f *os.File, end int64, c cursor) (uint64, string, int) {
	// Read the recent tail only. A vote requires a completed turn in the journal.
	const tailLimit = 256 << 10
	usage, err := readTail(path, tailLimit)
	if err != nil {
		return 0, "", 0
	}
	counts := make(map[string]int)
	for _, line := range bytes.Split(usage, []byte{'\n'}) {
		var event struct {
			Event  string `json:"event"`
			TurnID string `json:"turn_id"`
			Usage  struct {
				Prompt int `json:"prompt_tokens"`
				Output int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &event) == nil && event.Event == "model" {
			n := event.Usage.Prompt + event.Usage.Output
			if n > counts[event.TurnID] {
				counts[event.TurnID] = n
			}
		}
	}
	lastID, _ := strconv.ParseUint(c.TurnID, 10, 64)
	var chosenID uint64
	var chosenText string
	var chosenCount int
	questions := make(map[string]bool)
	for _, line := range bytes.Split(fileTail(f, end, tailLimit), []byte{'\n'}) {
		e, err := parseEvent(line)
		if err != nil {
			continue
		}
		if e.Role == "user" {
			questions[e.TurnID] = true
			continue
		}
		if !questions[e.TurnID] {
			continue
		}
		id, _ := strconv.ParseUint(e.TurnID, 10, 64)
		n := counts[e.TurnID]
		if id > lastID && id > chosenID && n >= 128000 {
			chosenID, chosenText, chosenCount = id, e.TurnID, n
		}
	}
	return chosenID, chosenText, chosenCount
}

func readTail(path string, size int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return fileTail(f, info.Size(), size), nil
}

func fileTail(f *os.File, end, limit int64) []byte {
	start := max(int64(0), end-limit)
	raw := make([]byte, end-start)
	if len(raw) == 0 {
		return nil
	}
	if _, err := f.ReadAt(raw, start); err != nil {
		return nil
	}
	if start > 0 {
		_, rest, found := bytes.Cut(raw, []byte{'\n'})
		if !found {
			return nil
		}
		raw = rest
	}
	endLine := bytes.LastIndexByte(raw, '\n')
	if endLine < 0 {
		return nil
	}
	return raw[:endLine]
}
