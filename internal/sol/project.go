package sol

import (
	"fmt"
	"strings"
)

const (
	previewSends = 2
	// Changing an earlier tool result invalidates the cached suffix. Coalesce
	// consecutive previews after the first cut instead of moving it every turn.
	batchInterval = 6
)

// Projection measures only the additional reduction on one outgoing request.
type Projection struct {
	Previews, Reads, SavedBytes int
}

type observation struct {
	message        map[string]any
	id, tool, text string
}

func (p *Projection) shorten(o observation, item Item, preview bool) {
	body := o.text
	if preview {
		// Omit the L1 size report and lookup instructions from the excerpt.
		_, body, _ = strings.Cut(body, "\n")
		_, body, _ = strings.Cut(body, "\n")
	}
	const edge = 192
	if len(body) <= 2*edge {
		return
	}
	head, tail := boundary(body, edge), boundary(body, len(body)-edge)
	short := fmt.Sprintf("[DevFlow · %s · 原文 %d B · devflow_obs({action:\"recall\",id:%q})]\n%s\n…\n%s",
		o.tool, item.Bytes, item.ID, body[:head], body[tail:])
	if len(short) >= len(o.text) {
		return
	}
	// Never replace the message itself. PiG uses message identity to restore
	// interleaved system messages and tool declarations at their old offsets.
	o.message["content"] = []any{map[string]any{"type": "text", "text": short}}
	p.SavedBytes += len(o.text) - len(short)
	if preview {
		p.Previews++
	} else {
		p.Reads++
	}
}

// A scope starts at a host dispatch or a successful role assignment. Reads
// stay in full unless we see the matching successful plan or completion.
// This is rebuilt from the visible branch, never from another task's state.
type readScope struct {
	dispatch  string
	architect bool
	reads     []observation
}

func (s *readScope) closes(args map[string]any, text string) bool {
	switch args["action"] {
	case "plan":
		return s.architect && strings.HasPrefix(text, "已保存架构规划")
	case "replan":
		return s.architect && strings.HasPrefix(text, "已应用重规划")
	case "complete":
		summary, _ := args["completionSummary"].(string)
		id, _ := args["taskId"].(string)
		return s.dispatch != "" && strings.TrimSpace(summary) != "" &&
			(id == "" || strings.Contains(s.dispatch, "[DevFlow 任务派发 · "+id+" · 角色 ")) &&
			(strings.HasPrefix(text, "当前任务已完成") || strings.HasPrefix(text, "工作流全部任务已完成"))
	}
	return false
}

func singleText(m map[string]any) string {
	parts, _ := m["content"].([]any)
	if len(parts) != 1 {
		return ""
	}
	part, _ := parts[0].(map[string]any)
	if part["type"] != "text" {
		return ""
	}
	text, _ := part["text"].(string)
	return text
}

// Project edits only the SDK's request copy. Replay the same deterministic
// schedule after a retry or reload. Only completed assistant replies age a
// preview, so calling this hook twice without a reply cannot advance it.
func (a *Archive) Project(messages []any) Projection {
	var stats Projection
	var scope readScope
	var replies int
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		if validReply(m) {
			replies++
		}
	}

	calls := make(map[string]map[string]any)
	seen, batch := 0, -batchInterval
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		switch m["role"] {
		case "assistant":
			clear(calls)
			if !validReply(m) {
				continue
			}
			seen++
			blocks, _ := m["content"].([]any)
			for _, block := range blocks {
				call, _ := block.(map[string]any)
				if id, _ := call["id"].(string); id != "" && call["type"] == "toolCall" {
					calls[id] = call
				}
			}
		case "custom":
			switch m["customType"] {
			case "devflow.task":
				dispatch, _ := m["content"].(string)
				scope = readScope{dispatch: dispatch}
			case "devflow.replan":
				scope = readScope{architect: true}
			}
		case "toolResult":
			id, _ := m["toolCallId"].(string)
			tool, _ := m["toolName"].(string)
			call := calls[id]
			delete(calls, id)
			if call == nil || call["name"] != tool || m["isError"] != false {
				continue
			}
			text := singleText(m)
			if text == "" {
				continue
			}
			args, _ := call["arguments"].(map[string]any)
			switch tool {
			case "switch_role":
				// A running task may re-confirm its assigned role after recovery.
				// The next dispatch, not this confirmation, starts a new attempt.
				if architect := args["role"] == "architect"; scope.architect != architect {
					scope = readScope{architect: architect}
				}
			case "task_workflow":
				if scope.closes(args, text) {
					for _, o := range scope.reads {
						if item, ok := a.StoreHistory(o.id, o.tool, o.text); ok {
							stats.shorten(o, item, false)
						}
					}
					scope = readScope{}
				} else if args["action"] == "block" {
					scope = readScope{}
				}
			case "read", "ls", "grep", "find", "bash":
				o := observation{message: m, id: id, tool: tool, text: text}
				if strings.HasPrefix(text, "[DevFlow 已精简 ") {
					item, ok := a.MatchPreview(tool, text)
					if !ok {
						continue // Do not re-archive a preview as if it were the original.
					}
					if due := seen + previewSends; due > batch {
						batch = max(due, batch+batchInterval)
					}
					if batch <= replies {
						stats.shorten(o, item, true)
					}
				} else if tool != "bash" && (scope.dispatch != "" || scope.architect) && len(text) >= HistoryThreshold {
					scope.reads = append(scope.reads, o)
				}
			}
		}
	}
	return stats
}

func validReply(m map[string]any) bool {
	return m["role"] == "assistant" && (m["stopReason"] == "stop" || m["stopReason"] == "toolUse")
}
