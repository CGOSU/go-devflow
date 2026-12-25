package devflow

import (
	"encoding/json"
	"errors"
	"fmt"

	"devflow/internal/policy"
	"devflow/internal/sol"
	"devflow/internal/state"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// In-memory PiG sessions leave no tool output behind on disk.
func (c *controller) restoreObservations(ctx sdk.Context, sid string) {
	if sid == "" {
		return
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return
	}
	file, err := ctx.GetSessionFile()
	if err != nil || file == nil || *file == "" {
		return
	}
	dir, err := state.ObservationDir(ctx.Cwd(), sid, *file)
	if err == nil {
		c.obs.Open(dir)
	}
}

func (c *controller) shouldPreviewTool(ctx sdk.Context, toolName string) bool {
	if !sol.PreviewTool(toolName) {
		return false
	}
	return c.observationEnabled(ctx)
}

func (c *controller) observationEnabled(ctx sdk.Context) bool {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return false
	}
	cfg, err := c.effectiveConfig(ctx.Cwd())
	if err != nil {
		return false
	}
	return cfg.PreviewEnabled()
}

func (c *controller) obsTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:          policy.ToolObs,
		Label:         "回查归档",
		ExecutionMode: "parallel",
		Description:   fmt.Sprintf("只读回查当前会话中被 DevFlow 精简的工具原文。action 可选 list、search、recall。recall 每页最多 %d KiB，按 nextOffset 续读。", sol.RecallPageSize>>10),
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"action": sdk.Schema{"type": "string", "enum": []string{"list", "search", "recall"}},
				"id":     sdk.Schema{"type": "string", "description": "归档编号（df_...）"},
				"query":  sdk.Schema{"type": "string", "description": "search 关键词（1-256 字节单行文本）"},
				"offset": sdk.Schema{"type": "integer", "minimum": 0, "description": "list 条数偏移，或 search/recall 的 UTF-8 字节偏移"},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
		Execute: func(ctx sdk.Context, args map[string]any) (any, error) {
			trusted, err := ctx.IsProjectTrusted()
			if err != nil || !trusted {
				return nil, errors.New("仅在受信任项目中可用")
			}
			b, err := json.Marshal(args)
			if err != nil {
				return nil, err
			}
			var q sol.Query
			if err := json.Unmarshal(b, &q); err != nil {
				return nil, err
			}
			res, err := c.obs.Lookup(q)
			if err != nil {
				return nil, err
			}
			out, err := json.Marshal(res)
			if err != nil {
				return nil, err
			}
			return string(out), nil
		},
	}
}
