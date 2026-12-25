// Package sol provides ObservationPack previews and session-scoped recall.
package sol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	maxArchiveBytes      = 16 << 20
	maxItems             = 256
	HistoryThreshold     = 2 << 10
	PreviewThreshold     = 6 << 10
	PreviewLimit         = 8 << 10
	ReadPreviewThreshold = 10 << 10
	ArchiveLimit         = 4 << 20
	RecallPageSize       = 16 << 10
	searchPageSize       = 4 << 10
	Direct               = "devflow_obs"
)

var (
	failure    = regexp.MustCompile(`(?i)\b(fail(ed|ures?)?|fatal|panic)\b|(errors?|exception)\b|失败|出错|错误|异常`)
	exitStatus = regexp.MustCompile(`(?i)\bexit(ed)?([ _-]| with )?(code|status)\b|退出(码|状态)`)
)

func boundary(s string, n int) int {
	if n <= 0 {
		return 0
	}
	if n >= len(s) {
		return len(s)
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

func excerpt(s string, hit int) string {
	start := strings.LastIndexByte(s[:hit], '\n') + 1
	end := strings.IndexByte(s[hit:], '\n')
	if end < 0 {
		end = len(s)
	} else {
		end += hit
	}
	from, to := boundary(s, max(start, hit-96)), boundary(s, min(end, hit+352))
	out := strings.TrimSuffix(s[from:to], "\r")
	if start < from {
		out = "…" + out
	}
	if to < end {
		out += "…"
	}
	return out
}

func formatBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func PreviewText(s, id, name string) string {
	head, tail := boundary(s, 1536), boundary(s, len(s)-1536)
	hint := fmt.Sprintf(`回查：devflow_obs({action:"search",id:%q,query:"关键词"}) | devflow_obs({action:"recall",id:%q,offset:0})`, id, id)
	bodyParts := []string{s[:head], "…"}
	var exit string
	for line := range strings.SplitSeq(s[head:tail], "\n") {
		if pos := exitStatus.FindStringIndex(line); pos != nil {
			exit = excerpt(line, pos[0])
		}
		if len(bodyParts) < 7 {
			if pos := failure.FindStringIndex(line); pos != nil {
				bodyParts = append(bodyParts, excerpt(line, pos[0]))
			}
		}
	}
	if exit != "" && !slices.Contains(bodyParts, exit) {
		bodyParts = append(bodyParts, exit)
	}
	if len(bodyParts) > 2 {
		bodyParts = append(bodyParts, "…")
	}
	body := strings.Join(append(bodyParts, s[tail:]), "\n")

	makeHeader := func(shownBytes int) string {
		origTok := (len(s) + 3) / 4
		shownTok := (shownBytes + 3) / 4
		savedTok := max(0, origTok-shownTok)
		pct := 0
		if origTok > 0 {
			pct = (savedTok*100 + origTok/2) / origTok
		}
		return fmt.Sprintf(
			"[DevFlow 已精简 %s · 省≈%s tok (-%d%%) · %s → %s · 归档 %s]\n%s",
			name, formatTokens(savedTok), pct, formatBytes(len(s)), formatBytes(shownBytes), id, hint,
		)
	}
	// Two passes so the header's shown-size & saved-token figures reflect the actual preview length.
	header := makeHeader(len(body) + len(hint) + 96)
	header = makeHeader(len(header) + 1 + len(body))
	return header + "\n" + body
}

type Item struct {
	ID      string `json:"id"`
	Tool    string `json:"tool"`
	Bytes   int    `json:"bytes"`
	text    string
	preview string
}

type PreviewUsage struct {
	Original int
	Shown    int
}

// Archive stores first-pass and historical tool outputs for the active session.
// When capacity is full, new outputs are returned unabridged rather than
// publishing a dead link or silently evicting live references.
type Archive struct {
	mu       sync.Mutex
	items    []Item
	bytes    int
	dir      string
	nextSlot int
	models   map[modelKey]cachePolicy
}

func previewThreshold(tool string, architect bool) int {
	if tool == "read" {
		return ReadPreviewThreshold
	}
	if architect {
		return PreviewLimit
	}
	return PreviewThreshold
}

func (a *Archive) Reset() {
	a.Open("")
}

func (a *Archive) Store(tool, text string, architect bool) (preview string, item Item, usage PreviewUsage, ok bool) {
	if !PreviewTool(tool) || len(text) <= previewThreshold(tool, architect) || len(text) > ArchiveLimit || !utf8.ValidString(text) {
		return "", Item{}, PreviewUsage{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.nextSlot >= maxItems || a.bytes+len(text) > maxArchiveBytes {
		return "", Item{}, PreviewUsage{}, false
	}
	key := "preview-" + rand.Text()
	id := observationID(key, tool, text)
	shown := PreviewText(text, id, tool)
	if len(shown) >= len(text) {
		return "", Item{}, PreviewUsage{}, false
	}
	item = Item{ID: id, Tool: tool, Bytes: len(text), text: text, preview: shown}
	if !a.addLocked(key, item) {
		return "", Item{}, PreviewUsage{}, false
	}
	return shown, item, PreviewUsage{Original: len(text), Shown: len(shown)}, true
}

// MatchPreview compares the entire first-pass preview, including its
// source tool. A df_ identifier in user-controlled text is not sufficient.
func (a *Archive) MatchPreview(tool, preview string) (Item, bool) {
	if a == nil || !strings.HasPrefix(preview, "[DevFlow 已精简 ") {
		return Item{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, item := range a.items {
		if item.Tool == tool && item.preview == preview {
			return item, true
		}
	}
	return Item{}, false
}

func PreviewTool(tool string) bool {
	switch tool {
	case "read", "grep", "ls", "find", "bash":
		return true
	}
	return false
}

// Compute the exact receipt before spending an archive slot on a proposed cut.
func historyItem(toolCallID, tool, text string) (string, Item) {
	key := fmt.Sprintf("history-%x", sha256.Sum256([]byte(toolCallID)))
	return key, Item{ID: observationID(key, tool, text), Tool: tool, Bytes: len(text), text: text}
}

// StoreHistory reuses the same reference across projections and restarts.
// The caller checks success, task ownership and eligibility for omission.
func (a *Archive) StoreHistory(toolCallID, tool, text string) (Item, bool) {
	if a == nil || toolCallID == "" || len(text) < HistoryThreshold || len(text) > ArchiveLimit || !utf8.ValidString(text) {
		return Item{}, false
	}
	if !PreviewTool(tool) || tool == "bash" {
		return Item{}, false
	}
	key, candidate := historyItem(toolCallID, tool, text)
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, item := range a.items {
		if item.ID == candidate.ID {
			return item, item.Tool == tool && item.text == text
		}
	}
	// Replaying a long branch must leave room for new first-pass previews.
	// Previously published references above remain usable at capacity.
	if a.nextSlot >= maxItems*3/4 || a.bytes+len(text) > maxArchiveBytes*3/4 {
		return Item{}, false
	}
	if !a.addLocked(key, candidate) {
		return Item{}, false
	}
	return candidate, true
}

type Query struct {
	Action string `json:"action"`
	ID     string `json:"id"`
	Offset int    `json:"offset"`
	Query  string `json:"query"`
}

func (a *Archive) Lookup(q Query) (any, error) {
	if a == nil {
		return nil, errors.New("归档不可用")
	}
	if q.Offset < 0 {
		return nil, errors.New("offset 不能为负数")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch q.Action {
	case "list":
		if q.Offset > len(a.items) {
			return nil, errors.New("列表偏移越界")
		}
		end := min(q.Offset+20, len(a.items))
		out := make([]Item, 0, end-q.Offset)
		for i := q.Offset; i < end; i++ {
			out = append(out, a.items[len(a.items)-1-i])
		}
		return map[string]any{"items": out, "nextOffset": end, "eof": end == len(a.items)}, nil
	case "recall", "search":
		for _, item := range a.items {
			if item.ID != q.ID {
				continue
			}
			s := item.text
			if q.Offset > len(s) || boundary(s, q.Offset) != q.Offset {
				return nil, errors.New("需要有效的 UTF-8 字节偏移")
			}
			if q.Action == "recall" {
				end := boundary(s, min(q.Offset+RecallPageSize, len(s)))
				return map[string]any{"text": s[q.Offset:end], "offset": q.Offset, "nextOffset": end, "eof": end == len(s)}, nil
			}
			if q.Query == "" || len(q.Query) > 256 || strings.ContainsAny(q.Query, "\r\n") {
				return nil, errors.New("query 须为 1 至 256 字节单行文本")
			}
			return search(s, q.Query, q.Offset), nil
		}
		return nil, errors.New("当前会话没有该归档，请定向补查")
	default:
		return nil, errors.New("action 须为 list、search 或 recall")
	}
}

func search(s, needle string, start int) map[string]any {
	hits := make([]map[string]any, 0, 8)
	used := 0
	line := 1 + strings.Count(s[:start], "\n")
	for start < len(s) && len(hits) < 8 {
		delta := strings.Index(s[start:], needle)
		if delta < 0 {
			start = len(s)
			break
		}
		hit := start + delta
		line += strings.Count(s[start:hit], "\n")
		row := map[string]any{"line": line, "offset": hit, "text": excerpt(s, hit)}
		data, _ := json.Marshal(row)
		used += len(data) + 1
		if used > searchPageSize-128 {
			break
		}
		hits = append(hits, row)
		end := strings.IndexByte(s[hit:], '\n')
		if end < 0 {
			start = len(s)
			break
		}
		start = hit + end + 1
		line++
	}
	return map[string]any{"matches": hits, "nextOffset": start, "eof": start == len(s)}
}
