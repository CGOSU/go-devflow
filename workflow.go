package devflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"devflow/internal/guard"
	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/trace"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const waitForDispatch = "工作流待派发。请立即结束本轮，由 DevFlow 自动切换角色并派发任务。"

// Only dispatchNextTask starts a task. A role change alone never authorizes work.
func workflowBlockReason(wf *workflow.State, role roles.Role, recovery bool, tool string, input map[string]any) string {
	if !wf.Active() || policy.IsWorkflowReadOnlyCall(tool, input) || tool == policy.ToolSessionHandoff {
		return ""
	}
	action, _ := input["action"].(string)
	if tool == policy.ToolTaskWorkflow && action == "request-replan" {
		return ""
	}
	target, _ := input["role"].(string)
	if cur := wf.CurrentTask(); wf.Status == workflow.StatusRunning && cur != nil && cur.Status == workflow.TaskInProgress {
		if tool == policy.ToolSwitchRole {
			role, _ = roles.Parse(target)
		}
		if role != cur.Role {
			return fmt.Sprintf("当前任务 %s 只能由 %s 执行，请确认该角色后继续。", cur.ID, cur.Role)
		}
		return ""
	}
	// A restored session must be able to clear recovery before agent_settled.
	if tool == policy.ToolSwitchRole && recovery {
		if !role.Valid() {
			role = roles.Architect
		}
		if target == string(role) {
			return ""
		}
		return fmt.Sprintf("请先用 switch_role 确认 %s 职责，等待工作流派发。", role)
	}
	switch wf.Status {
	case workflow.StatusPaused:
		if wf.PauseReason == workflow.PauseReview {
			return "工作流待审阅，请等待用户执行 /devflow resume。"
		}
		if tool == policy.ToolTaskWorkflow && (action == "retry" || action == "resume") {
			return ""
		}
		return "工作流已暂停，请先核对阻塞原因和任务状态。"
	case workflow.StatusReplanning:
		if (tool == policy.ToolTaskWorkflow && action == "replan") || (tool == policy.ToolSwitchRole && target == string(roles.Architect)) {
			return ""
		}
		return "正在重规划，请结束本轮，等待架构师提交新计划。"
	default:
		return waitForDispatch
	}
}

func workflowResult(message string, wf *workflow.State) string {
	// Keep the success prefix used by L3. The call already carries the plan
	// or completion evidence, and status still returns the full queue.
	if next := wf.NextReadyTask(); next != nil {
		return fmt.Sprintf("%s%s\n%s · 下一项 %s（%s）", message, waitForDispatch, wf.Headline(), next.ID, next.Role)
	}
	if wf.Status == workflow.StatusCompleted {
		return message + "\n" + wf.Headline()
	}
	return message + "\n" + wf.Display()
}

func (c *controller) taskWorkflowTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:          policy.ToolTaskWorkflow,
		Label:         "任务工作流",
		ExecutionMode: "sequential",
		Description:   "管理单一扁平任务工作流：plan（仅架构师）、replan（仅架构师）、request-replan、complete、block、status、resume、retry。进入待派发状态后立即结束本轮。",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"action": sdk.Schema{
					"type": "string",
					"enum": []string{"plan", "replan", "request-replan", "complete", "block", "status", "resume", "retry"},
				},
				"summary":        sdk.Schema{"type": "string", "description": "工作流目标摘要（plan/replan）或重规划方向（request-replan）"},
				"constraints":    sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}, "description": "工作流全局约束"},
				"orchestration":  sdk.Schema{"type": "string", "enum": []string{"auto", "required"}, "description": "auto 模式下少于 3 项默认跳过编排，传 required 强制创建工作流"},
				"reviewRequired": sdk.Schema{"type": "boolean", "description": "规划后暂停等待用户审阅"},
				"retainTaskIds":  sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}, "description": "replan 时保留的 pending 任务 ID"},
				"tasks": sdk.Schema{
					"type": "array",
					"items": sdk.Schema{
						"type": "object",
						"properties": map[string]any{
							"id":                 sdk.Schema{"type": "string"},
							"role":               sdk.Schema{"type": "string", "enum": []string{string(roles.Developer), string(roles.Docs)}},
							"task":               sdk.Schema{"type": "string"},
							"files":              sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
							"acceptanceCriteria": sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
							"dependsOn":          sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}},
						},
						"required": []string{"role", "task"},
					},
				},
				"taskId":            sdk.Schema{"type": "string", "description": "任务 ID（complete/block/retry）"},
				"completionSummary": sdk.Schema{"type": "string", "description": "完成摘要（complete），写明关键改动、文件、决定和遗留事项，供下一任务跨会话接手"},
				"verification":      sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}, "description": "实际执行的验证命令与结果（complete）"},
				"reason":            sdk.Schema{"type": "string", "description": "阻塞原因（block）或重规划方向"},
				"outcomeUnknown":    sdk.Schema{"type": "boolean", "description": "阻塞时副作用是否未知（block）"},
			},
			"required": []string{"action"},
		},
		Execute: c.executeWorkflowTool,
	}
}

