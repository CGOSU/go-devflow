package devflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"devflow/internal/roles"

	"github.com/MichaelKinsy/PiG/ai"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func queryDefinition(cwd, name string) (d sdk.BuiltinToolDefinition, ok bool, err error) {
	switch name {
	case "read":
		d, err = sdk.CreateReadToolDefinition(cwd, nil)
	case "grep":
		d, err = sdk.CreateGrepToolDefinition(cwd, nil)
	case "find":
		d, err = sdk.CreateFindToolDefinition(cwd, nil)
	case "ls":
		d, err = sdk.CreateLsToolDefinition(cwd, nil)
	default:
		return d, false, nil
	}
	return d, true, err
}

// SDK Context.ExecuteTool routes to the parent in PiG 0.9.0. Only bind the
// child definitions selected by openChild; never consult the parent registry.
func (e *efficiency) callScriptTool(ctx sdk.Context, defs []sdk.ToolDefinition, signal context.Context, id, name string, raw json.RawMessage) (sdk.AgentToolResult, error) {
	var zero sdk.AgentToolResult
	for _, d := range defs {
		if name != d.Name {
			continue
		}
		var args map[string]any
		if err := json.Unmarshal(raw, &args); err != nil {
			return zero, err
		}
		if d.PrepareArguments != nil {
			prepared, err := d.PrepareArguments(args)
			if err != nil {
				return zero, err
			}
			wire, err := json.Marshal(prepared)
			if err != nil {
				return zero, err
			}
			raw = wire
		}
		valid, err := ai.ValidateToolArgumentsSchema(name, d.Parameters, raw)
		if err != nil {
			return zero, err
		}
		args = nil
		if err := json.Unmarshal(valid, &args); err != nil {
			return zero, err
		}
		query, ok, err := queryDefinition(ctx.Cwd(), name)
		if err != nil {
			return zero, err
		}
		if ok {
			if err := checkActive(ctx, ctx.Cwd(), name); err != nil {
				return zero, err
			}
			return query.ExecuteWith(ctx, id, args, signal, nil)
		}
		switch name {
		case "flow_edit", "flow_write", "flow_bash":
			d, err = scopedTool(ctx.Cwd(), roles.Developer, strings.TrimPrefix(name, "flow_"), e, id, signal)
			if err != nil {
				return zero, err
			}
		case "flow_lookup", "obs_recall", "flow_git":
		default:
			return zero, errors.New("不允许的脚本工具")
		}
		value, err := d.Execute(ctx, args)
		if err != nil {
			return zero, err
		}
		switch r := value.(type) {
		case sdk.AgentToolResult:
			return r, nil
		case string:
			return sdk.AgentToolResult{Content: []sdk.ToolResultContent{{Type: "text", Text: r}}}, nil
		}
		return zero, errors.New("无法识别的脚本回执")
	}
	return zero, errors.New("不可用的脚本工具")
}
