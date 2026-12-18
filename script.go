package devflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"devflow/internal/sol"

	"github.com/MichaelKinsy/PiG/ai"
	ext "github.com/MichaelKinsy/PiG/coding/extension"
	native "github.com/MichaelKinsy/PiG/coding/extension/builtin/codemode"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Keep the host loadout for MCP and "only" mode: neither MCP functions
// nor the host's tool-hiding hook can cross the child SDK boundary.
func canBridge(ctx sdk.Context, tools []string) bool {
	settings, err := ctx.GetSettings()
	mode, _ := settings["codemode"].(map[string]any)
	return err == nil && mode["mode"] != native.ModeOnly && !slices.ContainsFunc(tools, func(t string) bool { return strings.HasPrefix(t, "mcp__") })
}

// Child extensions cannot install a context hook. Run the same PiG executor
// via a child custom tool, before the tool result enters model history.
func (e *efficiency) scriptTool(cwd string, defs []sdk.ToolDefinition) sdk.ToolDefinition {
	def := native.Definition(native.Options{DisableModels: true})
	var params sdk.Schema
	var grammar sdk.ConstrainedSampling
	if json.Unmarshal(def.Parameters, &params) != nil || json.Unmarshal(def.ConstrainedSampling, &grammar) != nil {
		panic("invalid PiG codemode declaration")
	}
	return sdk.ToolDefinition{Name: def.Name, Label: def.Label, ExecutionMode: "sequential",
		Parameters: params, PromptSnippet: def.PromptSnippet, PromptGuidelines: def.PromptGuidelines, Exposure: sdk.ToolExposureModelOnly, ConstrainedSampling: grammar,
		Description: def.Description + archiveHelp, Execute: func(ctx sdk.Context, args map[string]any) (any, error) {
			if err := checkActive(ctx, cwd, "codemode"); err != nil {
				return nil, err
			}
			return e.script(ctx, args, defs)
		}}
}

const archiveHelp = ` 本次派发内可在脚本中用 await tools.devflow_obs_list({offset:0}) 列出已归档结果、devflow_obs_search({id,query,offset:0}) 字面搜索或 devflow_obs_recall({id,offset:0}) 按 UTF-8 字节取回历史文本。不是当前文件或验收凭证。`

// This executor runs inside the extension, so its nested calls do not
// produce separate host events. Only executor-generated details are receipts.
func (s *child) scriptReceipts(event map[string]any, parent string) {
	result, _ := event["result"].(map[string]any)
	details, _ := result["details"].(map[string]any)
	calls, _ := details["calls"].([]any)
	for i, value := range calls {
		call, _ := value.(map[string]any)
		if call["status"] != native.StatusOK {
			s.failedTool = true
			continue
		}
		if event["isError"] != false || parent == "" || len(s.evidence) >= 64 {
			continue
		}
		switch name := call["name"]; name {
		case "read", "grep", "find", "ls", "flow_lookup", "flow_git", "flow_bash", "flow_edit", "flow_write":
			s.evidence = append(s.evidence, fmt.Sprintf("%s/%d:%s", parent, i+1, name))
		}
	}
}

// PiG Code Mode reads only its store entries from the active branch.
type scriptStore struct {
	ext.ReadonlySessionManager
	entries []ext.SessionEntry
}

