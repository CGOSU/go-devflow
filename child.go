package devflow

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"devflow/internal/sol"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

type child struct {
	*sdk.AgentSession
	bar                        *statusBar
	eff                        *efficiency
	log                        *trace.Log
	cwd                        string
	seen                       reads
	model, thinking            string
	requested, sessionID, file string
	evidence                   []string
	failedTool                 bool
	previews                   []string
}

func number(v any) *int64 {
	switch n := v.(type) {
	case float64:
		i := int64(n)
		return &i
	case interface{ Int64() (int64, error) }:
		if i, err := n.Int64(); err == nil {
			return &i
		}
	case int64:
		return &n
	case int:
		i := int64(n)
		return &i
	}
	return nil
}

// PiG's Prompt waits for subscribed events. A nil return alone doesn't mean
// the provider succeeded: cancellation and provider errors can also settle.
func (s *child) Prompt(ctx context.Context, text string, emit func(trace.Event)) (string, error) {
	if s.eff != nil {
		if s.eff.files != nil {
			s.eff.files.reset()
		}
		if s.eff.preview {
			s.eff.archive.Store(&sol.Archive{Direct: len(s.eff.directSources) > 0, Architect: s.eff.architect})
			defer s.eff.archive.Store(nil)
		}
		s.eff.emit = emit
		defer func() { s.eff.emit = nil }()
	}
	s.boundary(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if delta := s.seen.changes(s.cwd); delta != "" {
		text = delta + "\n" + text
		emit(trace.Event{Event: "context.stale_read", SharedBytes: len(delta)})
	}
	s.previews = nil
	s.evidence = nil
	s.failedTool = false
	var first, firstDelta *int64
	var turn, toolCalls int
	if s.log.Enabled() {
		since := time.Now()
		defer func() {
			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			ms := time.Since(since).Milliseconds()
			emit(trace.Event{Event: "task.metrics", Requests: turn, ToolCalls: toolCalls, ElapsedMS: &ms, HeapBytes: stats.HeapAlloc})
		}()
	}
	var stop string
	var started time.Time
	starts := map[string]time.Time{}
	paths := map[string]string{}
	calls := map[string]string{}
	idFor := func(raw any) string {
		id, _ := raw.(string)
		if id == "" {
			return ""
		}
		if calls[id] == "" {
			calls[id] = fmt.Sprintf("c%d", len(calls)+1)
		}
		return calls[id]
	}
	off := s.Subscribe(func(e map[string]any) {
		if s.bar != nil {
			kind, _ := e["type"].(string)
			s.bar.observe(true, kind, e)
		}
		switch e["type"] {
		case "turn_start":
			turn++
			first, firstDelta = nil, nil
			stop = ""
			started = time.Now()
			emit(trace.Event{Event: "turn.start", Model: s.model, Thinking: s.thinking, RequestID: fmt.Sprintf("r%d", turn)})
		case "auto_compaction_start", "auto_compaction_end", "auto_retry_start", "auto_retry_end":
			if e["type"] == "auto_compaction_end" && s.eff != nil {
				s.eff.budget.Previous = 0
				s.eff.budget.Since = 0
				s.eff.budget.Growth = 0
			}
			emit(trace.Event{Event: e["type"].(string)})
		case "message_update":
			if first == nil && !started.IsZero() {
				delta, _ := e["assistantMessageEvent"].(map[string]any)
				text, _ := delta["delta"].(string)
				if text != "" && firstDelta == nil && (delta["type"] == "thinking_delta" || delta["type"] == "toolcall_delta" || delta["type"] == "text_delta") {
					ms := time.Since(started).Milliseconds()
					firstDelta = &ms
				}
				if delta["type"] == "text_delta" && text != "" {
					ms := time.Since(started).Milliseconds()
					first = &ms
				}
			}
		case "message_end":
			m, _ := e["message"].(map[string]any)
			if m["role"] != "assistant" {
				return
			}
			stop, _ = m["stopReason"].(string)
			event := trace.Event{Event: "assistant.end", FirstTextMS: first, FirstDeltaMS: firstDelta, Status: stop, RequestID: fmt.Sprintf("r%d", turn)}
			if !started.IsZero() {
				ms := time.Since(started).Milliseconds()
				event.ElapsedMS = &ms
			}
			if u, ok := m["usage"].(map[string]any); ok && stop != "error" && stop != "aborted" {
				event.Usage = usageFields(u)
			}
			emit(event)
		case "tool_execution_start", "tool_execution_end":
			event := trace.Event{Event: "tool.start", RequestID: fmt.Sprintf("r%d", turn), ToolCallID: idFor(e["toolCallId"]), ParentToolCallID: idFor(e["parentToolCallId"])}
			event.ToolName, _ = e["toolName"].(string)
			if event.Event == "tool.start" && e["type"] == "tool_execution_start" {
				toolCalls++
				starts[event.ToolCallID] = time.Now()
			}
			if event.ToolName == "read" {
				args, _ := e["args"].(map[string]any)
				if path, ok := args["path"].(string); ok {
					paths[event.ToolCallID] = path
				}
				s.log.ReadInput(&event, args)
				event.Offset = number(args["offset"])
				event.Limit = number(args["limit"])
				if e["type"] == "tool_execution_end" && e["isError"] == false {
					result, _ := e["result"].(map[string]any)
					parts, _ := result["content"].([]any)
					s.log.ReadResult(&event, parts)
					s.seen.remember(s.cwd, paths[event.ToolCallID])
				}
			}
			if e["type"] == "tool_execution_end" {
				s.observeTool(e, event.ToolName)
				if event.ToolName == "architect_codemode" || event.ToolName == "docs_codemode" || (event.ToolName == "codemode" && s.eff != nil && s.eff.bridge) {
					s.scriptReceipts(e, event.ToolCallID)
				}
				event.Event = "tool.end"
				if at, ok := starts[event.ToolCallID]; ok {
					ms := time.Since(at).Milliseconds()
					event.ElapsedMS = &ms
				}
				event.Status = "ok"
				if e["isError"] != false {
					event.Status = "error"
					s.failedTool = true
				} else if event.ToolName != sol.Direct && event.ToolCallID != "" && len(s.evidence) < 64 {
					s.evidence = append(s.evidence, event.ToolCallID+":"+event.ToolName)
					if (event.ToolName == "flow_edit" || event.ToolName == "flow_write") && len(s.evidence) < 64 {
						result, _ := e["result"].(map[string]any)
						details, _ := result["details"].(map[string]any)
						if details["devflowValidated"] == true {
							s.evidence = append(s.evidence, event.ToolCallID+"v:flow_bash")
						}
					}
				}
			}
			emit(event)
		}
	})
	defer off()
	expand := false
	if err := s.AgentSession.Prompt(ctx, text, sdk.PromptOptions{Source: "extension", ExpandPromptTemplates: &expand}); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.log.Enabled() || s.eff != nil && s.eff.cfg.Compact {
		if usage, err := s.GetContextUsage(); err == nil && usage != nil {
			if s.eff != nil && usage.Tokens != nil {
				s.eff.budget.Observe(*usage.Tokens, turn)
				s.eff.window = usage.ContextWindow
			}
			emit(trace.Event{Event: "context.usage", Tokens: usage.Tokens, Window: usage.ContextWindow})
		}
	}
	if s.eff != nil {
		s.eff.turns += turn
		s.eff.tasks++
	}
	if stop != "stop" {
		return "", fmt.Errorf("角色回复未正常结束 (%s)，请核对后检查 /devflow status", stop)
	}
	answer, err := s.GetLastAssistantText()
	if err != nil {
		return "", err
	}
	if answer == nil || *answer == "" {
		return "", errors.New("没有收到本次回复")
	}
	return *answer, nil
}

func usageFields(u map[string]any) *trace.Usage {
	return &trace.Usage{Input: number(u["input"]), Output: number(u["output"]), CacheRead: number(u["cacheRead"]), CacheWrite: number(u["cacheWrite"])}
}
