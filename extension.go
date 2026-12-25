// Package devflow is a streamlined PiG 0.9.5 Go extension providing single-session
// role switching, a flat task workflow, first-pass observation previews, deterministic
// guardrails, cross-session handoff (/devflow fresh), and an optional read-only research subagent.
package devflow

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"devflow/internal/guard"
	"devflow/internal/handoff"
	"devflow/internal/policy"
	"devflow/internal/project"
	"devflow/internal/roles"
	"devflow/internal/sol"
	"devflow/internal/trace"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const help = `DevFlow · /devflow [panel|status|init|fresh|stop|resume|retry|cancel]
/devflow role <architect|developer-test|docs-commit>
/devflow project [configure] | skills [sync|ack] | memory <关键词> | knowledge [关键词]`

const (
	entryWorkflow = "devflow.workflow.v2"
	entryRole     = "devflow.role.v2"
	entryStop     = "devflow.stop.v2"
	entryRecovery = "devflow.recovery.v2"
)

type controller struct {
	mu                  sync.Mutex
	runtime             string
	activeRole          roles.Role
	roleRecoveryPending bool
	compactDispatch     *workflow.State // one settlement only, never restored from history
	userStopRequested   bool
	wf                  *workflow.State
	handoffPkg          *handoff.Packet
	canAutoHandoff      bool
	canCheckpoint       bool
	checkpoint          taskCheckpoint
	ordinary            ordinarySession
	autoHandoff         *workflowHandoff
	transferred         *workflow.State // inactive snapshot from an outgoing branch
	obs                 *sol.Archive
	loops               *guard.LoopTracker
	bar                 statusBar
	savings             *savingsMeter
	extra               supplementalRuntime
	draft               *roleDraft
	log                 *trace.Log
	skillPreview        string
	skillCatalog        project.Catalog
	knowledge           knowledgeCache
	projectHash         string
	lastAssistantStop   string
	replanDispatched    bool
	activeTools         map[string]bool
	agentActive         bool
	lastIdleHint        string
}

func Extension() *sdk.Extension {
	e := sdk.New("devflow")
	host := handoffCapabilities()
	c := &controller{
		canAutoHandoff: host.SettledSessionSwitch,
		canCheckpoint:  host.SettledSessionSwitch && host.WorkflowCheckpoint,
		runtime:        rand.Text(),
		obs:            &sol.Archive{},
		loops:          &guard.LoopTracker{},
		savings:        newSavingsMeter(),
		activeTools:    map[string]bool{},
	}
	c.bar.attachSavings(c.savings)
	c.registerTools(e)
	c.registerEvents(e)
	e.Command("devflow", "角色管理、扁平工作流、跨会话交接与工程助手", func(ctx sdk.Context, args string) error {
		if err := c.command(ctx, args); err != nil {
			ctx.Notify("DevFlow · "+err.Error(), "error")
		}
		return nil
	})
	return e
}

func (c *controller) registerTools(e *sdk.Extension) {
	e.RegisterTool(c.switchRoleTool())
	e.RegisterTool(c.taskWorkflowTool())
	e.RegisterTool(c.obsTool())
	e.RegisterTool(c.sessionHandoffTool())
	e.RegisterTool(c.researchTool())
}

