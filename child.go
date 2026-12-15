package devflow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

type child struct {
	*sdk.AgentSession
	bar                        *statusBar
	log                        *trace.Log
	cwd                        string
	seen                       reads
	model, thinking            string
	requested, sessionID, file string
	evidence                   []string
	failedTool                 bool
}

func number(v any) *int64 {
	switch n := v.(type) {
	case float64:
		i := int64(n)
		return &i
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
	if delta := s.seen.changes(s.cwd); delta != "" {
		text = delta + "\n" + text
		emit(trace.Event{Event: "context.stale_read", SharedBytes: len(delta)})
	}
	s.evidence = nil
	s.failedTool = false
	var first *int64
	var turn int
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
			first = nil
			stop = ""
			started = time.Now()
			emit(trace.Event{Event: "turn.start", Model: s.model, Thinking: s.thinking, RequestID: fmt.Sprintf("r%d", turn)})
		case "auto_compaction_start", "auto_compaction_end", "auto_retry_start", "auto_retry_end":
			emit(trace.Event{Event: e["type"].(string)})
		case "message_update":
			if first == nil && !started.IsZero() {
				delta, _ := e["assistantMessageEvent"].(map[string]any)
				if delta["type"] == "text_delta" {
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
			event := trace.Event{Event: "assistant.end", FirstTextMS: first, Status: stop, RequestID: fmt.Sprintf("r%d", turn)}
			if !started.IsZero() {
				ms := time.Since(started).Milliseconds()
				event.ElapsedMS = &ms
			}
			if u, ok := m["usage"].(map[string]any); ok && stop != "error" && stop != "aborted" {
				event.Usage = &trace.Usage{Input: number(u["input"]), Output: number(u["output"]), CacheRead: number(u["cacheRead"]), CacheWrite: number(u["cacheWrite"])}
			}
			emit(event)
		case "tool_execution_start", "tool_execution_end":
			event := trace.Event{Event: "tool.start", RequestID: fmt.Sprintf("r%d", turn), ToolCallID: idFor(e["toolCallId"]), ParentToolCallID: idFor(e["parentToolCallId"])}
			event.ToolName, _ = e["toolName"].(string)
			if event.Event == "tool.start" && e["type"] == "tool_execution_start" {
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
				event.Event = "tool.end"
				if at, ok := starts[event.ToolCallID]; ok {
					ms := time.Since(at).Milliseconds()
					event.ElapsedMS = &ms
				}
				event.Status = "ok"
				if e["isError"] != false {
					event.Status = "error"
					s.failedTool = true
				} else if event.ToolCallID != "" && len(s.evidence) < 64 {
					s.evidence = append(s.evidence, event.ToolCallID+":"+event.ToolName)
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
	if s.log.Enabled() {
		if usage, err := s.GetContextUsage(); err == nil && usage != nil {
			emit(trace.Event{Event: "context.usage", Tokens: usage.Tokens, Window: usage.ContextWindow})
		}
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
