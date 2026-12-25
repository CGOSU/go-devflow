package sol

import (
	"fmt"
	"strings"
)

const previewSends = 2

// A branch may start in the middle of a task. Require a user turn before
// treating unscoped reads as ordinary chat history.
type historyMode uint8

const (
	awaitUser historyMode = iota
	ordinaryChat
	workflowChat
)

// Projection measures only the additional reduction on one outgoing request.
type Projection struct {
	Previews, Reads, SavedBytes       int
	PreviewSavedBytes, ReadSavedBytes int
	// Only newly shortened results on this request contribute to the forecast.
	NewSavedTokens, RebuildTokens int
	PreviousPromptTokens          int
	PreviousReportedCache         bool
	RebuildPremium                float64 // extra cost per token, in cache-read units
}

type observation struct {
	message        map[string]any
	offset         int
	id, tool, text string
}

func historyCut(o observation, ready int) cacheCut {
	_, item := historyItem(o.id, o.tool, o.text)
	return cacheCut{o: o, short: receipt(o, item, false), ready: ready, archive: true}
}

func receipt(o observation, item Item, preview bool) string {
	body := o.text
	if preview {
		// Omit the L1 size report and lookup instructions from the excerpt.
		_, body, _ = strings.Cut(body, "\n")
		_, body, _ = strings.Cut(body, "\n")
	}
	const edge = 192
	if len(body) <= 2*edge {
		return ""
	}
	head, tail := boundary(body, edge), boundary(body, len(body)-edge)
	return fmt.Sprintf("[DevFlow · %s · 原文 %d B · devflow_obs({action:\"recall\",id:%q})]\n%s\n…\n%s",
		o.tool, item.Bytes, item.ID, body[:head], body[tail:])
}

func (p *Projection) shorten(o observation, short string, preview bool) bool {
	if short == "" || len(short) >= len(o.text) {
		return false
	}
	// Never replace the message itself. PiG uses message identity to restore
	// interleaved system messages and tool declarations at their old offsets.
	o.message["content"] = []any{map[string]any{"type": "text", "text": short}}
	delta := len(o.text) - len(short)
	p.SavedBytes += delta
	if preview {
		p.Previews++
		p.PreviewSavedBytes += delta
	} else {
		p.Reads++
		p.ReadSavedBytes += delta
	}
	return true
}

// A scope starts at a host dispatch or a successful role assignment. Reads
// stay in full unless we see the matching successful plan or completion.
// This is rebuilt from the visible branch, never from another task's state.
type readScope struct {
	taskID    string
	architect bool
	started   int
	reads     []observation
}