func (c *controller) registerEvents(e *sdk.Extension) {
	// 1) Unified lifecycle & session restoration
	e.OnEvent("session_start", func(ctx sdk.Context, ev map[string]any) (any, error) {
		c.resetKnowledge()
		reason, _ := ev["reason"].(string)
		if next := c.restoreSession(ctx, reason); next != nil && canSwitchSession(ctx) {
			ctx.Notify("DevFlow · 已自动切换新会话，继续工作流。", "info")
			c.dispatchTransferred(ctx, next)
		} else {
			c.warnIfIdle(ctx)
		}
		return nil, nil
	})
	e.OnEvent("session_tree", func(ctx sdk.Context, ev map[string]any) (any, error) {
		oldLeaf, _ := ev["oldLeafId"].(string)
		newLeaf, _ := ev["newLeafId"].(string)
		c.restoreSession(ctx, "")
		if oldLeaf != newLeaf {
			c.enterRoleRecovery(ctx, "branch")
			c.warnIfIdle(ctx)
		}
		return nil, nil
	})
	e.OnEvent("session_compact", func(ctx sdk.Context, ev map[string]any) (any, error) {
		reason, _ := ev["reason"].(string)
		if reason == "" {
			reason = "compact"
		}
		c.loops.Reset()
		c.enterRoleRecovery(ctx, reason)
		if reason == "manual" {
			c.warnIfIdle(ctx)
		}
		return nil, nil
	})
	e.OnEvent("session_shutdown", func(ctx sdk.Context, _ map[string]any) (any, error) {
		c.mu.Lock()
		c.activeRole = ""
		c.wf = nil
		c.handoffPkg = nil
		c.autoHandoff = nil
		c.checkpoint = taskCheckpoint{}
		c.ordinary = ordinarySession{}
		c.transferred = nil
		c.draft = nil
		c.roleRecoveryPending = false
		c.compactDispatch = nil
		c.userStopRequested = false
		c.agentActive = false
		c.activeTools = map[string]bool{}
		c.obs.Reset()
		c.loops.Reset()
		c.mu.Unlock()
		c.bar.reset(ctx)
		return nil, nil
	})
	e.OnEvent("model_select", func(ctx sdk.Context, _ map[string]any) (any, error) {
		c.refreshStatus(ctx)
		return nil, nil
	})
	e.OnEvent("thinking_level_select", func(ctx sdk.Context, _ map[string]any) (any, error) {
		c.refreshStatus(ctx)
		return nil, nil
	})

	e.OnEvent(sdk.EventResourcesDiscover, c.discoverSkills)

	// 2) Single unified input router
	e.OnEvent("input", c.onInput)

	// 3) Single unified before_agent_start system prompt section injector
	e.OnEvent("before_agent_start", c.onBeforeAgentStart)

	// 4) Single unified tool_call security & role boundary guard
	e.OnEvent("tool_call", c.onToolCall)

	// 5) Single unified tool_result pipeline (edit-guard + loop guard + first-pass preview)
	e.OnEvent("tool_result", c.onToolResult)
	e.OnEvent("context", func(ctx sdk.Context, ev map[string]any) (any, error) {
		var stats sol.Projection
		if messages, ok := ev["messages"].([]any); ok && c.observationEnabled(ctx) {
			var provider string
			if model, err := ctx.GetModelInfo(); err == nil && model != nil {
				provider = model.Provider
				c.obs.RememberModel(model.Provider, model.ID, model.ContextWindow, model.InputCostPer1M, model.CacheReadCostPer1M, model.CacheWriteCostPer1M)
			}
			stats = c.obs.ProjectForProvider(messages, provider)
		}
		c.savings.setProjection(stats)
		// PiG's SDK sends in-place edits back without merging system messages.
		return nil, nil
	})

	// 6) Agent activity, footer metrics & automatic workflow scheduling
	e.OnEvent("agent_start", func(ctx sdk.Context, _ map[string]any) (any, error) {
		c.mu.Lock()
		c.agentActive = true
		c.autoHandoff = nil
		c.compactDispatch = nil
		c.lastAssistantStop = ""
		c.activeTools = map[string]bool{}
		prior := c.checkpoint.elapsed(c.wf)
		if !c.wf.Active() {
			prior = c.ordinary.begin()
		}
		c.mu.Unlock()
		c.savings.beginTurn()
		c.bar.begin(ctx, c.statusRoleLabel(), c.statusModelLabel(ctx), c.statusProgressLabel(), prior)
		return nil, nil
	})
	e.OnEvent("agent_end", func(ctx sdk.Context, _ map[string]any) (any, error) {
		// PiG can still compact or retry before agent_settled.
		c.saveTaskTime(c.bar.finish(ctx, nil))
		if run, ok := c.savings.takeRun(); ok {
			appendUsage(ctx, "devflow.usage.v1", run)
		}
		c.refreshStatus(ctx)
		if notice := c.savings.finishTurnNotice(); notice != "" {
			ctx.Notify(notice, "info")
		}
		return nil, nil
	})
	e.OnEvent("agent_settled", c.onAgentSettled)
	if c.canCheckpoint {
		e.OnEvent("devflow_before_continue", c.beforeContinue)
	}

	for _, kind := range []string{
		"turn_start", "message_update", "message_end",
		"tool_execution_start", "tool_execution_end",
		"session_before_compact", "session_compact_failed",
		"auto_compaction_start", "auto_compaction_end",
		"auto_retry_start", "auto_retry_end",
	} {
		eventKind := kind
		e.OnEvent(eventKind, func(ctx sdk.Context, ev map[string]any) (any, error) {
			c.observeActivity(ctx, eventKind, ev)
			return nil, nil
		})
	}
}

