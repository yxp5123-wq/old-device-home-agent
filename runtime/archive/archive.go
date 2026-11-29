package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type config struct {
	Journal   string
	Usage     string
	StateDir  string
	Workspace string
}

type reference struct {
	TurnID  string   `json:"turn_id"`
	Time    string   `json:"time"`
	Start   int64    `json:"start"`
	End     int64    `json:"end"`
	Kind    string   `json:"kind"`
	Summary string   `json:"summary"`
	Files   []string `json:"files,omitempty"`
}

type topic struct {
	ID      string      `json:"id"`
	Title   string      `json:"title"`
	Records []reference `json:"records"`
}

type archive struct {
	Version        int               `json:"version"`
	Source         string            `json:"source"`
	Workspace      string            `json:"workspace"`
	Cursor         cursor            `json:"cursor"`
	Topics         map[string]*topic `json:"topics"`
	Archived       int               `json:"archived"`
	Skipped        int               `json:"skipped_incomplete"`
	LastSlot       string            `json:"last_slot,omitempty"`
	LastArchiveUTC string            `json:"last_archive_utc,omitempty"`
}

type prepared struct {
	From cursor  `json:"from"`
	To   archive `json:"to"`
}

type entry struct {
	TurnID  string   `json:"turn_id"`
	TopicID string   `json:"topic_id"`
	Title   string   `json:"topic_title"`
	Kind    string   `json:"kind"`
	Summary string   `json:"summary"`
	Files   []string `json:"files"`
}

type classifyFunc func(context.Context, []turn, map[string]*topic) ([]entry, error)

type archivist struct {
	Config   config
	Classify classifyFunc
}

func loadArchive(cfg config) (archive, error) {
	a := archive{Version: 1, Source: cfg.Journal, Workspace: cfg.Workspace, Topics: make(map[string]*topic)}
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, "progress.json"))
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, errors.New("归档进度读入失败")
	}
	if a.Version != 1 || a.Source != cfg.Journal || a.Workspace != cfg.Workspace || a.Topics == nil {
		return a, errors.New("归档进度与当前原始记录或工作区不符")
	}
	return a, nil
}

// A single lock covers pending preparation, rendered view and committed cursor.
func lockState(ctx context.Context, stateDir string) (func(), error) {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(stateDir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func syncDirectory(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".sharp-archive-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func writeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'))
}

func (a archivist) publish(s archive, changed map[string]bool) error {
	output := filepath.Join(a.Config.Workspace, "memory", "archive")
	list := make([]*topic, 0, len(s.Topics))
	for _, t := range s.Topics {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool {
		left := list[i].Records[len(list[i].Records)-1]
		right := list[j].Records[len(list[j].Records)-1]
		if left.Start == right.Start {
			return list[i].ID < list[j].ID
		}
		return left.Start > right.Start
	})
	var index strings.Builder
	index.WriteString("# 语音对话话题索引\n\n")
	for _, t := range list {
		name := t.ID + ".md"
		last := t.Records[len(t.Records)-1]
		fmt.Fprintf(&index, "- [%s](topics/%s)　%s　%s\n", t.Title, name, day(last.Time), last.Summary)
		if !changed[t.ID] {
			continue
		}
		var d strings.Builder
		fmt.Fprintf(&d, "# %s\n\n", t.Title)
		for _, r := range t.Records {
			fmt.Fprintf(&d, "- %s　%s　%s\n  [原话回合 %s](../turns/%s.md)，原始记录字节 %d–%d。\n",
				localTime(r.Time), r.Kind, r.Summary, r.TurnID, r.TurnID, r.Start, r.End)
			for _, path := range r.Files {
				link := (&url.URL{Path: "../../../" + filepath.ToSlash(path)}).EscapedPath()
				label := strings.NewReplacer("[", "\\[", "]", "\\]").Replace(path)
				fmt.Fprintf(&d, "  [相关文件 %s](%s)。\n", label, link)
			}
		}
		if err := atomicWrite(filepath.Join(output, "topics", name), []byte(d.String())); err != nil {
			return err
		}
	}
	return atomicWrite(filepath.Join(output, "index.md"), []byte(index.String()))
}

func localTime(text string) string {
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return ""
	}
	return t.In(taipei).Format("2006-01-02 15:04")
}

func day(text string) string {
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return ""
	}
	return t.In(taipei).Format("2006-01-02")
}

