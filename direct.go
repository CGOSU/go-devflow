package devflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"devflow/internal/sol"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// The child-only tool is not in the parent's registry. Authorize against
// the resolved sources, not a fictitious parent devflow_obs permission.
func directSources(tools, excluded []string) []string {
	if slices.Contains(excluded, sol.Direct) {
		return nil
	}
	var sources []string
	for _, name := range tools {
		switch name {
		case "read", "grep", "find", "ls":
			if !slices.Contains(excluded, name) {
				sources = append(sources, name)
			}
		}
	}
	if len(sources) > 0 && slices.Contains(tools, "bash") && !slices.Contains(excluded, "bash") && !slices.Contains(excluded, "flow_bash") {
		sources = append(sources, "bash")
	}
	return sources
}

func (e *efficiency) archiveAccess(ctx sdk.Context, cwd string) error {
	if len(e.directSources) > 0 {
		return checkActive(ctx, cwd, e.directSources...)
	}
	return checkActive(ctx, cwd, "codemode")
}

func (e *efficiency) directTool(cwd string) sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name: sol.Direct, Label: "回查本次派发", ExecutionMode: "sequential",
		Description: "仅回查本角色本次派发的 df_ 历史文本，不是当前文件或验收凭证。list 倒序列出，search 按 id 和单行 query 字面搜索，recall 按 id 取最多 4096 字节。nextOffset 续页：列表计条，其余按 UTF-8 字节。旧 obs_ 用 obs_recall。",
		Parameters: sdk.Schema{"type": "object", "required": []string{"action"}, "additionalProperties": false, "properties": map[string]any{
			"action": sdk.Schema{"type": "string", "enum": []string{"list", "search", "recall"}},
			"id":     sdk.Schema{"type": "string", "pattern": "^df_[0-9a-f]{24}$"},
			"query":  sdk.Schema{"type": "string", "minLength": 1, "maxLength": 256},
			"offset": sdk.Schema{"type": "integer", "minimum": 0},
		}},
		Execute: func(ctx sdk.Context, args map[string]any) (any, error) {
			archive := e.archive.Load()
			name, err := directAction(args)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(args)
			if err != nil {
				return nil, err
			}
			result, err := e.lookup(ctx, cwd, archive, name, raw)
			if err != nil {
				return nil, err
			}
			if name == sol.Recall {
				page, ok := result.(map[string]any)
				if !ok {
					return nil, errors.New("归档分页格式异常")
				}
				body := fmt.Sprintf("[offset=%v nextOffset=%v eof=%v]\n%s", page["offset"], page["nextOffset"], page["eof"], page["text"])
				return sdk.AgentToolResult{
					Content: []sdk.ToolResultContent{{Type: "text", Text: body}},
					Details: map[string]any{"recall": true},
				}, nil
			}
			body, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			return string(body), nil
		},
	}
}

func directAction(args map[string]any) (string, error) {
	_, id := args["id"]
	_, query := args["query"]
	switch args["action"] {
	case "list":
		if !id && !query {
			return sol.List, nil
		}
	case "search":
		if id && query {
			return sol.Search, nil
		}
	case "recall":
		if id && !query {
			return sol.Recall, nil
		}
	}
	return "", errors.New("list 仅接受 offset；search 需要 id 和 query；recall 需要 id")
}