// Private session metadata only. Keep SDK calls outside the controller lock
// and never put accounting data in the messages sent to the model.
func appendUsage(ctx sdk.Context, kind string, data any) {
	if file, err := ctx.GetSessionFile(); err == nil && file != nil && *file != "" {
		_ = ctx.AppendEntry(kind, data)
	}
}

func (c *controller) observeActivity(ctx sdk.Context, kind string, ev map[string]any) {
	switch kind {
	case "turn_start":
		// Steering may have arrived after the host offered a checkpoint.
		// A new model turn invalidates the previous offer and its receipts.
		c.mu.Lock()
		if c.autoHandoff != nil && c.autoHandoff.yielded {
			c.autoHandoff = nil
		}
		c.mu.Unlock()
	case "tool_execution_start":
		if id, _ := ev["toolCallId"].(string); id != "" {
			c.mu.Lock()
			c.activeTools[id] = true
			c.mu.Unlock()
		}
	case "tool_execution_end":
		if id, _ := ev["toolCallId"].(string); id != "" {
			c.mu.Lock()
			delete(c.activeTools, id)
			c.mu.Unlock()
		}
	case "message_end":
		if m, ok := ev["message"].(map[string]any); ok {
			var progress runProgress
			var changed bool
			c.mu.Lock()
			if m["role"] == "assistant" {
				c.lastAssistantStop, _ = m["stopReason"].(string)
				usage, _ := m["usage"].(map[string]any)
				progress, changed = c.savings.finishRequest(c.lastAssistantStop, usage)
			}
			c.observeProgressLocked(m)
			c.mu.Unlock()
			if changed {
				appendUsage(ctx, "devflow.usage.progress.v1", progress)
			}
		}
	}
	if ctx.Mode() == "tui" {
		c.bar.observe(kind, ev)
	}
}

