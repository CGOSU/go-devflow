package devflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"devflow/internal/sol"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Each instance belongs to a single role session, including across multiple
// prompts. Never attach a global context handler to the parent conversation.
type efficiency struct {
	preview                      bool
	architect                    bool
	bridge                       bool
	directSources                []string
	packAfter                    string
	afterDelivery                bool
	archive                      atomic.Pointer[sol.Archive]
	files                        *fileEvidence
	bar                          *statusBar
	savings                      *savingsMeter
	cfg                          sol.Config
	emit                         func(trace.Event)
	manager                      sdk.SessionManager
	id                           string
	pending                      bool
	turns, tasks, future, window int
	settings                     sdk.CompactionSettings
	budget                       sol.Budget
}

func (e *efficiency) report(event trace.Event) {
	e.savings.observe(event)
	if e.emit != nil {
		e.emit(event)
	}
}

func (e *efficiency) recallTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{Name: "obs_recall", Label: "查看历史输出", Description: "按 id 取回本角色历史工具原文，可指定字节 offset。历史内容不代表当前文件。", Parameters: sdk.Schema{
		"type": "object", "properties": map[string]any{"id": sdk.Schema{"type": "string"}, "offset": sdk.Schema{"type": "integer", "minimum": 0}}, "required": []string{"id"}, "additionalProperties": false},
		Execute: func(ctx sdk.Context, args map[string]any) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			handle, _ := args["id"].(string)
			offset := 0
			if n := number(args["offset"]); n != nil {
				offset = int(*n)
			}
			return e.recall(handle, offset)
		}}
}

func (e *efficiency) recall(handle string, offset int) (string, error) {
	invalid := errors.New("当前角色没有该归档或内容校验失败")
	key, ok := strings.CutPrefix(handle, "obs_")
	id, hash, found := strings.Cut(key, "_")
	if !ok || !found || len(hash) != 24 || id == "" || len(id) > 80 {
		return "", invalid
	}
	entry, err := e.manager.GetEntry(id)
	if err != nil || entry["id"] != id {
		return "", invalid
	}
	msg, _ := entry["message"].(map[string]any)
	text := e.cfg.Observation(msg)
	if entry["type"] == "custom" && entry["customType"] == sol.EvidenceEntry && e.cfg.Reducer {
		text, _ = entry["data"].(string)
	}
	if text == "" || sol.Handle(e.id, id, text) != handle {
		return "", invalid
	}
	page, end, err := sol.Page(text, offset)
	if err != nil {
		return "", err
	}
	e.report(trace.Event{Event: "sol.recall", AfterBytes: len(page)})
	return fmt.Sprintf("[历史原文 bytes %d..%d/%d]\n%s", offset, end, len(text), page), nil
}

// Only inspect a projection when a large result was observed, or on resume.
// Count projected assistant replies after the result, not task numbers.
func (s *child) pack(ctx context.Context, forecast int) {
	e := s.eff
	if !e.cfg.ObservationPack || !e.pending {
		return
	}
	projection, err := e.manager.BuildSessionProjection()
	if err != nil {
		e.report(trace.Event{Event: "sol.pack", Status: "projection_failed"})
		return
	}
	e.pending = false
	// Previously delivered or restored results stay as sent. Only new
	// entries may create edits; a missing boundary is not permission to pack.
	entries := projection.Entries
	if e.packAfter != "" {
		for len(entries) > 0 {
			entry := entries[0]
			entries = entries[1:]
			if entry.SourceEntry["id"] == e.packAfter {
				break
			}
		}
	}
	suffix, sends := 0, 0
	var edits []trace.Event
	for i := len(entries) - 1; i >= 0 && ctx.Err() == nil; i-- {
		entry := entries[i]
		for j := len(entry.Messages) - 1; j >= 0; j-- {
			msg := entry.Messages[j]
			if msg["role"] == "assistant" {
				sends++
			}
			size := sdk.EstimateTokens(msg)
			if text := e.cfg.Observation(msg); text != "" && len(entry.Messages) == 1 {
				source, _ := entry.SourceEntry["message"].(map[string]any)
				id, _ := entry.SourceEntry["id"].(string)
				if id != "" && e.cfg.Observation(source) == text {
					placeholder := sol.Placeholder(sol.Handle(e.id, id, text), text)
					replacement := estimateText(placeholder)
					switch {
					case sends < 2:
						e.pending = true
					case !e.cfg.PackWorthwhile(size, replacement, suffix, forecast):
						e.report(trace.Event{Event: "sol.pack", Status: "keep_prefix", BeforeBytes: len(text), Forecast: forecast})
					default:
						if _, err := e.manager.AppendContextEdit(id, map[string]any{"content": placeholder}); err != nil {
							e.report(trace.Event{Event: "sol.pack", Status: "edit_failed"})
						} else {
							saved := size - replacement
							size = replacement
							edits = append(edits, trace.Event{Event: "sol.pack", Status: "packed", BeforeBytes: len(text), AfterBytes: len(placeholder), Forecast: forecast, SavedTokens: saved})
						}
					}
				}
			}
			suffix += size
		}
	}
	if len(edits) > 0 {
		if err := s.RefreshContext(); err != nil {
			e.report(trace.Event{Event: "sol.pack", Status: "refresh_failed"})
			return
		}
		for _, edit := range edits {
			e.report(edit)
		}
	}
}

func estimateText(text string) int {
	return sdk.EstimateTokens(map[string]any{"role": "toolResult", "content": text})
}

func (s *child) boundary(ctx context.Context) {
	e := s.eff
	if e == nil || ctx.Err() != nil {
		return
	}
	if e.afterDelivery {
		e.afterDelivery = false
		if e.pending {
			leaf, err := e.manager.GetLeafID()
			if err != nil || leaf == nil {
				// Keep the fence until the old prefix can be identified.
				e.afterDelivery = true
			} else {
				e.pending = false
				e.packAfter = *leaf
			}
		}
		// No speculative savings on a follow-up; window pressure still wins.
		s.compactBeforePrompt(ctx, 0)
		return
	}
	forecast := max(1, e.future) * max(1, min(8, e.turns/max(1, e.tasks)))
	if !s.compactBeforePrompt(ctx, forecast) {
		s.pack(ctx, forecast)
	}
}

func (s *child) observeTool(event map[string]any, name string) {
	if s.eff != nil && s.eff.preview {
		s.settle(event, name)
		return
	}
	if s.eff == nil || !s.eff.cfg.Eligible(name) || event["isError"] != false || event["parentToolCallId"] != nil {
		return
	}
	result, _ := event["result"].(map[string]any)
	parts, _ := result["content"].([]any)
	size := 0
	for _, part := range parts {
		b, _ := part.(map[string]any)
		text, _ := b["text"].(string)
		size += len(text)
	}
	if size > sol.Threshold {
		s.eff.pending = true
	}
}