type workflowToolArgs struct {
	Action            string               `json:"action"`
	Summary           string               `json:"summary"`
	Constraints       []string             `json:"constraints"`
	Orchestration     string               `json:"orchestration"`
	ReviewRequired    bool                 `json:"reviewRequired"`
	RetainTaskIDs     []string             `json:"retainTaskIds"`
	Tasks             []workflow.StepInput `json:"tasks"`
	TaskID            string               `json:"taskId"`
	CompletionSummary string               `json:"completionSummary"`
	Verification      []string             `json:"verification"`
	Reason            string               `json:"reason"`
	OutcomeUnknown    bool                 `json:"outcomeUnknown"`
}

func (c *controller) executeWorkflowTool(ctx sdk.Context, raw map[string]any) (any, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var args workflowToolArgs
	if err := json.Unmarshal(b, &args); err != nil {
		return nil, err
	}
	_, hasConstraints := raw["constraints"]

	if args.Action == "cancel" {
		return nil, errors.New("仅用户可通过 /devflow cancel 或面板取消工作流")
	}
	if args.Action != "status" {
		trusted, err := ctx.IsProjectTrusted()
		if err != nil || !trusted {
			return nil, errors.New("task_workflow 修改操作仅允许在受信任项目中执行")
		}
	}

	c.mu.Lock()
	role := c.activeRole
	wf := c.wf.Clone()
	c.mu.Unlock()

	switch args.Action {
	case "status":
		text := c.statusSummary(ctx)
		key := guard.Digest(text)
		if hint, stop := c.loops.ObserveStatusPoll(key); hint != "" {
			text += "\n\n" + hint
			if stop {
				ctx.Abort()
			}
		}
		return text, nil

	case "plan":
		if role != roles.Architect {
			return nil, errors.New("只有 architect 可以创建工作流，请先调用 switch_role(role=\"architect\")")
		}
		if wf != nil && wf.Active() {
			return nil, errors.New("当前已有未结束的工作流，请先完成、重规划或取消")
		}
		cfg, err := c.effectiveConfig(ctx.Cwd())
		if err != nil {
			return nil, err
		}
		orchestrate, err := workflow.ShouldOrchestrate(cfg.Mode(), len(args.Tasks), args.Orchestration)
		if err != nil {
			return nil, err
		}
		if !orchestrate {
			return fmt.Sprintf("当前工作流策略为 auto，仅包含 %d 项任务且未设 orchestration=\"required\"，已跳过队列编排；请直接切换到对应角色顺序完成。", len(args.Tasks)), nil
		}
		sid, _ := ctx.GetSessionID()
		next, err := workflow.NewPlan(sid, args.Summary, args.Constraints, args.Tasks, args.ReviewRequired)
		if err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, next); err != nil {
			return nil, err
		}
		c.recordTrace(trace.Event{Event: "workflow.planned", Role: string(role), Status: next.Status})
		if next.Status == workflow.StatusPaused {
			return "已保存架构规划（等待用户审阅后执行 /devflow resume）。\n" + next.Display(), nil
		}
		return workflowResult("已保存架构规划。", next), nil

	case "request-replan":
		if wf == nil || !wf.Active() {
			return nil, errors.New("当前没有未结束的工作流")
		}
		dir := args.Summary
		if strings.TrimSpace(dir) == "" {
			dir = args.Reason
		}
		if err := wf.RequestReplan(dir); err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return nil, err
		}
		return "已记录重规划请求。\n" + wf.Display(), nil

	case "replan":
		if role != roles.Architect {
			return nil, errors.New("只有 architect 可以应用重规划")
		}
		if wf == nil {
			return nil, errors.New("当前没有活动工作流")
		}
		if err := wf.ApplyReplan(args.Summary, args.Constraints, hasConstraints, args.RetainTaskIDs, args.Tasks, args.ReviewRequired); err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return nil, err
		}
		c.recordTrace(trace.Event{Event: "workflow.replanned", Role: string(role), Status: wf.Status})
		return workflowResult("已应用重规划。", wf), nil

	case "complete":
		if wf == nil {
			return nil, errors.New("当前没有活动工作流")
		}
		cur := wf.CurrentTask()
		if cur == nil {
			return nil, errors.New("当前没有执行中的任务")
		}
		if role != cur.Role {
			return nil, fmt.Errorf("当前任务 %s 属于 %s，而当前角色为 %s；请确认职责后再提交", cur.ID, cur.Role, role)
		}
		allDone, err := wf.CompleteCurrent(args.TaskID, args.CompletionSummary, args.Verification)
		if err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return nil, err
		}
		c.loops.Reset()
		c.recordTrace(trace.Event{Event: "workflow.task_completed", Role: string(role), TaskID: cur.ID, Status: wf.Status})
		if allDone {
			return workflowResult("工作流全部任务已完成！", wf), nil
		}
		if wf.Status == workflow.StatusReplanning {
			return "当前任务已完成，本轮结束后将切换架构师处理待定重规划。\n" + wf.Display(), nil
		}
		c.prepareAutoHandoff(wf, nil)
		return workflowResult(fmt.Sprintf("当前任务已完成（%s）。", cur.ID), wf), nil

	case "block":
		if wf == nil {
			return nil, errors.New("当前没有活动工作流")
		}
		cur := wf.CurrentTask()
		if cur == nil {
			return nil, errors.New("当前没有执行中的任务")
		}
		if role != cur.Role {
			return nil, fmt.Errorf("当前任务 %s 属于 %s，不能以 %s 身份提交 block", cur.ID, cur.Role, role)
		}
		if err := wf.BlockCurrent(args.TaskID, args.Reason, args.OutcomeUnknown); err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return nil, err
		}
		c.recordTrace(trace.Event{Event: "workflow.task_blocked", Role: string(role), TaskID: cur.ID, Status: wf.PauseReason})
		return "任务已暂停阻塞。\n" + wf.Display(), nil

	case "resume":
		if wf == nil {
			return nil, errors.New("当前没有活动工作流")
		}
		if err := wf.Resume(); err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return nil, err
		}
		c.prepareAutoHandoff(wf, nil)
		return workflowResult("工作流已恢复。", wf), nil

	case "retry":
		if wf == nil {
			return nil, errors.New("当前没有活动工作流")
		}
		// Never allow model-only confirmation of unknown outcomes; user must run /devflow retry --confirm-unknown.
		if err := wf.Retry(args.TaskID, false); err != nil {
			return nil, err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return nil, err
		}
		c.prepareAutoHandoff(wf, nil)
		return workflowResult("任务已重新排队。", wf), nil

	default:
		return nil, fmt.Errorf("未知 action %q", args.Action)
	}
}