func (c *controller) onInput(ctx sdk.Context, ev map[string]any) (any, error) {
	source, _ := ev["source"].(string)
	text, _ := ev["text"].(string)
	// Stock PiG 0.9.5's TUI can route a command through input instead
	// of executing it. Never pass an internal dispatch to the model.
	if token, ok := strings.CutPrefix(text, autoCommand); source == "extension" && ok {
		c.runAutoHandoff(ctx, token, false)
		return map[string]any{"action": "handled"}, nil
	}
	if source != "interactive" && source != "rpc" {
		return nil, nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "!") {
		return nil, nil
	}
	// Any new user message invalidates a previously prepared session handoff packet and resets loop counters.
	c.mu.Lock()
	c.handoffPkg = nil
	c.autoHandoff = nil
	c.mu.Unlock()
	c.loops.Reset()

	// 1) Explicit stop command in natural language
	lower := strings.ToLower(trimmed)
	if lower == "停止工作" || lower == "停止执行" || lower == "stop work" {
		c.setUserStop(ctx, true, "user-input")
		ctx.Abort()
		ctx.Notify("DevFlow · 自动执行已停止（当前仅允许只读观察）。发送“继续”或 /devflow resume 恢复。", "info")
		return map[string]any{"action": "handled"}, nil
	}

	// 2) Explicit continuation when stopped
	if lower == "继续" || lower == "继续工作" || lower == "continue" {
		c.mu.Lock()
		stopped := c.userStopRequested
		wf := c.wf
		c.mu.Unlock()
		if stopped {
			if wf != nil && wf.HasUnknownOutcome() {
				ctx.Notify("DevFlow · 存在结果未知的任务，请核对副作用后执行 /devflow retry --confirm-unknown。", "warning")
				return map[string]any{"action": "handled"}, nil
			}
			c.setUserStop(ctx, false, "user-continue")
			ctx.Notify("DevFlow · 已解除停止保护。", "info")
		}
		return nil, nil
	}

	// 3) Explicit replan prefix: 重规划：<方向>
	if dir, ok := cutPrefixColon(trimmed, "重规划"); ok {
		trusted, err := ctx.IsProjectTrusted()
		if err != nil || !trusted {
			ctx.Notify("DevFlow · 项目尚未受信任，无法记录重规划。", "warning")
			return map[string]any{"action": "handled"}, nil
		}
		c.mu.Lock()
		wf := c.wf.Clone()
		sid, _ := ctx.GetSessionID()
		c.mu.Unlock()
		if wf == nil || !wf.Active() || (wf.SessionID != "" && sid != "" && wf.SessionID != sid) {
			ctx.Notify("DevFlow · 当前会话没有可重规划的活动工作流。", "warning")
			return map[string]any{"action": "handled"}, nil
		}
		if err := wf.RequestReplan(dir); err != nil {
			ctx.Notify("DevFlow · "+err.Error(), "warning")
			return map[string]any{"action": "handled"}, nil
		}
		if err := c.persistWorkflow(ctx, wf); err != nil {
			ctx.Notify("DevFlow · 保存重规划失败："+err.Error(), "error")
			return map[string]any{"action": "handled"}, nil
		}
		if wf.CurrentTaskID != "" {
			ctx.Notify(fmt.Sprintf("DevFlow · 已记录重规划方向，将在当前任务 %s 完成后交由架构师重排。", wf.CurrentTaskID), "info")
		} else {
			ctx.Notify("DevFlow · 已进入重规划状态，正在切换架构师重新规划。", "info")
			c.dispatchReplan(ctx)
		}
		return map[string]any{"action": "handled"}, nil
	}

	// 4) Explicit task correction prefix: 任务纠偏：<指令>
	if dir, ok := cutPrefixColon(trimmed, "任务纠偏"); ok {
		c.mu.Lock()
		wf := c.wf
		stopped := c.userStopRequested
		recovery := c.roleRecoveryPending
		c.mu.Unlock()
		if stopped || recovery || wf == nil || wf.Status != workflow.StatusRunning || wf.CurrentTask() == nil {
			ctx.Notify("DevFlow · 当前没有可接收纠偏的执行中任务；如需修改计划请发送「重规划：<新方向>」。", "warning")
			return map[string]any{"action": "handled"}, nil
		}
		transformed := fmt.Sprintf("【任务纠偏 · 当前任务 %s】%s\n请沿用已有核实成果，按此纠偏调整做法，不改变既定目标与验收标准；如有冲突请直接说明或 block。", wf.CurrentTaskID, dir)
		return map[string]any{"action": "transform", "text": transformed}, nil
	}

	// Everything else flows directly to the PiG main session — no regex guessing!
	return nil, nil
}

