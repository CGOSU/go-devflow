package devflow

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"

	"devflow/internal/handoff"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const (
	autoCommand              = "/devflow _handoff "
	dispatchHandoffPercent   = 80
	checkpointHandoffPercent = 85
	entryAutoWorkflow        = "devflow.workflow.received.v2"
	entryTransferred         = "devflow.workflow.transferred.v2"
)

// Only live events and explicit dispatch commands can request a switch.
// Restoring a handoff packet never grants permission to replace a session.
type workflowHandoff struct {
	wf         *workflow.State
	packet     *handoff.Packet
	token      string
	claimed    bool
	compact    bool
	yielded    bool // the host ended this turn before its compaction check
	direct     bool // retry/resume already has a command context
	checkpoint taskCheckpoint
	ordinary   *ordinaryTransfer
}

// Stock PiG 0.9.5 either routes the deferred command to the model (TUI)
// or cancels setup when closing the outgoing session (RPC).
type handoffHost struct {
	SettledSessionSwitch bool `json:"settledSessionSwitch"`
	WorkflowCheckpoint   bool `json:"workflowCheckpoint"`
}

func handoffCapabilities() handoffHost {
	var info handoffHost
	if json.Unmarshal([]byte(os.Getenv("PIG_EXT_HOST_INFO")), &info) != nil {
		return handoffHost{}
	}
	return info
}

func (c *controller) prepareAutoHandoff(wf *workflow.State, pkg *handoff.Packet) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.canAutoHandoff || !c.agentActive || c.wf != wf || c.userStopRequested || c.roleRecoveryPending ||
		wf.NextReadyTask() == nil || wf.HasUnknownOutcome() {
		return false
	}
	c.autoHandoff = &workflowHandoff{wf: wf, packet: pkg}
	return true
}

func (c *controller) readyToTransferLocked(h *workflowHandoff) bool {
	if h == nil || c.autoHandoff != h || c.wf != h.wf || c.agentActive || len(c.activeTools) > 0 ||
		c.userStopRequested || c.roleRecoveryPending != h.compact || h.wf.HasUnknownOutcome() {
		return false
	}
	if !h.direct && c.lastAssistantStop != "stop" && !(h.yielded && c.lastAssistantStop == "toolUse") {
		return false
	}
	if t := h.ordinary; t != nil {
		return h.yielded && c.ordinaryAllowedLocked() && t.Packet.Role == c.activeRole &&
			t.Continue == (c.lastAssistantStop == "toolUse")
	}
	if h.checkpoint.TaskID != "" {
		return h.yielded && h.checkpoint.matches(h.wf) && c.activeRole == h.wf.CurrentTask().Role
	}
	return h.wf.NextReadyTask() != nil
}

func (c *controller) takeAutoHandoff(token string) *workflowHandoff {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.autoHandoff
	if token == "" || h == nil || h.claimed || h.token != token {
		return nil
	}
	h.claimed = true
	if !c.readyToTransferLocked(h) {
		return nil
	}
	return h
}

func canSwitchSession(ctx sdk.Context) bool {
	if trusted, err := ctx.IsProjectTrusted(); err != nil || !trusted {
		return false
	}
	if idle, err := ctx.IsIdle(); err != nil || !idle {
		return false
	}
	pending, err := ctx.HasPendingMessages()
	return err == nil && !pending
}

// Prefer a task boundary. A pending host compaction takes precedence over
// both percentages, but never bypasses the safety checks for a transfer.
func handoffDue(wf *workflow.State, percent float64, compactionDue bool) bool {
	if wf == nil || wf.Status != workflow.StatusRunning {
		return false
	}
	if compactionDue {
		return true
	}
	if wf.CurrentTaskID != "" {
		return percent >= checkpointHandoffPercent
	}
	return percent >= dispatchHandoffPercent
}

func highContextUsage(ctx sdk.Context, wf *workflow.State) bool {
	usage, err := ctx.GetContextUsage()
	if err != nil || usage == nil {
		return false
	}
	if usage.Percent != nil && handoffDue(wf, *usage.Percent, false) {
		return true
	}
	if usage.Tokens == nil || usage.ContextWindow <= 0 {
		return false
	}
	// A command dispatched on a resumed session has no preceding live
	// checkpoint. Match PiG 0.9.5's per-model reserve before prompting.
	settings, err := ctx.GetSettings()
	if err != nil {
		return false
	}
	compaction, _ := settings["compaction"].(map[string]any)
	model := ""
	if info, err := ctx.GetModelInfo(); err == nil && info != nil {
		model = info.Provider + "/" + info.ID
	}
	return thresholdDue(*usage.Tokens, usage.ContextWindow, compaction, model)
}

func thresholdDue(tokens, window int, cfg map[string]any, model string) bool {
	settings := sdk.DefaultCompactionSettings
	if enabled, ok := cfg["enabled"].(bool); ok {
		settings.Enabled = enabled
	}
	if n := number(cfg["reserveTokens"]); n != nil {
		settings.ReserveTokens = int(*n)
	}
	overrides, _ := cfg["modelOverrides"].(map[string]any)
	custom, _ := overrides[model].(map[string]any)
	if n := number(custom["reserveTokens"]); n != nil {
		settings.ReserveTokens = int(*n)
	}
	return sdk.ShouldCompact(tokens, window, settings)
}