func (c *controller) onAgentSettled(ctx sdk.Context, ev map[string]any) (any, error) {
	aborted, _ := ev["aborted"].(bool)
	c.mu.Lock()
	c.agentActive = false
	stopped := c.userStopRequested
	lastStop := c.lastAssistantStop
	abnormal := aborted || lastStop == "error" || lastStop == "aborted"
	// Only the dispatcher can acknowledge this recovery, by applying the
	// assigned role. Tool calls remain gated until switchRole succeeds.
	canResume := c.takeCompactDispatchLocked(aborted)
	recovery := c.roleRecoveryPending && !canResume
	expected := c.wf
	yielded := c.autoHandoff != nil && c.autoHandoff.wf == expected && c.autoHandoff.yielded
	wf := c.wf.Clone()
	replanSent := c.replanDispatched
	c.mu.Unlock()

	if !wf.Active() {
		if yielded && !stopped && !abnormal && !recovery {
			c.queueAutoHandoff(ctx, expected, false)
		}
		return nil, nil
	}

	// Safety Gate 3: if the run ended abnormally (error/aborted) while a task was executing,
	// mark it outcomeUnknown instead of silently re-dispatching.
	if wf.CurrentTaskID != "" && abnormal {
		if wf.MarkCurrentUnknown("本轮执行异常中断或失败，请先核对已产生的副作用后再决定重试") {
			if err := c.persistWorkflow(ctx, wf); err != nil {
				ctx.Notify("DevFlow · 任务异常中断，保存结果未知状态失败，请先核对现场："+err.Error(), "error")
				return nil, nil
			}
		}
		c.warnIfIdle(ctx)
		return nil, nil
	}

	if abnormal && !stopped && wf.NextReadyTask() != nil {
		c.enterRoleRecovery(ctx, "interrupted")
		ctx.Notify("DevFlow · 回合异常中断，未派发下一任务。核对后执行 /devflow resume。", "warning")
		return nil, nil
	}
	if stopped || abnormal || recovery || wf.HasUnknownOutcome() {
		c.warnIfIdle(ctx)
		return nil, nil
	}

	// Auto-dispatch pending replan to architect
	if wf.Status == workflow.StatusReplanning && !replanSent {
		c.dispatchReplan(ctx)
		return nil, nil
	}

	if (lastStop == "stop" || yielded) && c.queueAutoHandoff(ctx, expected, canResume) {
		return nil, nil
	}
	// Auto-dispatch next ready task in the flat queue
	if wf.NextReadyTask() != nil {
		c.dispatchNextTask(ctx, expected)
	} else {
		c.warnIfIdle(ctx)
	}
	return nil, nil
}