func cutPrefixColon(text, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(text, prefix)
	if !ok {
		return "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	if strings.HasPrefix(rest, "：") {
		rest = strings.TrimPrefix(rest, "：")
	} else if strings.HasPrefix(rest, ":") {
		rest = strings.TrimPrefix(rest, ":")
	} else {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	return rest, rest != ""
}

func (c *controller) onBeforeAgentStart(ctx sdk.Context, ev map[string]any) (any, error) {
	opts, _ := ev["systemPromptOptions"].(map[string]any)
	sections, ok := opts["sections"].(*sdk.SystemPromptSections)
	if !ok || sections == nil {
		return nil, nil
	}
	c.mu.Lock()
	role := c.activeRole
	catalog := c.skillCatalog
	recovery := c.roleRecoveryPending
	stopped := c.userStopRequested
	wf := c.wf.Clone()
	c.mu.Unlock()

	var parts []string
	parts = append(parts, "【DevFlow 单会话职责协作】")
	if role.Valid() {
		parts = append(parts, fmt.Sprintf("当前角色：%s（%s）。%s", role.Label(), role, role.Instruction()))
	} else {
		parts = append(parts, "当前尚未指定角色。开始工程任务前请调用 switch_role 选择 architect（调研/规划）、developer-test（开发/测试）或 docs-commit（文档/提交）；简单问答可直接回答。")
	}
	if recovery {
		parts = append(parts, "【职责恢复门已激活】会话刚恢复或完成压缩。执行写入/命令/工作流变更前必须先调用 switch_role(role=...) 重新确认职责。")
	}
	if stopped {
		parts = append(parts, "【自动执行已停止】当前仅允许只读观察与 status 查询，直到用户明确说“继续”或执行 /devflow resume。")
	}
	if wf != nil && wf.Active() {
		parts = append(parts, "当前活动工作流：\n"+wf.Display())
		if wf.NextReadyTask() != nil && (recovery || stopped) {
			parts = append(parts, idleWorkflowHint(wf, stopped, recovery)+" 不要声称正在自动派发。")
		} else {
			parts = append(parts, "只执行已派发给当前角色的任务。工作流待派发时立即结束本轮，由 DevFlow 自动切换角色并派发。取消队列仅限用户操作。")
		}
	}
	if trusted, err := ctx.IsProjectTrusted(); err == nil && trusted {
		task, _ := ev["prompt"].(string)
		if current := wf.CurrentTask(); current != nil {
			task += "\n" + current.Task
		}
		inv := project.Inventory{Project: project.Inspect(ctx.Cwd()), Catalog: catalog, Skills: promptSkills(opts)}
		if brief := projectContextBrief(inv, role, task); brief != "" {
			parts = append(parts, brief)
		}
		if index := c.knowledgeIndex(false); index != "" {
			sections.Set("cgosu_knowledge_index", index)
		}
	}
	parts = append(parts, "工具说明：switch_role 切角色；task_workflow 管理扁平任务队列；devflow_obs 回查被精简的大段输出；devflow_research 可在独立只读子会话做重型代码调查。"+c.handoffInstruction())
	sections.Set("devflow", strings.Join(parts, "\n\n"))
	return nil, nil
}

func (c *controller) onToolCall(ctx sdk.Context, ev map[string]any) (any, error) {
	toolName, _ := ev["toolName"].(string)
	input, _ := ev["input"].(map[string]any)

	c.mu.Lock()
	role := c.activeRole
	recovery := c.roleRecoveryPending
	stopped := c.userStopRequested
	wf := c.wf
	c.mu.Unlock()

	// Safety Gate 1: role recovery after compaction / reopen / branch switch
	if recovery && toolName != policy.ToolSwitchRole && !policy.IsWorkflowReadOnlyCall(toolName, input) {
		return map[string]any{
			"block":  true,
			"reason": "[devflow-recovery] 会话刚恢复或完成压缩，职责尚未重新确认；请先调用 switch_role(role=...) 确认角色后再执行。",
		}, nil
	}

	// Safety Gate 2: user stop protection
	if stopped && !policy.IsWorkflowReadOnlyCall(toolName, input) {
		return map[string]any{
			"block":  true,
			"reason": "[devflow-stop] 自动执行已停止，当前仅允许只读观察；用户说“继续”或执行 /devflow resume 后才可恢复执行。",
		}, nil
	}

	if reason := workflowBlockReason(wf, role, recovery, toolName, input); reason != "" {
		c.recordTrace(trace.Event{Event: "guard.blocked", Role: string(role), ToolName: toolName, Status: "workflow_boundary"})
		return map[string]any{"block": true, "reason": "[devflow-workflow] " + reason}, nil
	}

	// Hard role boundaries (architect read-only, docs-commit no source edits, no git push/nested RPC)
	if blocked, reason := policy.GuardToolCall(ctx.Cwd(), role, toolName, input); blocked {
		c.recordTrace(trace.Event{Event: "guard.blocked", Role: string(role), ToolName: toolName, Status: "role_boundary"})
		return map[string]any{"block": true, "reason": reason}, nil
	}

	// Deterministic edit-guard
	if toolName == "edit" {
		if blocked, reason := guard.CheckEditArgs(input); blocked {
			return map[string]any{"block": true, "reason": reason}, nil
		}
	}

	// Any non-handoff tool activity invalidates an older prepared handoff packet.
	if toolName != policy.ToolSessionHandoff {
		c.mu.Lock()
		c.handoffPkg = nil
		c.autoHandoff = nil
		c.mu.Unlock()
	}
	return nil, nil
}

func (c *controller) onToolResult(ctx sdk.Context, ev map[string]any) (any, error) {
	toolName, _ := ev["toolName"].(string)
	input, _ := ev["input"].(map[string]any)
	isError, _ := ev["isError"].(bool)
	parentID, _ := ev["parentToolCallId"].(string)
	if parentID != "" {
		return nil, nil
	}
	callID, _ := ev["toolCallId"].(string)
	c.recordToolProgress(toolName, callID, input, isError)

	text := extractToolResultText(ev["content"])
	var modifiedContent []map[string]any
	var appendedHints []string

	// 1) edit-guard error classification
	if toolName == "edit" && isError {
		if classified := guard.ClassifyEditError(text); classified != "" {
			modifiedContent = []map[string]any{{"type": "text", "text": classified}}
			text = classified
		}
	}

	// 2) Loop guardrails (repeated read / repeated tool error)
	routingTool := toolName == policy.ToolTaskWorkflow || toolName == policy.ToolSwitchRole || toolName == policy.ToolSessionHandoff
	if !routingTool && toolName != "" {
		if isError {
			editPath, _ := input["path"].(string)
			if hint := c.loops.ObserveToolError(toolName, editPath, guard.Digest(input), guard.Digest(text)); hint != "" {
				appendedHints = append(appendedHints, hint)
				c.recordTrace(trace.Event{Event: "guard.loop_hint", ToolName: toolName, Status: "repeated_error"})
			}
		} else if policy.IsCoreReadOnlyTool(toolName) && toolName != policy.ToolObs {
			if hint, stop := c.loops.ObserveRead(toolName, guard.Digest(input), guard.Digest(text)); hint != "" {
				appendedHints = append(appendedHints, hint)
				c.recordTrace(trace.Event{Event: "guard.loop_hint", ToolName: toolName, Status: "repeated_read"})
				if stop {
					ctx.Abort()
				}
			}
		} else {
			c.loops.ObserveNonReadSuccess()
		}
	}

	// 3) First-pass ObservationPack preview (only on large successful read/search/bash outputs)
	if !isError && modifiedContent == nil && c.shouldPreviewTool(ctx, toolName) {
		c.mu.Lock()
		isArch := c.activeRole == roles.Architect
		c.mu.Unlock()
		if preview, item, usage, ok := c.obs.Store(toolName, text, isArch); ok {
			modifiedContent = []map[string]any{{"type": "text", "text": preview}}
			c.savings.recordPreview(usage)
			c.refreshStatus(ctx)
			c.recordTrace(trace.Event{
				Event:       "obs.preview",
				ToolName:    toolName,
				Status:      "archived",
				BeforeBytes: usage.Original,
				AfterBytes:  usage.Shown,
				SavedTokens: (usage.Original - usage.Shown) / 4,
			})
			_ = item
		}
	}

	if modifiedContent == nil && len(appendedHints) == 0 {
		return nil, nil
	}
	if modifiedContent == nil {
		modifiedContent = cloneContentBlocks(ev["content"])
	}
	for _, hint := range appendedHints {
		modifiedContent = append(modifiedContent, map[string]any{"type": "text", "text": hint})
	}
	return map[string]any{"content": modifiedContent}, nil
}

func extractToolResultText(raw any) string {
	parts, _ := raw.([]any)
	var b strings.Builder
	for i, part := range parts {
		m, _ := part.(map[string]any)
		if m["type"] != "text" {
			return ""
		}
		s, ok := m["text"].(string)
		if !ok {
			return ""
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	return b.String()
}

func cloneContentBlocks(raw any) []map[string]any {
	parts, _ := raw.([]any)
	out := make([]map[string]any, 0, len(parts))
	for _, part := range parts {
		if m, ok := part.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func (c *controller) command(ctx sdk.Context, args string) error {
	action, body, _ := strings.Cut(strings.TrimSpace(args), " ")
	body = strings.TrimSpace(body)

	if (action == "" || action == "panel") && ctx.Mode() == "tui" && ctx.HasUI() {
		var err error
		action, body, err = c.openPanel(ctx)
		if err != nil || action == "" {
			return err
		}
	}

	switch action {
	case "", "panel", "status":
		ctx.Notify(c.statusSummary(ctx)+"\n\n"+help, "info")
		return nil
	case "stop", "pause":
		c.setUserStop(ctx, true, "command")
		ctx.Abort()
		ctx.Notify("DevFlow · 自动执行已停止（当前仅允许只读观察）。", "info")
		return nil
	case "init":
		trusted, err := ctx.IsProjectTrusted()
		if err != nil || !trusted {
			return errors.New("请先在 PiG 信任当前项目")
		}
		if err := policy.Init(ctx.Cwd()); err != nil {
			return err
		}
		ctx.Notify("已创建 .devflow.json（版本 2），可在 /devflow 面板按角色配置模型和推理强度。", "info")
		return nil
	case "role":
		role, ok := roles.Parse(body)
		if !ok {
			return errors.New("用法：/devflow role <architect|developer-test|docs-commit>")
		}
		msg, err := c.switchRole(ctx, role, "")
		if err != nil {
			return err
		}
		ctx.Notify(msg, "info")
		return nil
	case "fresh":
		return c.runFreshHandoff(ctx)
	case "_handoff":
		c.runAutoHandoff(ctx, body, true)
		return nil
	case "recover-handoff":
		return c.recoverHandoff(ctx, body)
	case "resume":
		return c.resumeCommand(ctx)
	case "retry":
		confirmUnknown := strings.Contains(body, "--confirm-unknown")
		taskID := strings.TrimSpace(strings.ReplaceAll(body, "--confirm-unknown", ""))
		return c.retryCommand(ctx, taskID, confirmUnknown)
	case "cancel":
		return c.cancelCommand(ctx)
	case "memory", "knowledge":
		return c.memoryCommand(ctx, action, body)
	case "project", "skills":
		return c.resourcesCommand(ctx, action, body)
	default:
		return errors.New(help)
	}
}

func (c *controller) statusSummary(ctx sdk.Context) string {
	c.mu.Lock()
	role := c.activeRole
	recovery := c.roleRecoveryPending
	stopped := c.userStopRequested
	wf := c.wf.Clone()
	hasHandoff := c.handoffPkg != nil
	autoPending := c.autoHandoff != nil && c.autoHandoff.packet != nil
	transferred := c.transferred
	hint := c.idleHintLocked()
	c.mu.Unlock()

	var lines []string
	roleLine := "角色：未指定"
	if role.Valid() {
		roleLine = fmt.Sprintf("角色：%s（%s）", role.Label(), role)
	}
	if recovery {
		roleLine += " · 待确认职责"
	}
	if stopped {
		roleLine += " · 已停止自动执行"
	}
	lines = append(lines, roleLine)
	if hint != "" {
		lines = append(lines, hint)
	}
	previewEnabled := true
	if cfg, err := c.effectiveConfig(ctx.Cwd()); err == nil {
		previewEnabled = cfg.PreviewEnabled()
		lines = append(lines, fmt.Sprintf("工作流策略：%s · 首轮预览：%v", cfg.Mode(), previewEnabled))
	}
	if wf != nil {
		lines = append(lines, wf.Display())
	} else {
		lines = append(lines, "工作流：无活动任务队列")
	}
	if transferred != nil {
		lines = append(lines, fmt.Sprintf("工作流 %s 已转出。仅在确认新会话未接手时，执行 /devflow recover-handoff %s 恢复队列，避免重复执行。", transferred.WorkflowID, transferred.WorkflowID))
	}
	if autoPending {
		lines = append(lines, "跨会话交接：等待本轮正常结束后自动切换")
	} else if hasHandoff {
		lines = append(lines, "跨会话交接：已就绪（运行 /devflow fresh 确认并切换新会话）")
	} else if c.canCheckpoint {
		lines = append(lines, fmt.Sprintf("工作流自动交接：已启用（待派发 ≥ %d%%，执行中 ≥ %d%%，压缩前检查点优先，支持工具主动交接）", dispatchHandoffPercent, checkpointHandoffPercent))
		lines = append(lines, fmt.Sprintf("普通会话自动交接：已启用（答复后 ≥ %d%%，工具批次结束 ≥ %d%%，压缩前优先）", dispatchHandoffPercent, checkpointHandoffPercent))
	} else if c.canAutoHandoff {
		lines = append(lines, fmt.Sprintf("工作流自动交接：已启用（待派发 ≥ %d%% 或工具主动交接）", dispatchHandoffPercent))
	} else {
		lines = append(lines, "工作流自动交接：当前宿主不支持，任务将在原会话续派")
	}
	if detail := c.savings.detail(previewEnabled); detail != "" {
		lines = append(lines, detail)
	}
	if previewEnabled {
		lines = append(lines, c.savings.projectionDetail())
	}
	return strings.Join(lines, "\n")
}

func traceDir() string {
	dir := os.Getenv("DEVFLOW_TRACE_DIR")
	if filepath.IsAbs(dir) {
		return dir
	}
	return ""
}

func (c *controller) recordTrace(ev trace.Event) {
	c.mu.Lock()
	if c.log == nil {
		c.log = trace.New(traceDir(), c.runtime)
	}
	log := c.log
	c.mu.Unlock()
	log.Write(ev)
}

func (c *controller) statusRoleLabel() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.activeRole.Valid() {
		return "DevFlow"
	}
	label := c.activeRole.Label()
	if c.userStopRequested {
		label += "(已停)"
	} else if c.roleRecoveryPending {
		label += "(待确认)"
	}
	return label
}

func (c *controller) statusModelLabel(ctx sdk.Context) string {
	info, err := ctx.GetModelInfo()
	if err != nil || info == nil || info.ID == "" {
		return ""
	}
	return info.Provider + "/" + info.ID
}

func (c *controller) statusProgressLabel() string {
	c.mu.Lock()
	wf := c.wf
	c.mu.Unlock()
	if !wf.Active() {
		return ""
	}
	return wf.ProgressLabel(" ")
}

func (c *controller) refreshStatus(ctx sdk.Context) {
	c.bar.update(ctx, c.statusRoleLabel(), c.statusProgressLabel(), c.statusModelLabel(ctx))
}

func (c *controller) effectiveConfig(cwd string) (policy.Config, error) {
	cfg, err := policy.Load(cwd)
	if err != nil {
		return policy.Config{}, err
	}
	c.mu.Lock()
	draft := c.draft
	c.mu.Unlock()
	if draft != nil && draft.cwd == cwd && draft.fingerprint == cfg.Fingerprint() {
		return draft.config, nil
	}
	return cfg, nil
}

type roleDraft struct {
	cwd, fingerprint string
	config           policy.Config
}

// branchCustomEntries returns decoded custom entries belonging to the active session branch.
func branchCustomEntries(ctx sdk.Context, branch []sdk.BranchEntry) ([]customBranchEntry, bool) {
	entries, err := ctx.GetEntries()
	if err != nil {
		return nil, false
	}
	onBranch := make(map[string]int, len(branch))
	hasConversation := false
	for i, b := range branch {
		if b.ID != "" {
			onBranch[b.ID] = i
		}
		if b.Type != "model_change" && b.Type != "thinking_level_change" {
			hasConversation = true
		}
	}
	ordered := make([]customBranchEntry, len(branch))
	present := make([]bool, len(branch))
	for _, raw := range entries {
		var hdr struct {
			ID         string          `json:"id"`
			ParentID   string          `json:"parentId"`
			Type       string          `json:"type"`
			CustomType string          `json:"customType"`
			Data       json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &hdr) != nil || hdr.Type != "custom" {
			continue
		}
		if idx, ok := onBranch[hdr.ID]; ok {
			ordered[idx] = customBranchEntry{ID: hdr.ID, ParentID: hdr.ParentID, CustomType: hdr.CustomType, Data: hdr.Data}
			present[idx] = true
		}
	}
	var out []customBranchEntry
	for i, ok := range present {
		if ok {
			out = append(out, ordered[i])
		}
	}
	return out, hasConversation
}

type customBranchEntry struct {
	ID         string
	ParentID   string
	CustomType string
	Data       json.RawMessage
}

func number(v any) *int64 {
	switch n := v.(type) {
	case float64:
		i := int64(n)
		return &i
	case interface{ Int64() (int64, error) }:
		if i, err := n.Int64(); err == nil {
			return &i
		}
	case int64:
		return &n
	case int:
		i := int64(n)
		return &i
	}
	return nil
}
