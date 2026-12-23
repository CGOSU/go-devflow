package devflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"devflow/internal/handoff"
	"devflow/internal/policy"
	"devflow/internal/trace"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

func (c *controller) handoffInstruction() string {
	if c.canAutoHandoff {
		return "工作流按上下文用量自动交接，无需用户操作。若需提前切换，可在 complete 后下一项待派发时调用 session_handoff 补充关键决策和试错记录，随后立即结束本轮。其他情况下 session_handoff 仅准备交接包，由用户执行 /devflow fresh。"
	}
	return "session_handoff 准备跨会话交接包后由用户执行 /devflow fresh 切入新会话。"
}

func (c *controller) sessionHandoffTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:          policy.ToolSessionHandoff,
		Label:         "准备跨会话交接",
		ExecutionMode: "sequential",
		Description:   "准备跨会话交接摘要（不超过 32 KiB，工作流快照另计）。" + c.handoffInstruction(),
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
	// Only the controller can supply the snapshot, never arbitrary tool input.
	pkg.Workflow = nil
	sid, _ := ctx.GetSessionID()

	c.mu.Lock()
	role := c.activeRole
	expected := c.wf
	wf := expected.Clone()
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
	if c.prepareAutoHandoff(expected, &pkg) {
		return "已准备工作流交接。请立即结束本轮，DevFlow 将自动切换会话并派发下一项任务，无需用户操作。", nil
	}
	if wf.NextReadyTask() != nil {
		return "已保存交接摘要。请立即结束本轮，DevFlow 将在原会话继续派发。", nil
	}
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

	opts := handoffOptions(ctx, pkg, false, taskCheckpoint{})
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

func handoffOptions(ctx sdk.Context, pkg *handoff.Packet, automatic bool, checkpoint taskCheckpoint) map[string]any {
	var seedText string
	entryType := entryWorkflow
	if automatic {
		seedText = pkg.RenderWorkflowSeed()
		if checkpoint.TaskID != "" {
			seedText += checkpoint.render()
		}
		entryType = entryAutoWorkflow
	} else {
		seedText = pkg.RenderSeedPrompt()
	}
	carriedWF := pkg.Workflow.Clone()
	return seededSession(ctx, seedText, func(sm sdk.SetupSessionManager, _ string) error {
		if carriedWF != nil {
			if checkpoint.TaskID != "" {
				if _, err := sm.AppendCustomEntry(entryCheckpoint, checkpoint); err != nil {
					return err
				}
			}
			carriedWF.SessionID = "" // Will bind to the new session on restore
			if _, err := sm.AppendCustomEntry(entryType, carriedWF); err != nil {
				return err
			}
		}
		return nil
	})
}

func seededSession(ctx sdk.Context, seedText string, setup func(sdk.SetupSessionManager, string) error) map[string]any {
	opts := map[string]any{}
	if file, err := ctx.GetSessionFile(); err == nil && file != nil && *file != "" {
		opts["parentSession"] = *file
	}
	opts["setup"] = sdk.SetupFunc(func(sm sdk.SetupSessionManager) error {
		seedID, err := sm.AppendMessage(map[string]any{
			"role":      "user",
			"content":   seedText,
			"timestamp": time.Now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		return setup(sm, seedID)
	})
	return opts
}
