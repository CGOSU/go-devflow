// Package guard provides zero-LLM deterministic guardrails for edit arguments,
// repeated reads, repeated tool errors, and pure status polling loops.
package guard

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
)

const (
	HintRepeatedRead = "WORKFLOW_REPEATED_READ：相同范围的只读观察已连续重复，未获得新信息。请直接基于已有事实推进或说明阻塞，持续重复将中止本轮。"
	HintRepeatedEdit = "WORKFLOW_REPEATED_TOOL_ERROR：同一目标文件的 edit 连续失败。请停止微调替换文本，先用 read 核对当前完整片段与唯一上下文，或改换实现方式。"
	HintRepeatedTool = "WORKFLOW_REPEATED_TOOL_ERROR：相同工具调用连续返回相同错误。请停止原样重试，先核对前置条件、参数或环境状态再调整方案。"
	HintStatusPoll   = "WORKFLOW_STATUS_NO_PROGRESS：连续多次查询到完全相同的任务状态，未获得新信息。请推进具体工作或结束本轮。"
)

var (
	dupMatchErr = regexp.MustCompile(`(?s)^Found \d+ occurrences? of .* in .*\. (?:Each oldText|The text) must be unique\.`)
	overlapErr  = regexp.MustCompile(`^edits\[\d+\] and edits\[\d+\] overlap in .*\. Merge them into one edit`)
)

// CheckEditArgs rejects read-shaped arguments (offset/limit) sent to edit.
func CheckEditArgs(input map[string]any) (blocked bool, reason string) {
	if input == nil {
		return true, "[edit.invalid-arguments] edit 参数无效：缺少 path 和替换内容。"
	}
	if _, hasOffset := input["offset"]; hasOffset {
		return true, "[edit.read-arguments] edit 只用于修改文件，不接受 offset/limit；读取文件请调用 read。"
	}
	if _, hasLimit := input["limit"]; hasLimit {
		return true, "[edit.read-arguments] edit 只用于修改文件，不接受 offset/limit；读取文件请调用 read。"
	}
	path, _ := input["path"].(string)
	if strings.TrimSpace(path) == "" {
		return true, "[edit.invalid-arguments] edit 参数无效：缺少非空 path。"
	}
	return false, ""
}

// ClassifyEditError normalizes well-known PiG built-in edit failure messages.
func ClassifyEditError(msg string) string {
	switch {
	case dupMatchErr.MatchString(msg):
		return "[edit.duplicate-match] edit 的 oldText 匹配不唯一；请重新读取并补充唯一上下文。"
	case overlapErr.MatchString(msg):
		return "[edit.overlap] edit 的替换区域重叠；请合并相邻或重叠改动。"
	default:
		return ""
	}
}

func Digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

// LoopTracker detects consecutive repeated reads, repeated tool errors, and pure status polling.
type LoopTracker struct {
	mu          sync.Mutex
	lastReadKey string
	readRepeats int
	lastErrKey  string
	errRepeats  int
	lastPollKey string
	pollRepeats int
}

func (l *LoopTracker) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastReadKey = ""
	l.readRepeats = 0
	l.lastErrKey = ""
	l.errRepeats = 0
	l.lastPollKey = ""
	l.pollRepeats = 0
}

func (l *LoopTracker) ResetReads() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastReadKey = ""
	l.readRepeats = 0
}

func (l *LoopTracker) ResetErrors() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastErrKey = ""
	l.errRepeats = 0
}

func (l *LoopTracker) ObserveRead(tool, inputHash, outputHash string) (hint string, stop bool) {
	key := Digest([]string{tool, inputHash, outputHash})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastErrKey = ""
	l.errRepeats = 0
	if key == "" || key != l.lastReadKey {
		l.lastReadKey = key
		l.readRepeats = 1
		return "", false
	}
	l.readRepeats++
	if l.readRepeats == 3 {
		return HintRepeatedRead, false
	}
	if l.readRepeats >= 6 {
		return HintRepeatedRead, true
	}
	return "", false
}

func (l *LoopTracker) ObserveToolError(tool, editPath, inputHash, errHash string) (hint string) {
	var key string
	if tool == "edit" && strings.TrimSpace(editPath) != "" {
		key = Digest([]string{"edit-error", strings.TrimSpace(editPath)})
	} else {
		key = Digest([]string{"tool-error", tool, inputHash, errHash})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastReadKey = ""
	l.readRepeats = 0
	if key == "" || key != l.lastErrKey {
		l.lastErrKey = key
		l.errRepeats = 1
		return ""
	}
	l.errRepeats++
	if l.errRepeats == 3 {
		if tool == "edit" {
			return HintRepeatedEdit
		}
		return HintRepeatedTool
	}
	return ""
}

func (l *LoopTracker) ObserveNonReadSuccess() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastReadKey = ""
	l.readRepeats = 0
	l.lastErrKey = ""
	l.errRepeats = 0
	l.lastPollKey = ""
	l.pollRepeats = 0
}

func (l *LoopTracker) ObserveStatusPoll(stateKey string) (hint string, stop bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if stateKey == "" || stateKey != l.lastPollKey {
		l.lastPollKey = stateKey
		l.pollRepeats = 1
		return "", false
	}
	l.pollRepeats++
	if l.pollRepeats == 3 {
		return HintStatusPoll, false
	}
	if l.pollRepeats >= 6 {
		return HintStatusPoll, true
	}
	return "", false
}