func (c *controller) dispatchNextTask(ctx sdk.Context, expected *workflow.State) {
	c.dispatchTask(ctx, expected, false)
}

func (c *controller) dispatchTransferred(ctx sdk.Context, expected *workflow.State) {
	c.dispatchTask(ctx, expected, expected.CurrentTaskID != "")
}

func (c *controller) dispatchTask(ctx sdk.Context, expected *workflow.State, continuing bool) {
	c.mu.Lock()
	if c.userStopRequested || c.wf != expected || c.wf.HasUnknownOutcome() ||
		(continuing && !c.checkpoint.matches(expected)) {
		c.mu.Unlock()
		return
	}
	wf := c.wf.Clone()
	checkpoint := c.checkpoint
	c.mu.Unlock()
	if wf == nil || wf.Status != workflow.StatusRunning {
		return
	}
	task := wf.CurrentTask()
	if !continuing {
		var ok bool
		task, ok = wf.StartNext()
		if !ok {
			c.warnIfIdle(ctx)
			return
		}
	}
	if _, err := c.switchRole(ctx, task.Role, task.Task); err != nil {
		_ = wf.BlockCurrent(task.ID, "切换角色失败："+err.Error(), false)
		_ = c.persistWorkflow(ctx, wf)
		ctx.Notify("DevFlow · 无法切换到角色 "+string(task.Role)+"，修复配置后执行 /devflow resume。"+err.Error(), "error")
		return
	}
	if err := c.persistWorkflow(ctx, wf); err != nil {
		ctx.Notify("DevFlow · 保存任务启动状态失败，修复后执行 /devflow resume。"+err.Error(), "error")
		return
	}
	prompt := formatTaskDispatchPrompt(wf, task)
	if continuing {
		prompt = fmt.Sprintf("【继续执行 %s】沿用第 %d 次尝试。先根据执行中检查点核对已有文件、工作区差异和操作结果，从未完成的步骤继续。不要重复执行已产生副作用的操作，无法确认时应如实报告阻塞和结果未知。\n", task.ID, task.Attempt) + prompt
		if wf.PendingRevision != "" {
			prompt += "\n完成此任务后还有待处理的重规划方向：" + wf.PendingRevision
		}
		if checkpoint.Recent == "" {
			prompt += "\n没有近期操作记录，请先核实工作目录中的现状。"
		}
	}
	trigger := true
	if err := ctx.SendMessage("devflow.task", prompt, false, sdk.SendMessageOptions{TriggerTurn: &trigger}); err != nil {
		wf = wf.Clone()
		wf.MarkCurrentUnknown("派发任务消息失败：" + err.Error())
		if saveErr := c.persistWorkflow(ctx, wf); saveErr != nil {
			ctx.Notify("DevFlow · 派发失败，无法保存结果未知状态。请先核对任务现场。"+saveErr.Error(), "error")
			return
		}
		ctx.Notify("DevFlow · 派发任务失败，核对后执行 /devflow retry --confirm-unknown。"+err.Error(), "error")
	}
}

