package devflow

import (
	"errors"
	"slices"
	"strings"

	"devflow/internal/sol"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Only tools with a successful, text-only result can create an observation.
// Never treat a mutation, an evidence receipt or a failed command as a read.
func (e *efficiency) archiveText(name string, r sdk.AgentToolResult, nested bool) (string, bool) {
	if !e.preview || r.IsError || slices.Contains(e.cfg.Excluded, name) || len(r.Content) == 0 {
		return "", false
	}
	for _, p := range r.Content {
		if p.Type != "text" {
			return "", false
		}
	}
	switch name {
	case "read", "grep", "find", "ls", "codemode", "architect_codemode", "docs_codemode":
	case "flow_bash":
		code, ok := exitCode(r.StructuredContent)
		if !ok || code != 0 || slices.Contains(e.cfg.Excluded, "bash") {
			return "", false
		}
		if nested {
			out, ok := structuredField(r.StructuredContent, "output").(string)
			return out, ok
		}
	default:
		return "", false
	}
	text := r.Text()
	return text, !strings.Contains(text, sol.ReceiptPrefix)
}

func (e *efficiency) project(ctx sdk.Context, archive *sol.Archive, name string, r sdk.AgentToolResult, batch *sol.Batch) sdk.AgentToolResult {
	if archive == nil || archive != e.archive.Load() || ctx.Err() != nil {
		return r
	}
	text, ok := e.archiveText(name, r, false)
	if !ok {
		return r
	}
	if batch == nil && !archive.EligibleSize(len(text)) {
		return r
	}
	if e.archiveAccess(ctx, ctx.Cwd()) != nil {
		return r
	}
	if shown := archive.Stage(ctx.ToolCallID(), name, text, batch); shown != text {
		r.Content = []sdk.ToolResultContent{{Type: "text", Text: shown}}
	}
	return r
}

func (e *efficiency) queryWrapper(cwd string, def sdk.ToolDefinition) sdk.ToolDefinition {
	execute := def.Execute
	def.Execute = func(ctx sdk.Context, args map[string]any) (any, error) {
		if err := checkActive(ctx, cwd, def.Name); err != nil {
			return nil, err
		}
		archive := e.archive.Load()
		value, err := execute(ctx, args)
		if err != nil {
			return nil, err
		}
		result, ok := value.(sdk.AgentToolResult)
		if !ok {
			return value, nil
		}
		return e.project(ctx, archive, def.Name, result, nil), nil
	}
	return def
}

func (e *efficiency) lookup(ctx sdk.Context, cwd string, a *sol.Archive, name string, raw []byte) (any, error) {
	if a == nil || a != e.archive.Load() || ctx.Err() != nil {
		return nil, errors.New("归档派发已失效")
	}
	if err := e.archiveAccess(ctx, cwd); err != nil {
		return nil, err
	}
	return a.Lookup(name, raw)
}

func (s *child) settle(event map[string]any, name string) {
	a := s.eff.archive.Load()
	if a == nil || event["parentToolCallId"] != nil {
		return
	}
	id, _ := event["toolCallId"].(string)
	result, _ := event["result"].(map[string]any)
	parts, _ := result["content"].([]any)
	var lines []string
	for _, part := range parts {
		block, _ := part.(map[string]any)
		line, ok := block["text"].(string)
		if !ok || block["type"] != "text" {
			return
		}
		lines = append(lines, line)
	}
	body := strings.Join(lines, "\n")
	if name == sol.Direct {
		details, _ := result["details"].(map[string]any)
		if event["isError"] == false && details["recall"] == true {
			s.eff.report(trace.Event{Event: "sol.recall", AfterBytes: len(body)})
		}
		return
	}
	usage := a.Settle(id, name, body, event["isError"] == false)
	if line := s.eff.savings.preview(name, usage); s.bar != nil && line != "" {
		s.previews = append(s.previews, line)
	}
}