type committedMarker struct {
	TurnID string `json:"turn_id"`
	Offset int64  `json:"offset"`
}

func (a archivist) publishMarker(c cursor) error {
	return writeJSON(filepath.Join(a.Config.StateDir, "committed.json"),
		committedMarker{TurnID: c.TurnID, Offset: c.Offset})
}

func (a archivist) publishTurn(f *os.File, r reference) error {
	size := r.End - r.Start
	if r.Start < 0 || size <= 0 || size > 2*maxLine {
		return errors.New("原话范围无效")
	}
	data := make([]byte, size)
	if _, err := f.ReadAt(data, r.Start); err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		return errors.New("原话包含非预期的消息数")
	}
	user, userErr := parseEvent([]byte(lines[0]))
	assistant, assistantErr := parseEvent([]byte(lines[1]))
	if userErr != nil || assistantErr != nil || user.Role != "user" || assistant.Role != "assistant" ||
		user.TurnID != r.TurnID || assistant.TurnID != r.TurnID {
		return errors.New("原话与归档回合不符")
	}
	file := filepath.Join(a.Config.Workspace, "memory", "archive", "turns", r.TurnID+".md")
	text := fmt.Sprintf("# 回合 %s\n\n%s\n\n## 用户\n\n%s\n\n## 助手\n\n%s\n", r.TurnID,
		localTime(r.Time), maskCredentials(user.Text), maskCredentials(assistant.Text))
	return atomicWrite(file, []byte(text))
}

func (a archivist) finishPrepared(p prepared, current archive, f *os.File, end int64) (archive, error) {
	path := filepath.Join(a.Config.StateDir, "pending.json")
	if p.To.Version != current.Version || p.To.Source != current.Source || p.To.Workspace != current.Workspace {
		return current, errors.New("待提交归档与当前工作区不符")
	}
	if p.To.Cursor == current.Cursor && p.To.LastSlot == current.LastSlot {
		// Recover an interrupted marker update after the progress commit.
		if err := a.publishMarker(current.Cursor); err != nil {
			return current, err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return current, err
		}
		return current, syncDirectory(a.Config.StateDir)
	}
	if p.From != current.Cursor {
		return current, errors.New("待提交归档与当前进度不符")
	}
	if err := verifyAnchor(f, p.To.Cursor, end); err != nil {
		return current, err
	}
	changed := make(map[string]bool)
	for id, t := range p.To.Topics {
		prior := current.Topics[id]
		first := 0
		if prior != nil {
			first = len(prior.Records)
		}
		for _, record := range t.Records[first:] {
			if err := a.publishTurn(f, record); err != nil {
				return current, err
			}
		}
		if first < len(t.Records) {
			changed[id] = true
		}
	}
	if err := a.publish(p.To, changed); err != nil {
		return current, err
	}
	if err := writeJSON(filepath.Join(a.Config.StateDir, "progress.json"), p.To); err != nil {
		return current, err
	}
	if err := a.publishMarker(p.To.Cursor); err != nil {
		return p.To, err
	}
	if err := os.Remove(path); err != nil {
		return p.To, err
	}
	return p.To, syncDirectory(a.Config.StateDir)
}

