package devflow

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"devflow/internal/queue"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const dispatchTool = "devflow_dispatch"

func parentAllowed(name string) bool {
	switch name {
	case "read", "grep", "find", "ls", dispatchTool:
		return true
	}
	return false
}

// Project read-only declarations onto the parent's model requests. Keep
// GetActiveTools intact: it is also the capability ceiling for child sessions.
func projectParent(_ sdk.Context, event map[string]any) (any, error) {
	payload, _ := event["payload"].(map[string]any)
	if entries, ok := payload["tools"].([]any); ok {
		payload["tools"] = slices.DeleteFunc(entries, func(v any) bool {
			t, _ := v.(map[string]any)
			if declarations, ok := t["functionDeclarations"].([]any); ok {
				allowed := slices.DeleteFunc(declarations, blockedDeclaration)
				t["functionDeclarations"] = allowed
				return len(allowed) == 0
			}
			if f, ok := t["function"]; ok {
				return blockedDeclaration(f)
			}
			return blockedDeclaration(t)
		})
	}
	return nil, nil
}

func blockedDeclaration(v any) bool {
	t, _ := v.(map[string]any)
	name, _ := t["name"].(string)
	return !parentAllowed(name)
}

func (c *controller) registerCoordinator(ext *sdk.Extension) {
	ext.RegisterTool(sdk.ToolDefinition{
		Name: dispatchTool, Label: "DevFlow 角色派发", ExecutionMode: "sequential",
		Description: "在当前工作流调用角色。architect 调查，plan 根据上次结论生成待审计划，developer-test 实现验证，docs-commit 文档收尾，status 查询进度。每轮最多一次派发。",
		Parameters: sdk.Schema{"type": "object", "properties": map[string]any{
			"action": sdk.Schema{"type": "string", "enum": []string{"status", "architect", "plan", "developer-test", "docs-commit"}},
			"task":   sdk.Schema{"type": "string", "maxLength": 8192},
		}, "required": []string{"action"}, "additionalProperties": false},
		Execute: c.delegate,
	})
	ext.OnEvent("before_agent_start", func(_ sdk.Context, ev map[string]any) (any, error) {
		c.mu.Lock()
		c.delegated = false
		c.mu.Unlock()
		opts, _ := ev["systemPromptOptions"].(map[string]any)
		if sections, ok := opts["sections"].(*sdk.SystemPromptSections); ok {
			sections.Set("devflow", "你是只读协调者。工程任务通过 devflow_dispatch 在当前工作流派发。先前角色的报告仅在对应角色历史中，用 status 查交接摘要，复杂任务或按建议实施用 plan 复用架构师并等待用户审阅。不可自行改动、执行命令、读取会话文件或另启代理。工具不可用时提示 /devflow，不要模拟执行或重复派发。")
		}
		return nil, nil
	})
	ext.OnEvent("before_provider_request", projectParent)
	// Tool hooks guard execution independently of provider-side projection,
	// including undeclared calls and attempts through nested tools.
	ext.OnEvent("tool_call", func(_ sdk.Context, ev map[string]any) (any, error) {
		name, _ := ev["toolName"].(string)
		if !parentAllowed(name) || name == dispatchTool && ev["parentToolCallId"] != nil {
			return map[string]any{"block": true, "reason": "主会话只读，请用 devflow_dispatch 或让用户执行 /devflow。禁止另启进程派发。"}, nil
		}
		return nil, nil
	})
}

func (c *controller) delegate(ctx sdk.Context, args map[string]any) (any, error) {
	if strings.Contains(ctx.ToolCallID(), "/") {
		return nil, errors.New("禁止嵌套派发")
	}
	if !c.gate.TryLock() {
		return nil, errors.New("DevFlow 正忙")
	}
	defer c.gate.Unlock()
	action, _ := args["action"].(string)
	text, _ := args["task"].(string)
	if action == "status" {
		if c.work == nil {
			return "暂无活动工作流", nil
		}
		return c.work.coordinatorStatus(), nil
	}
	if !slices.Contains([]string{"architect", "plan", "developer-test", "docs-commit"}, action) || strings.TrimSpace(text) == "" || len(text) > 8192 {
		return nil, errors.New("需要有效角色或 plan 以及任务描述")
	}
	if c.work != nil && c.work.record.Plan.Current() != nil {
		return c.work.coordinatorStatus() + "\n请用户在当前终端检查 /devflow，不能自动执行、重排或重试。", nil
	}
	c.mu.Lock()
	used := c.delegated
	c.delegated = true
	c.mu.Unlock()
	if used {
		return nil, errors.New("本轮已派发，请向用户汇报结果")
	}
	if trusted, err := ctx.IsProjectTrusted(); err != nil || !trusted {
		return nil, errors.New("请先信任当前项目")
	}
	if action == "developer-test" || action == "docs-commit" {
		if err := authorize(ctx, &c.bar, false, c.recordRoute, "dispatch", "允许派发到可写角色？", fmt.Sprintf("%s\n%s\n%s", ctx.Cwd(), action, cleanLine(text))); err != nil {
			return nil, err
		}
	}
	var answer string
	err := c.dispatch(ctx, action, text, trace.Event{Status: "dispatch"}, func(out string) { answer = out })
	if err != nil {
		return nil, err
	}
	// An explicit role answer is displayed to the user; the parent receives
	// the bounded public handoff, never the private transcript.
	if ctx.Mode() == "tui" && answer != "" {
		// PiG also renders the tool result. Only add a plan entry when the
		// bounded public result would omit part of the plan.
		if action != "plan" || queue.Bound(answer) != answer {
			showRouteEntry(ctx, answer)
		}
		c.bar.begin(ctx, "", "", "")
	}
	if action == "plan" {
		return "已生成待审计划，请用户核对后执行 /devflow next 或 /devflow run。\n" + queue.Bound(c.work.record.Plan.Display()), nil
	}
	return c.work.coordinatorStatus() + "\n已派发，请勿重复调用。", nil
}

func (w *work) coordinatorStatus() string {
	return statusLine(0, w.phaseLabel(), w.roleSummary(), w.record.Brief)
}

func (c *controller) recordRoute(event trace.Event) {
	if c.work != nil {
		c.work.log.Write(event)
		return
	}
	if c.routeLog == nil {
		c.routeLog = trace.New(traceDir(), c.runtime)
	}
	c.routeLog.Write(event)
}