func (s scriptStore) GetBranch(...string) []ext.SessionEntry { return s.entries }
func (e *efficiency) script(ctx sdk.Context, args map[string]any, defs []sdk.ToolDefinition) (any, error) {
	archive := e.archive.Load()
	if archive == nil {
		return nil, errors.New("脚本派发已结束")
	}
	var batch sol.Batch
	var serial atomic.Int32
	var pending sync.RWMutex
	var sequential sync.Mutex
	var tools []ext.AgentTool
	for _, d := range defs {
		params, err := json.Marshal(d.Parameters)
		if err != nil {
			return nil, err
		}
		var output []byte
		if d.OutputSchema != nil {
			output, err = json.Marshal(d.OutputSchema)
			if err != nil {
				return nil, err
			}
		}
		tools = append(tools, ext.AgentTool{Name: d.Name, Label: d.Label, Description: d.Description, Parameters: params, OutputSchema: output, ExecutionMode: ext.ToolExecutionMode(d.ExecutionMode)})
	}
	for _, name := range []string{sol.List, sol.Search, sol.Recall} {
		tools = append(tools, ext.AgentTool{Name: name, Description: archiveHelp, Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"offset":{"type":"integer"},"query":{"type":"string"}}}`), OutputSchema: json.RawMessage(`{"type":"object"}`)})
	}
	branch, err := e.manager.GetBranch(nil)
	if err != nil {
		return nil, err
	}
	store := scriptStore{}
	for _, entry := range branch {
		if entry["type"] != "custom" || entry["customType"] != native.StoreEntryType {
			continue
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		var item ext.CustomEntry
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		store.entries = append(store.entries, item)
	}
	run, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-run.Done():
		}
	}()
	base := ext.NewContext(ctx.Cwd(), nil, ctx.Err, ext.ContextActions{SessionManager: store})
	tc := ext.NewToolContext(base, ctx.ToolCallID(), run, ext.ToolActions{
		GetCallableTools: func() []ext.AgentTool { return tools },
		AppendEntry:      func(name string, data any) error { _, err := e.manager.AppendCustomEntry(name, data); return err },
		ExecuteTool: func(signal context.Context, id, name string, raw json.RawMessage, _ ext.ExecuteToolOptions) (ext.AgentToolCallOutcome, error) {
			pending.RLock()
			defer pending.RUnlock()
			if name == "flow_bash" || name == "flow_edit" || name == "flow_write" {
				sequential.Lock()
				defer sequential.Unlock()
			}
			ext.CallInitiated(signal)
			var out ext.AgentToolCallOutcome
			if run.Err() != nil || signal.Err() != nil || ctx.Err() != nil || archive != e.archive.Load() {
				return out, errors.New("脚本已失效")
			}
			switch name {
			case sol.List, sol.Search, sol.Recall:
				batch.Queried.Store(true)
				value, err := e.lookup(ctx, ctx.Cwd(), archive, name, raw)
				if err != nil {
					return out, err
				}
				out.ToolCall = ai.ToolCall{Name: name, ID: id + "/archive"}
				out.Result.StructuredContent, err = json.Marshal(value)
				return out, err
			}
			callID := fmt.Sprintf("%s/%d", id, serial.Add(1))
			got, err := e.callScriptTool(ctx, defs, signal, callID, name, raw)
			if err != nil {
				return out, err
			}
			if text, ok := e.archiveText(name, got, true); ok && signal.Err() == nil {
				archive.Capture(&batch, name, text)
			}
			out.IsError = got.IsError
			out.ToolCall = ai.ToolCall{ID: callID, Name: name}
			for _, part := range got.Content {
				switch part.Type {
				case "text":
					out.Result.Content = append(out.Result.Content, ai.TextContent{Text: part.Text})
				case "image":
					out.Result.Content = append(out.Result.Content, ai.ImageContent{Data: part.Data, MimeType: part.MimeType})
				}
			}
			if got.StructuredContent != nil {
				out.Result.StructuredContent, err = json.Marshal(got.StructuredContent)
			}
			return out, err
		},
	})
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	got, err := native.Execute(ext.WithToolContext(run, tc), ctx.ToolCallID(), raw, nil, native.Options{DisableModels: true})
	cancel()
	// Do not let an unfinished nested operation outlive its dispatch.
	pending.Lock()
	pending.Unlock()
	if err != nil {
		return nil, err
	}
	result := sdk.AgentToolResult{IsError: got.IsError, Details: got.Details}
	for _, part := range got.Content {
		switch v := part.(type) {
		case ai.TextContent:
			result.Content = append(result.Content, sdk.ToolResultContent{Type: "text", Text: v.Text})
		case ai.ImageContent:
			result.Content = append(result.Content, sdk.ToolResultContent{Type: "image", Data: v.Data, MimeType: v.MimeType})
		default:
			return nil, fmt.Errorf("未知脚本输出 %T", v)
		}
	}
	if details, ok := got.Details.(native.ToolDetails); ok {
		for _, call := range details.Calls {
			if call.Status != native.StatusOK {
				return result, nil
			}
		}
	}
	return e.project(ctx, archive, "codemode", result, &batch), nil
}