// A checkpoint continuation prepends a line to the usual dispatch header.
// Descriptions can quote other tasks, so never search the body for an ID.
func (s readScope) dispatch(content string, seen int) readScope {
	header, body, _ := strings.Cut(content, "\n")
	continuation, resume := strings.CutPrefix(header, "【继续执行 ")
	if resume {
		header, _, _ = strings.Cut(body, "\n")
	}
	header, ok := strings.CutPrefix(header, "[DevFlow 任务派发 · ")
	const marker = " · 角色 "
	i := strings.LastIndex(header, marker)
	if !ok || i <= 0 || !strings.HasSuffix(header, "]") {
		return readScope{}
	}
	id := header[:i]
	if resume {
		if !strings.HasPrefix(continuation, id+"】沿用第 ") {
			return readScope{}
		}
		if id == s.taskID {
			return s // Same attempt, including its earlier reads and elapsed replies.
		}
	}
	return readScope{taskID: id, started: seen}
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
		return s.taskID != "" && strings.TrimSpace(summary) != "" &&
			(id == "" || s.taskID == id) &&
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

func (c *cachePlan) considerRead(a *Archive, mode historyMode, o observation) {
	ready := c.seen + previewSends
	if strings.HasPrefix(o.text, "[DevFlow 已精简 ") {
		if item, ok := a.MatchPreview(o.tool, o.text); ok {
			c.pending = append(c.pending, cacheCut{o: o, short: receipt(o, item, true), ready: ready})
		}
		return // Never archive a preview as the original.
	}
	if o.tool == "bash" || len(o.text) < HistoryThreshold || len(o.text) > ArchiveLimit {
		return
	}
	if c.scope.taskID != "" || c.scope.architect {
		c.scope.reads = append(c.scope.reads, o)
	} else if mode == ordinaryChat {
		c.pending = append(c.pending, historyCut(o, ready))
	}
}

// Project edits only the SDK's request copy. Replay the same deterministic
// schedule after a retry or reload. Only completed assistant replies age a
// result, so calling this hook twice without a reply cannot advance it.
func (a *Archive) Project(messages []any) Projection {
	return a.ProjectForProvider(messages, "")
}

// ProjectForProvider uses the destination known before sending this request.
// Replay each earlier request with its own destination, before reading its usage.
func (a *Archive) ProjectForProvider(messages []any, nextProvider string) Projection {
	var stats Projection
	var plan cachePlan
	var mode historyMode
	models := a.policies()
	calls := make(map[string]map[string]any)
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		pos := plan.offset
		plan.offset += messageBytes(m)
		if m["role"] != "assistant" {
			plan.observe(m)
		}
		switch m["role"] {
		case "assistant":
			clear(calls)
			// Reproduce a sent projection before observing that reply's usage.
			stop, _ := m["stopReason"].(string)
			paid := SuccessfulRequest(stop)
			provider, _ := m["provider"].(string)
			if paid {
				plan.nextProvider = provider
				plan.apply(a, &stats)
			}
			model, _ := m["model"].(string)
			key := modelKey{provider, model}
			budget := models[key].budget(m)
			// An unsuccessful attempt with no usage cannot warm the cache.
			if paid || budget.prompt > 0 {
				plan.observe(m)
			}
			if budget.prompt > 0 {
				// PiG counts nonzero usage even on an interrupted request.
				plan.previousPrompt = budget.prompt
				plan.reportedCache = plan.reportedCache || budget.reportsCache
			}
			if !paid {
				continue
			}
			// A truncated reply consumed this projection without completing a
			// turn. Keep its boundary, but don't age previews or accept tools.
			if stop != "length" {
				plan.seen++
			}
			plan.recordPrompt(pos, stats.SavedBytes, key, budget)
			if stop == "length" {
				continue
			}
			blocks, _ := m["content"].([]any)
			for _, block := range blocks {
				call, _ := block.(map[string]any)
				if id, _ := call["id"].(string); id != "" && call["type"] == "toolCall" {
					calls[id] = call
				}
			}
		case "user":
			plan.waiting = false
			if mode != workflowChat {
				mode = ordinaryChat
			}
		case "custom":
			switch m["customType"] {
			case "devflow.task":
				mode = workflowChat
				plan.waiting = false
				dispatch, _ := m["content"].(string)
				plan.scope = plan.scope.dispatch(dispatch, plan.seen)
			case "devflow.replan":
				mode = workflowChat
				plan.waiting = false
				plan.scope = readScope{architect: true, started: plan.seen}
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
				plan.waiting = false
				// A running task may re-confirm its assigned role after recovery.
				// The next dispatch, not this confirmation, starts a new attempt.
				if architect := args["role"] == "architect"; plan.scope.architect != architect {
					plan.scope = readScope{architect: architect, started: plan.seen}
				}
			case "task_workflow":
				if args["action"] == "status" || (args["action"] == "plan" && strings.HasPrefix(text, "当前工作流策略为 auto，")) {
					continue
				}
				// Blocked or paused tasks can have no current dispatch. Only
				// a verified final receipt allows a later user turn to start fresh.
				mode = workflowChat
				if plan.scope.closes(args, text) {
					if strings.HasPrefix(text, "工作流全部任务已完成") {
						mode = awaitUser
					}
					plan.flow.close(args, plan.scope.taskID, plan.seen-plan.scope.started)
					plan.closeReads(plan.scope.reads)
					plan.scope = readScope{}
				} else if args["action"] == "block" {
					plan.scope = readScope{}
				}
			case "read", "ls", "grep", "find", "bash":
				plan.considerRead(a, mode, observation{message: m, offset: pos, id: id, tool: tool, text: text})
			}
		}
	}
	before := stats.SavedBytes
	plan.nextProvider = nextProvider
	rebuild := plan.apply(a, &stats)
	if stats.SavedBytes > before {
		stats.NewSavedTokens = (stats.SavedBytes - before) / 4
		stats.RebuildTokens = (rebuild + 3) / 4
		stats.PreviousPromptTokens = plan.previousPrompt
		stats.PreviousReportedCache = plan.reportedCache
		stats.RebuildPremium = plan.budget.rebuild
	}
	return stats
}

// SuccessfulRequest identifies replies that commit the projected request
// both in the live usage meter and when replaying the branch.
func SuccessfulRequest(stop string) bool {
	return stop == "stop" || stop == "toolUse" || stop == "length"
}