func (c *controller) dispatchReplan(ctx sdk.Context) {
	c.mu.Lock()
	wf := c.wf.Clone()
	stopped := c.userStopRequested
	c.mu.Unlock()
	if stopped || wf.HasUnknownOutcome() {
		c.warnIfIdle(ctx)
		return
	}
	if wf == nil || wf.Status != workflow.StatusReplanning {
		return
	}
	if _, err := c.switchRole(ctx, roles.Architect, wf.PendingRevision); err != nil {
		ctx.Notify("DevFlow · 切换架构师失败，修复后执行 /devflow resume。"+err.Error(), "error")
		return
	}
	c.mu.Lock()
	c.replanDispatched = true
	c.mu.Unlock()
	prompt := fmt.Sprintf("[DevFlow 工作流重规划]\n请根据以下新方向修订未完成任务，完成后调用 task_workflow(action=\"replan\", ...) 提交。\n\n待处理方向：%s\n\n当前工作流：\n%s", wf.PendingRevision, wf.Display())
	trigger := true
	if err := ctx.SendMessage("devflow.replan", prompt, false, sdk.SendMessageOptions{TriggerTurn: &trigger}); err != nil {
		c.mu.Lock()
		c.replanDispatched = false
		c.mu.Unlock()
		ctx.Notify("DevFlow · 派发重规划失败，核对后执行 /devflow resume。"+err.Error(), "error")
	}
}

func formatTaskDispatchPrompt(wf *workflow.State, task *workflow.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[DevFlow 任务派发 · %s · 角色 %s]\n", task.ID, task.Role.Label())
	fmt.Fprintf(&b, "工作流目标：%s\n", wf.Summary)
	if len(wf.Constraints) > 0 {
		b.WriteString("全局约束：\n")
		for _, c := range wf.Constraints {
			b.WriteString("- " + c + "\n")
		}
	}
	fmt.Fprintf(&b, "\n当前任务：%s\n", task.Task)
	if len(task.Files) > 0 {
		fmt.Fprintf(&b, "参考文件：%s\n", strings.Join(task.Files, ", "))
	}
	if len(task.Acceptance) > 0 {
		b.WriteString("验收标准：\n")
		for _, a := range task.Acceptance {
			b.WriteString("- " + a + "\n")
		}
	}
	b.WriteString("\n完成后请调用 task_workflow(action=\"complete\", taskId=\"" + task.ID + "\", completionSummary=..., verification=[...])；若遇阻塞请调用 task_workflow(action=\"block\", taskId=\"" + task.ID + "\", reason=...)。")
	return b.String()
}

func (c *controller) resumeCommand(ctx sdk.Context) error {
	c.mu.Lock()
	stopped := c.userStopRequested
	wf := c.wf
	active := c.agentActive
	c.mu.Unlock()
	if wf != nil && wf.HasUnknownOutcome() {
		return errors.New("存在结果未知的任务，请先核对副作用再执行 /devflow retry --confirm-unknown")
	}
	if active && wf.Active() {
		return errors.New("当前回合尚未结束，请等待本轮结束后再恢复工作流")
	}
	if stopped {
		c.setUserStop(ctx, false, "command-resume")
	}
	if wf == nil {
		ctx.Notify("DevFlow · 已解除停止保护。", "info")
		return nil
	}
	if wf.Status == workflow.StatusPaused {
		wf = wf.Clone()
		if err := wf.Resume(); err != nil {
			return err
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			return err
		}
	}
	if wf.Status == workflow.StatusReplanning {
		c.dispatchReplan(ctx)
	} else if wf.CurrentTaskID != "" {
		c.mu.Lock()
		hint := c.idleHintLocked()
		c.mu.Unlock()
		if hint != "" {
			ctx.Notify("DevFlow · "+hint, "info")
		}
	} else {
		c.dispatchFromCommand(ctx, wf)
	}
	return nil
}

func (c *controller) retryCommand(ctx sdk.Context, taskID string, confirmUnknown bool) error {
	c.mu.Lock()
	wf := c.wf.Clone()
	c.mu.Unlock()
	if wf == nil {
		return errors.New("当前没有活动工作流")
	}
	if err := wf.Retry(taskID, confirmUnknown); err != nil {
		return err
	}
	c.setUserStop(ctx, false, "command-retry")
	if err := c.persistWorkflow(ctx, wf); err != nil {
		return err
	}
	c.dispatchFromCommand(ctx, wf)
	return nil
}

func (c *controller) cancelCommand(ctx sdk.Context) error {
	c.mu.Lock()
	wf := c.wf.Clone()
	c.mu.Unlock()
	if wf == nil {
		return errors.New("当前没有活动工作流")
	}
	if err := wf.Cancel(); err != nil {
		return err
	}
	if err := c.persistWorkflow(ctx, wf); err != nil {
		return err
	}
	ctx.Notify("DevFlow · 工作流已取消。", "info")
	return nil
}
