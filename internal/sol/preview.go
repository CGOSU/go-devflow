package sol

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	maxArchiveBytes  = 16 << 20
	maxItems         = 256
	PreviewThreshold = 6 << 10
	PreviewLimit     = 8 << 10
	ArchiveLimit     = 4 << 20
	pageSize         = 4096
	Direct           = "devflow_obs"
	List             = "devflow_obs_list"
	Search           = "devflow_obs_search"
	Recall           = "devflow_obs_recall"
)

var failure = regexp.MustCompile(`(?i)\b(fail(ed|ures?)?|fatal|panic)\b|(errors?|exception)\b|失败|出错|错误|异常`)
var exitStatus = regexp.MustCompile(`(?i)\bexit(ed)?([ _-]| with )?(code|status)\b|退出(码|状态)`)

func boundary(s string, n int) int {
	for n < len(s) && !utf8.RuneStart(s[n]) {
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

func preview(s, id, name string, direct bool) string {
	head, tail := boundary(s, 1536), boundary(s, len(s)-1536)
	hint := fmt.Sprintf(`tools.devflow_obs_recall({id:%q,offset:0}) 或 tools.devflow_obs_search({id:%q,query:"关键词"})`, id, id)
	if direct {
		hint = fmt.Sprintf(`devflow_obs({action:"recall",id:%q,offset:0}) 或 devflow_obs({action:"search",id:%q,query:"关键词"})`, id, id)
	}
	parts := []string{fmt.Sprintf("[DevFlow 已精简 %s，原文 %d 字节，归档 %s]\n%s", name, len(s), id, hint), s[:head], "…"}
	var exit string
	for line := range strings.SplitSeq(s[head:tail], "\n") {
		if pos := exitStatus.FindStringIndex(line); pos != nil {
			exit = excerpt(line, pos[0])
		}
		if len(parts) < 8 {
			if pos := failure.FindStringIndex(line); pos != nil {
				parts = append(parts, excerpt(line, pos[0]))
			}
		}
	}
	if exit != "" && !slices.Contains(parts, exit) {
		parts = append(parts, exit)
	}
	if len(parts) > 3 {
		parts = append(parts, "…")
	}
	return strings.Join(append(parts, s[tail:]), "\n")
}

type Item struct {
	ID    string `json:"id"`
	Tool  string `json:"tool"`
	Bytes int    `json:"bytes"`
	text  string
}

// Archive belongs to one role's single Prompt. No disk spill or eviction:
// when full, return the original result rather than publishing a dead link.
type Archive struct {
	Direct    bool // Fixed when the dispatch starts; never re-render historical hints.
	Architect bool
	mu        sync.Mutex
	items     []Item
	bytes     int
	count     int
	pending   map[string]pendingBatch
}

func (a *Archive) EligibleSize(n int) bool {
	threshold := PreviewThreshold
	if a.Architect {
		threshold = PreviewLimit
	}
	return n > threshold && n <= ArchiveLimit
}

func (a *Archive) newItem(name, s string) (Item, bool) {
	if !a.EligibleSize(len(s)) || !utf8.ValidString(s) {
		return Item{}, false
	}
	var nonce [12]byte
	rand.Read(nonce[:])
	id := fmt.Sprintf("df_%x", nonce)
	return Item{id, name, len(s), s}, true
}

// A script owns one batch. Parallel callbacks may query the live archive
// but cannot see this batch's reads until the parent result is confirmed.
type Batch struct {
	Queried atomic.Bool
	mu      sync.Mutex
	items   []Item
	bytes   int
}

func (a *Archive) Capture(b *Batch, name, s string) {
	item, ok := a.newItem(name, s)
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.items) >= maxItems || b.bytes+len(s) > maxArchiveBytes {
		return
	}
	b.items = append(b.items, item)
	b.bytes += len(s)
}

type Query struct {
	ID     string          `json:"id"`
	Offset json.RawMessage `json:"offset"`
	Query  string          `json:"query"`
}

func (a *Archive) Lookup(name string, raw json.RawMessage) (any, error) {
	var q Query
	if a == nil || json.Unmarshal(raw, &q) != nil || strings.TrimSpace(string(raw)) == "null" {
		return nil, errors.New("无效归档查询")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var start int
	if q.Offset != nil && (string(q.Offset) == "null" || json.Unmarshal(q.Offset, &start) != nil || start < 0) {
		return nil, errors.New("无效偏移")
	}
	if name == List {
		if start > len(a.items) {
			return nil, errors.New("列表偏移越界")
		}
		end := min(start+20, len(a.items))
		out := make([]Item, 0, end-start)
		for i := start; i < end; i++ {
			out = append(out, a.items[len(a.items)-1-i])
		}
		return map[string]any{"items": out, "nextOffset": end, "eof": end == len(a.items)}, nil
	}
	for _, item := range a.items {
		if item.ID != q.ID {
			continue
		}
		s := item.text
		if start > len(s) || boundary(s, start) != start {
			return nil, errors.New("需要有效的 UTF-8 字节偏移")
		}
		switch name {
		case Recall:
			end := boundary(s, min(start+pageSize, len(s)))
			return map[string]any{"text": s[start:end], "offset": start, "nextOffset": end, "eof": end == len(s)}, nil
		case Search:
			if q.Query == "" || len(q.Query) > 256 || strings.ContainsAny(q.Query, "\r\n") {
				return nil, errors.New("query 须为 1 至 256 字节单行文本")
			}
			return search(s, q.Query, start), nil
		}
	}
	return nil, errors.New("当前派发没有该归档，请定向补查")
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
		if used > pageSize-128 {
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