// Retry/resume have already been authorized by the user. They do not pass
// through agent_settled, and can replace the session directly before dispatch.
func (c *controller) dispatchFromCommand(ctx sdk.Context, wf *workflow.State) {
	if c.canAutoHandoff && wf.NextReadyTask() != nil && highContextUsage(ctx, wf) && canSwitchSession(ctx) {
		c.mu.Lock()
		h := &workflowHandoff{wf: wf, token: rand.Text(), direct: true, compact: c.roleRecoveryPending}
		if !c.userStopRequested && !c.agentActive && len(c.activeTools) == 0 && c.wf == wf && !wf.HasUnknownOutcome() {
			c.autoHandoff = h
			c.mu.Unlock()
			c.runAutoHandoff(ctx, h.token, true)
			return
		}
		c.mu.Unlock()
		return
	}
	c.dispatchNextTask(ctx, wf)
}

// PiG permits NewSession only on command contexts. Ask the host to run a
// single-use command after agent_settled returns, before starting the next task.
func (c *controller) queueAutoHandoff(ctx sdk.Context, wf *workflow.State, compact bool) bool {
	c.mu.Lock()
	h := c.autoHandoff
	if h == nil || h.wf != wf {
		c.mu.Unlock()
		return false
	}
	if h.token != "" {
		c.mu.Unlock()
		return true
	}
	h.compact = compact
	explicit := h.packet != nil || h.ordinary != nil
	c.mu.Unlock()

	if !explicit && !compact && !highContextUsage(ctx, wf) {
		return false
	}
	if !canSwitchSession(ctx) {
		return false
	}
	c.mu.Lock()
	if c.autoHandoff != h || !c.readyToTransferLocked(h) {
		c.mu.Unlock()
		return false
	}
	token := rand.Text()
	h.token = token
	c.mu.Unlock()
	err := ctx.SendUserMessageWith(autoCommand+token, sdk.SendUserMessageOptions{ExpandPromptTemplates: new(true)})
	if err != nil {
		c.runAutoHandoff(ctx, token, false)
	}
	return true
}

func (c *controller) runAutoHandoff(ctx sdk.Context, token string, command bool) {
	if token == "" || !canSwitchSession(ctx) {
		return
	}
	sid, err := ctx.GetSessionID()
	h := c.takeAutoHandoff(token)
	if h == nil || err != nil || sid == "" {
		return
	}
	if h.ordinary != nil {
		if h.ordinary.Packet.SourceSessionID == sid {
			c.switchOrdinary(ctx, h, command)
		}
		return
	}
	if h.wf == nil || h.wf.SessionID != sid {
		return
	}
	keepSession := func(reason string) {
		ctx.Notify("DevFlow · "+reason+"，在原会话继续工作流。", "warning")
		c.dispatchTransferred(ctx, h.wf)
	}
	if !command {
		keepSession("宿主未能派发自动交接命令")
		return
	}
	pkg := h.packet
	if pkg == nil {
		pkg = handoff.NewWorkflowPacket(h.wf)
		if err := pkg.Validate(); err != nil {
			keepSession(err.Error())
			return
		}
	}
	opts := handoffOptions(ctx, pkg, true, h.checkpoint)
	if h.checkpoint.TaskID != "" {
		if err := ctx.AppendEntry(entryCheckpoint, h.checkpoint); err != nil {
			keepSession("无法保存执行中检查点")
			return
		}
	}
	// Retire the old branch before switching. Returning to it must not
	// dispatch a second copy of the queue now owned by the new session.
	if err := ctx.AppendEntry(entryTransferred, h.wf.WorkflowID); err != nil {
		keepSession("无法记录工作流交接")
		return
	}
	// Appending the marker yields to the host. A stop or new input during
	// that call must still be able to prevent replacement.
	c.mu.Lock()
	ready := c.readyToTransferLocked(h)
	c.mu.Unlock()
	if ready && canSwitchSession(ctx) {
		res, err := ctx.NewSession(opts)
		if err == nil && !res.Cancelled {
			return
		}
	}
	// Replacement can fail after shutdown. Never replay on a stale context.
	c.mu.Lock()
	same := c.wf == h.wf
	live := c.readyToTransferLocked(h)
	c.mu.Unlock()
	if same {
		if err := ctx.AppendEntry(entryWorkflow, h.wf); err != nil {
			ctx.Notify("DevFlow · 保存原会话工作流失败："+err.Error(), "error")
			return
		}
		if live && canSwitchSession(ctx) {
			keepSession("自动切换未完成")
		}
	}
}

// PiG shuts the source down before running setup. If the host dies in
// between, the old log is the only durable copy. Never resume it implicitly.
func (c *controller) recoverHandoff(ctx sdk.Context, id string) error {
	if !canSwitchSession(ctx) {
		return errors.New("请在受信任项目中等待会话空闲后再恢复交接")
	}
	c.mu.Lock()
	wf := c.transferred
	resumable := c.checkpoint.matches(wf)
	blocked := c.userStopRequested || c.agentActive || len(c.activeTools) != 0 || c.wf != nil
	c.mu.Unlock()
	sid, err := ctx.GetSessionID()
	if blocked || err != nil || sid == "" || wf == nil || wf.SessionID != sid || wf.WorkflowID != id ||
		(wf.NextReadyTask() == nil && !resumable) || wf.HasUnknownOutcome() {
		return errors.New("没有可恢复的转出队列，请用 /devflow status 核对会话、工作流编号和停止状态")
	}
	if err := c.persistWorkflow(ctx, wf); err != nil {
		return err
	}
	c.dispatchTransferred(ctx, wf)
	return nil
}
