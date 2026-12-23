package devflow

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"time"

	"devflow/internal/handoff"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const (
	autoCommand       = "/devflow _handoff "
	autoWindowPercent = 70
	entryAutoWorkflow = "devflow.workflow.received.v2"
	entryTransferred  = "devflow.workflow.transferred.v2"
)

// Only a live completion or a fresh session_handoff can request a switch.
// A restored handoff packet never grants permission to replace a session.
type workflowHandoff struct {
	wf      *workflow.State
	packet  *handoff.Packet
	token   string
	claimed bool
	compact bool
}

// Stock PiG 0.9.5 either routes the deferred command to the model (TUI)
// or cancels setup when closing the outgoing session (RPC).
func supportsAutoHandoff() bool {
	var info struct {
		SettledSessionSwitch bool `json:"settledSessionSwitch"`
	}
	return json.Unmarshal([]byte(os.Getenv("PIG_EXT_HOST_INFO")), &info) == nil && info.SettledSessionSwitch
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
	return h != nil && c.autoHandoff == h && c.wf == h.wf && !c.agentActive && len(c.activeTools) == 0 &&
		!c.userStopRequested && c.roleRecoveryPending == h.compact &&
		c.lastAssistantStop == "stop" && h.wf.NextReadyTask() != nil && !h.wf.HasUnknownOutcome()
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
	explicit := h.packet != nil
	c.mu.Unlock()

	if !explicit && !compact {
		usage, err := ctx.GetContextUsage()
		if err != nil || usage == nil || usage.Percent == nil || *usage.Percent < autoWindowPercent {
			return false
		}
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
	if h == nil || err != nil || sid == "" || h.wf.SessionID != sid {
		return
	}
	keepSession := func(reason string) {
		ctx.Notify("DevFlow · "+reason+"，在原会话继续工作流。", "warning")
		c.dispatchNextTask(ctx, h.wf)
	}
	if !command {
		keepSession("宿主未能派发自动交接命令")
		return
	}
	pkg := h.packet
	if pkg == nil {
		pkg = &handoff.Packet{
			Version: 2, SourceSessionID: sid, CreatedAt: time.Now().UnixMilli(),
			Goal: h.wf.Summary, Workflow: h.wf, NextStep: h.wf.NextReadyTask().ID,
		}
		if err := pkg.Validate(); err != nil {
			keepSession(err.Error())
			return
		}
	}
	opts := handoffOptions(ctx, pkg, true)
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
	blocked := c.userStopRequested || c.agentActive || len(c.activeTools) != 0 || c.wf != nil
	c.mu.Unlock()
	sid, err := ctx.GetSessionID()
	if blocked || err != nil || sid == "" || wf == nil || wf.SessionID != sid || wf.WorkflowID != id ||
		wf.NextReadyTask() == nil || wf.HasUnknownOutcome() {
		return errors.New("没有可恢复的转出队列，请用 /devflow status 核对会话、工作流编号和停止状态")
	}
	if err := c.persistWorkflow(ctx, wf); err != nil {
		return err
	}
	c.dispatchNextTask(ctx, wf)
	return nil
}