func (a archivist) run(ctx context.Context, slot string) (archive, error) {
	unlock, err := lockState(ctx, a.Config.StateDir)
	if err != nil {
		return archive{}, err
	}
	defer unlock()
	prior, err := loadArchive(a.Config)
	if err != nil {
		return archive{}, err
	}
	f, err := os.Open(a.Config.Journal)
	if err != nil {
		return prior, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return prior, err
	}
	limit := fi.Size()
	pendingPath := filepath.Join(a.Config.StateDir, "pending.json")
	raw, err := os.ReadFile(pendingPath)
	if err == nil {
		var p prepared
		if json.Unmarshal(raw, &p) != nil {
			return prior, errors.New("待提交归档格式错误")
		}
		prior, err = a.finishPrepared(p, prior, f, limit)
		if err != nil {
			return prior, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return prior, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return prior, err
		}
		b, err := readBatch(f, limit, prior.Cursor)
		if err != nil {
			return prior, err
		}
		if b.Next == prior.Cursor {
			if slot != "" && slot != prior.LastSlot {
				prior.LastSlot = slot
				if err := writeJSON(filepath.Join(a.Config.StateDir, "progress.json"), prior); err != nil {
					return prior, err
				}
			}
			return prior, nil
		}
		var proposed []entry
		if len(b.Turns) > 0 {
			if a.Classify == nil {
				return prior, errors.New("缺少整理接口配置")
			}
			proposed, err = a.Classify(ctx, b.Turns, prior.Topics)
			if err != nil {
				return prior, err
			}
		}
		updated, err := applyEntries(a.Config.Workspace, prior, b, proposed)
		if err != nil {
			return prior, err
		}
		updated.LastArchiveUTC = time.Now().UTC().Format(time.RFC3339)
		p := prepared{From: prior.Cursor, To: updated}
		if err := writeJSON(pendingPath, p); err != nil {
			return prior, err
		}
		prior, err = a.finishPrepared(p, prior, f, limit)
		if err != nil {
			return prior, err
		}
	}
}

func applyEntries(workspace string, previous archive, b batch, entries []entry) (archive, error) {
	next := previous
	next.Topics = make(map[string]*topic, len(previous.Topics))
	for id, old := range previous.Topics {
		next.Topics[id] = old
	}
	next.Cursor = b.Next
	next.Skipped += b.Skipped
	if len(entries) != len(b.Turns) {
		return previous, errors.New("整理结果缺少部分回合")
	}
	byID := make(map[string]entry, len(entries))
	for _, e := range entries {
		if _, exists := byID[e.TurnID]; exists {
			return previous, errors.New("整理结果含重复回合")
		}
		byID[e.TurnID] = e
	}
	copied := make(map[string]bool)
	for _, t := range b.Turns {
		e, exists := byID[t.ID]
		if !exists {
			return previous, errors.New("整理结果回合与原始记录不符")
		}
		summary := cleanSummary(e.Summary)
		if summary == "" || utf8.RuneCountInString(summary) > 500 {
			return previous, errors.New("整理结果摘要无效")
		}
		var selected *topic
		kind := e.Kind
		switch kind {
		case "用户决定", "助手建议", "已办结果", "普通讨论":
		default:
			return previous, errors.New("整理结果描述类型无效")
		}
		if e.TopicID != "" {
			selected = next.Topics[e.TopicID]
			if selected == nil {
				return previous, errors.New("整理结果引用了不存在的话题")
			}
		} else {
			title := cleanTitle(e.Title)
			if title == "" || utf8.RuneCountInString(title) > 70 {
				return previous, errors.New("整理结果话题名称无效")
			}
			sum := sha256.Sum256([]byte(strings.ToLower(title)))
			id := hex.EncodeToString(sum[:8])
			selected = next.Topics[id]
			if selected == nil {
				selected = &topic{ID: id, Title: title}
				next.Topics[id] = selected
				copied[id] = true
			}
		}
		if !copied[selected.ID] {
			clone := *selected
			clone.Records = append([]reference(nil), selected.Records...)
			selected = &clone
			next.Topics[selected.ID] = selected
			copied[selected.ID] = true
		}
		selected.Records = append(selected.Records,
			reference{TurnID: t.ID, Time: t.Time, Start: t.Start, End: t.End,
				Kind: kind, Summary: summary, Files: verifiedFiles(workspace, t, e.Files)})
	}
	next.Archived += len(b.Turns)
	return next, nil
}

func cleanSummary(s string) string {
	return strings.Join(strings.Fields(maskCredentials(s)), " ")
}

