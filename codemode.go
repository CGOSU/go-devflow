package devflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"devflow/internal/roles"
	"devflow/internal/sol"
	"github.com/MichaelKinsy/PiG/codemode"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// This uses PiG's VM, without the unrestricted model catalog or a nested
// dispatcher. Only the read tools selected by both parent and role exist.
func (e *efficiency) queryTool(cwd string, role roles.Role, active []string) (sdk.ToolDefinition, error) {
	var queries []sdk.BuiltinTool
	for _, name := range active {
		var tool sdk.BuiltinTool
		var err error
		switch name {
		case "read":
			tool, err = sdk.CreateReadTool(cwd, nil)
		case "grep":
			tool, err = sdk.CreateGrepTool(cwd, nil)
		case "find":
			tool, err = sdk.CreateFindTool(cwd, nil)
		case "ls":
			tool, err = sdk.CreateLsTool(cwd, nil)
		default:
			continue
		}
		if err != nil {
			return sdk.ToolDefinition{}, err
		}
		queries = append(queries, tool)
	}
	if len(queries) == 0 {
		return sdk.ToolDefinition{}, errors.New("只读脚本需要至少一个获准的查询工具")
	}
	name := "architect_codemode"
	if role == roles.Docs {
		name = "docs_codemode"
	}
	help := ""
	if e.preview {
		help = archiveHelp
	}
	return sdk.ToolDefinition{
		Name: name, Label: "本地只读查询", ExecutionMode: "sequential",
		Description: "用 JavaScript 批量筛选本地只读查询。await tools.read({path: ...}) 等返回文本。用 text() 或 return 输出。无模型、Shell、MCP 和写入。最多 8 KiB。" + help,
		Parameters:  sdk.Schema{"type": "object", "properties": map[string]any{"code": map[string]string{"type": "string"}}, "required": []string{"code"}},
		Execute: func(ctx sdk.Context, p map[string]any) (any, error) {
			if err := checkActive(ctx, cwd, "codemode"); err != nil {
				return nil, err
			}
			code, _ := p["code"].(string)
			run, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			go func() {
				select {
				case <-ctx.Done():
					cancel()
				case <-run.Done():
				}
			}()
			archive := e.archive.Load()
			var batch sol.Batch
			var count atomic.Int32
			// Only the actual sandbox callbacks can add receipts. Neither script text
			// nor archive lookups are evidence of a fresh query.
			var mu sync.Mutex
			var calls []map[string]string
			var tools []codemode.Tool
			if archive != nil {
				for _, tool := range []string{sol.List, sol.Search, sol.Recall} {
					tools = append(tools, codemode.Tool{Name: tool, Description: archiveHelp, Execute: func(signal context.Context, raw json.RawMessage) (json.RawMessage, error) {
						if count.Add(1) > 256 || signal.Err() != nil {
							return nil, errors.New("已超出本次查询范围")
						}
						batch.Queried.Store(true)
						value, err := e.lookup(ctx, cwd, archive, tool, raw)
						if err != nil {
							return nil, err
						}
						return json.Marshal(value)
					}})
				}
			}
			for _, query := range queries {
				tools = append(tools, codemode.Tool{Name: query.Name, Description: query.Description,
					Execute: func(signal context.Context, raw json.RawMessage) (json.RawMessage, error) {
						n := count.Add(1)
						if n > 256 {
							return nil, errors.New("最多 256 次查询")
						}
						if err := checkActive(ctx, cwd, query.Name); err != nil {
							return nil, err
						}
						var args map[string]any
						if err := json.Unmarshal(raw, &args); err != nil {
							return nil, err
						}
						status := "error"
						defer func() {
							mu.Lock()
							defer mu.Unlock()
							calls = append(calls, map[string]string{"name": query.Name, "status": status})
						}()
						result, err := query.Execute(fmt.Sprintf("%s-%d", ctx.ToolCallID(), n), args, signal, nil)
						if err != nil {
							return nil, err
						}
						if result.IsError {
							return nil, errors.New("查询失败")
						}
						if err := signal.Err(); err != nil {
							return nil, err
						}
						status = "ok"
						var text strings.Builder
						for _, part := range result.Content {
							if part.Type == "text" {
								text.WriteString(part.Text)
							}
						}
						if archive != nil && signal.Err() == nil && archive.EligibleSize(text.Len()) {
							if _, ok := e.archiveText(query.Name, result, true); ok {
								archive.Capture(&batch, query.Name, text.String())
							}
						}
						return json.Marshal(text.String())
					}})
			}
			vm, err := codemode.NewSandbox(codemode.SandboxOptions{Tools: tools, MemoryLimitBytes: 64 << 20, TimeoutMs: 60000})
			if err != nil {
				return nil, err
			}
			defer vm.Close()
			result, err := vm.Execute(run, code, codemode.ExecuteOptions{})
			if err != nil {
				return nil, err
			}
			if !result.OK {
				if result.Error != nil {
					return nil, errors.New(limitText(result.Error.Message))
				}
				return nil, errors.New("只读脚本执行失败")
			}
			var out []string
			for _, part := range result.Output {
				if part.Type == codemode.OutputItemText {
					out = append(out, part.Text)
				}
			}
			onlyText := len(out) == len(result.Output)
			if len(result.Value) > 0 {
				out = append(out, string(result.Value))
			}
			body := strings.Join(out, "\n")
			if batch.Queried.Load() {
				// Settle nested reads against the exact text the host will receive.
				body = limitText(body)
			}
			if archive != nil && run.Err() == nil && onlyText {
				r := sdk.AgentToolResult{Content: []sdk.ToolResultContent{{Type: "text", Text: body}}}
				body = e.project(ctx, archive, name, r, &batch).Text()
			}
			if err := run.Err(); err != nil {
				return nil, err
			}
			mu.Lock()
			defer mu.Unlock()
			return sdk.AgentToolResult{Content: []sdk.ToolResultContent{{Type: "text", Text: limitText(body)}}, Details: map[string]any{"calls": calls}}, nil
		},
	}, nil
}

func limitText(s string) string {
	const limit = 8 << 10
	const marker = "\n[输出已截断，请缩小查询范围]"
	if len(s) <= limit {
		return s
	}
	i := limit - len(marker)
	for !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + marker
}
