package devflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"devflow/internal/handoff"
	"devflow/internal/policy"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func (c *controller) sessionHandoffTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:          policy.ToolSessionHandoff,
		Label:         "准备跨会话交接",
		ExecutionMode: "sequential",
		Description:   "准备结构化跨会话交接包（不超过 32 KiB），记录目标、约束、已完成/待办、关键决策与已排除试错路径。调用完成后请提示用户在空闲时执行 /devflow fresh 预览并切换新会话。",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"goal":          sdk.Schema{"type": "string", "description": "当前总目标"},
				"constraints":   sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
				"completed":     sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
				"remaining":     sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
				"verification":  sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
				"openQuestions": sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
				"nextStep":      sdk.Schema{"type": "string", "description": "建议新会话优先执行的下一步"},
				"decisions": sdk.Schema{
					"type": "array",
					"items": sdk.Schema{
						"type": "object",
						"properties": map[string]any{
							"statement": sdk.Schema{"type": "string"},
							"status":    sdk.Schema{"type": "string", "enum": []string{"confirmed", "proposed", "unverified"}},
							"rationale": sdk.Schema{"type": "string"},
						},
						"required": []string{"statement"},
					},
				},
				"approachesTried": sdk.Schema{
					"type": "array",
					"items": sdk.Schema{
						"type": "object",
						"properties": map[string]any{
							"approach": sdk.Schema{"type": "string"},
							"outcome":  sdk.Schema{"type": "string"},
						},
						"required": []string{"approach", "outcome"},
					},
				},
			},
			"required": []string{"goal"},
		},
		Execute: c.executeSessionHandoff,
	}
}

func (c *controller) executeSessionHandoff(ctx sdk.Context, raw map[string]any) (any, error) {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return nil, errors.New("仅在受信任项目中可准备跨会话交接")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var pkg handoff.Packet
	if err := json.Unmarshal(b, &pkg); err != nil {
		return nil, err
	}
	sid, _ := ctx.GetSessionID()

	c.mu.Lock()
	role := c.activeRole
	wf := c.wf.Clone()
	otherActive := 0
	for id := range c.activeTools {
		if id != ctx.ToolCallID() {
			otherActive++
		}
	}
	c.mu.Unlock()

	if otherActive > 0 {
		return nil, errors.New("仍有其他活动工具正在执行，请等待现场稳定后再准备交接")
	}
	if wf != nil && wf.Active() {
		if wf.CurrentTaskID != "" {
			return nil, errors.New("当前仍有执行中的工作流任务，请先完成或如实 block 后再准备交接")
		}
		if wf.HasUnknownOutcome() {
			return nil, errors.New("当前工作流存在结果未知的任务，请先核对副作用后再交接")
		}
		pkg.Workflow = wf
	}

	pkg.Version = 2
	pkg.SourceSessionID = sid
	pkg.Role = role
	pkg.CreatedAt = time.Now().UnixMilli()
	if err := pkg.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.AppendEntry(handoff.EntryType, &pkg); err != nil {
		return nil, fmt.Errorf("保存交接包失败：%w", err)
	}
	c.mu.Lock()
	c.handoffPkg = &pkg
	c.mu.Unlock()
	c.recordTrace(trace.Event{Event: "handoff.prepared", Role: string(role)})
	return "已保存跨会话交接包。\n" + pkg.Preview() + "\n\n请提示用户在当前回合结束后执行 `/devflow fresh` 核对预览并切换新会话。", nil
}

func (c *controller) runFreshHandoff(ctx sdk.Context) error {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return errors.New("请先在 PiG 信任当前项目")
	}
	idle, err := ctx.IsIdle()
	if err != nil || !idle {
		return errors.New("当前会话仍在运行中，请等待本轮结束后再执行 /devflow fresh")
	}
	if pending, err := ctx.HasPendingMessages(); err == nil && pending {
		return errors.New("仍有排队消息未处理，请等待完成后再执行 /devflow fresh")
	}

	c.mu.Lock()
	pkg := c.handoffPkg
	stopped := c.userStopRequested
	recovery := c.roleRecoveryPending
	wf := c.wf.Clone()
	c.mu.Unlock()

	if stopped {
		return errors.New("当前处于停止保护中，交接不会自动解除停止，请先核对状态")
	}
	if recovery {
		return errors.New("职责恢复门尚未确认，请先用 /devflow role 或 switch_role 确认后再交接")
	}
	if pkg == nil {
		return errors.New("尚未准备交接包；请先让 AI 调用 session_handoff 整理交接摘要，再执行 /devflow fresh")
	}
	if wf != nil && wf.Active() && (wf.CurrentTaskID != "" || wf.HasUnknownOutcome()) {
		return errors.New("当前工作流仍有进行中或结果未知的任务，无法安全切换会话")
	}
	if ctx.HasUI() {
		ok, err := ctx.Confirm("确认切换新会话并载入交接背景？", pkg.Preview())
		if err != nil {
			return err
		}
		if ok != true {
			return nil
		}
	}

	opts := map[string]any{}
	if file, err := ctx.GetSessionFile(); err == nil && file != nil && *file != "" {
		opts["parentSession"] = *file
	}
	seedText := pkg.RenderSeedPrompt()
	carriedWF := pkg.Workflow.Clone()
	opts["setup"] = sdk.SetupFunc(func(sm sdk.SetupSessionManager) error {
		if _, err := sm.AppendMessage(map[string]any{
			"role":      "user",
			"content":   seedText,
			"timestamp": time.Now().UnixMilli(),
		}); err != nil {
			return err
		}
		if carriedWF != nil {
			carriedWF.SessionID = "" // Will bind to the new session on restore
			if _, err := sm.AppendCustomEntry(entryWorkflow, carriedWF); err != nil {
				return err
			}
		}
		return nil
	})

	opts["withSession"] = sdk.WithSessionFunc(func(next sdk.ReplacedSessionContext) error {
		next.Notify("DevFlow · 已切换到新会话并载入交接背景。", "info")
		return nil
	})

	res, err := ctx.NewSession(opts)
	if err != nil {
		return fmt.Errorf("创建新会话失败：%w", err)
	}
	if res.Cancelled {
		ctx.Notify("DevFlow · 已取消切换新会话。", "info")
		return nil
	}
	c.recordTrace(trace.Event{Event: "handoff.completed"})
	return nil
}