func cleanTitle(s string) string {
	s = cleanSummary(s)
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("[]()<>#`\\", r) {
			return -1
		}
		return r
	}, s)
}

func verifiedFiles(workspace string, t turn, proposals []string) []string {
	paths := append(append([]string(nil), t.Files...), proposals...)
	result := make([]string, 0, len(paths))
	seen := make(map[string]bool)
	realRoot, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil
	}
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if !filepath.IsLocal(path) || path != filepath.Clean(path) ||
			strings.ContainsAny(path, "\r\n`") || seen[path] {
			continue
		}
		if !hasFileReference(t, path) {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(realRoot, path))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(realRoot, real)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		info, err := os.Stat(real)
		if err == nil && info.Mode().IsRegular() {
			result = append(result, path)
			seen[path] = true
		}
	}
	sort.Strings(result)
	return result
}

func hasFileReference(t turn, path string) bool {
	for _, actual := range t.Files {
		if actual == path {
			return true
		}
	}
	for _, text := range []string{t.User, t.Assistant} {
		if strings.Contains(text, path) {
			return true
		}
	}
	return false
}

type archiveStatus struct {
	Through          string `json:"archived_through_turn_id"`
	Offset           int64  `json:"archived_through_offset"`
	JournalBytes     int64  `json:"journal_bytes"`
	Archived         int    `json:"archived_turns"`
	Skipped          int    `json:"incomplete_turns_in_raw_journal"`
	Topics           int    `json:"topics"`
	Pending          bool   `json:"pending_commit"`
	Ready            bool   `json:"ready_for_compaction"`
	ThresholdReached bool   `json:"threshold_reached"`
	ThresholdTurn    string `json:"threshold_turn_id,omitempty"`
	ThresholdTokens  int    `json:"threshold_context_tokens,omitempty"`
	LastSlot         string `json:"last_scheduled_slot,omitempty"`
}

func status(cfg config, want string) (archiveStatus, error) {
	s, err := loadArchive(cfg)
	if err != nil {
		return archiveStatus{}, err
	}
	f, err := os.Open(cfg.Journal)
	if err != nil {
		return archiveStatus{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return archiveStatus{}, err
	}
	end := fi.Size()
	if err := verifyAnchor(f, s.Cursor, end); err != nil {
		return archiveStatus{}, err
	}
	_, err = os.Stat(filepath.Join(cfg.StateDir, "pending.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return archiveStatus{}, err
	}
	pending := err == nil
	ready := !pending && s.Cursor.Offset == end
	if want != "" {
		target, err := strconv.ParseUint(want, 10, 64)
		if err != nil || target == 0 {
			return archiveStatus{}, errors.New("无效的回合 ID")
		}
		ready = false
		if through, _ := strconv.ParseUint(s.Cursor.TurnID, 10, 64); !pending && through >= target {
			// The target must actually be present among committed records. A skipped
			// question or fabricated ID must not open the compaction gate.
			for _, t := range s.Topics {
				for _, r := range t.Records {
					if r.TurnID == want {
						ready = true
					}
				}
			}
		}
	}
	id, thresholdTurn, tokens := usageTrigger(cfg.Usage, f, end, s.Cursor)
	return archiveStatus{Through: s.Cursor.TurnID, Offset: s.Cursor.Offset, JournalBytes: end,
		Archived: s.Archived, Skipped: s.Skipped, Topics: len(s.Topics), Pending: pending,
		Ready: ready, ThresholdReached: id > 0, ThresholdTurn: thresholdTurn,
		ThresholdTokens: tokens, LastSlot: s.LastSlot}, nil
}

func lookup(cfg config, out io.Writer, query string) error {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return errors.New("请输入话题关键词")
	}
	f, err := os.Open(filepath.Join(cfg.Workspace, "memory", "archive", "index.md"))
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewScanner(f)
	for reader.Scan() {
		text := reader.Text()
		if strings.HasPrefix(text, "- [") && strings.Contains(strings.ToLower(text), query) {
			if _, err := fmt.Fprintln(out, text); err != nil {
				return err
			}
		}
	}
	return reader.Err()
}
