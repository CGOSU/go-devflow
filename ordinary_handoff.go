package devflow

import (
	"encoding/json"
	"time"

	"devflow/internal/handoff"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const (
	entryOrdinaryCheckpoint = "devflow.ordinary.checkpoint.v1"
	entryOrdinaryReceived   = "devflow.ordinary.received.v1"
)

// A new user request or a live transfer can start ordinary work. Loading a
// transcript, receiving a system event or seeing a role entry alone cannot.
type ordinarySession struct {
	progress    ordinaryProgress
	active      bool
	waitForRoom bool
	next        *ordinaryTransfer
}

type ordinaryTransfer struct {
	Packet    *handoff.Packet `json:"packet"`
	Continue  bool            `json:"continue"`
	ElapsedMS int64           `json:"elapsedMs,omitempty"`
	SeedID    string          `json:"seedId,omitempty"`
}

func (s *ordinarySession) begin() time.Duration {
	next := s.next
	s.next = nil
	s.active = next != nil && next.Continue
	s.waitForRoom = s.active
	if s.active {
		return time.Duration(next.ElapsedMS) * time.Millisecond
	}
	return 0
}

func (s *ordinarySession) observe(message map[string]any) {
	if message["role"] == "user" {
		s.active = true
		s.waitForRoom = false
	}
	if s.active {
		s.progress.observe(message)
	}
}

// A follow-up after reopening can be as short as "continue". Recover the
// relevant user requests and visible replies, never a live dispatch. Do not
// unroll an earlier handoff seed as if it were a new user request.
func ordinaryHistory(branch []sdk.BranchEntry, entries []customBranchEntry, sid string) (p ordinaryProgress) {
	start, users := 0, 0
	for i := len(branch) - 1; i >= 0; i-- {
		e := branch[i]
		if e.Type == "compaction" {
			start = i + 1
			break
		}
		if e.Role == "user" {
			users++
			if users == len(p.previous) {
				start = i
				break
			}
		}
	}
	for _, e := range entries {
		if e.CustomType != entryOrdinaryReceived {
			continue
		}
		var t ordinaryTransfer
		if json.Unmarshal(e.Data, &t) == nil && t.validTarget(sid, e.ParentID) {
			for i := start; i < len(branch); i++ {
				if branch[i].ID == t.SeedID {
					p.restore(t.Packet)
					start = i + 1
					break
				}
			}
		}
		break
	}
	for _, e := range branch[start:] {
		if e.Type == "message" && (e.Role == "user" || e.Role == "assistant") {
			p.observe(map[string]any{"role": e.Role, "content": e.Content})
		}
	}
	return p
}

func (c *controller) ordinaryAllowedLocked() bool {
	return c.canCheckpoint && c.ordinary.active && !c.ordinary.waitForRoom && !c.wf.Active() &&
		c.transferred == nil && c.handoffPkg == nil && !c.roleRecoveryPending && !c.userStopRequested
}

func (c *controller) ordinaryDueLocked(percent float64, threshold, toolsFinished bool) bool {
	// Never bounce straight into another session when the seed or a single
	// request already fills the model window. Leave PiG's fallback enabled.
	if !threshold && percent < dispatchHandoffPercent {
		c.ordinary.waitForRoom = false
		return false
	}
	if !c.ordinaryAllowedLocked() {
		return false
	}
	if toolsFinished {
		return c.lastAssistantStop == "toolUse" && (threshold || percent >= checkpointHandoffPercent)
	}
	return c.lastAssistantStop == "stop" && (threshold || percent >= dispatchHandoffPercent)
}

func (c *controller) armOrdinaryLocked(sid string, toolsFinished bool) bool {
	if !c.ordinaryAllowedLocked() || toolsFinished != (c.lastAssistantStop == "toolUse") {
		return false
	}
	pkg := c.ordinary.progress.packet(sid, c.activeRole, toolsFinished)
	if pkg == nil {
		return false
	}
	c.autoHandoff = &workflowHandoff{
		wf: c.wf, yielded: true,
		ordinary: &ordinaryTransfer{Packet: pkg, Continue: toolsFinished},
	}
	return true
}

func (c *controller) switchOrdinary(ctx sdk.Context, h *workflowHandoff, command bool) {
	t := *h.ordinary
	ready := func() bool {
		c.mu.Lock()
		ok := c.readyToTransferLocked(h)
		c.mu.Unlock()
		return ok && canSwitchSession(ctx)
	}
	// A source checkpoint is evidence, never permission to run. Only the
	// destination receives an entry bound to its setup message. Reading the
	// session ID during setup can still return the outgoing SDK replica.
	if command && ctx.AppendEntry(entryOrdinaryCheckpoint, t) == nil && ready() {
		opts := seededSession(ctx, t.Packet.RenderOrdinarySeed(), func(sm sdk.SetupSessionManager, seedID string) error {
			received := t
			received.SeedID = seedID
			_, err := sm.AppendCustomEntry(entryOrdinaryReceived, received)
			return err
		})
		if result, err := ctx.NewSession(opts); err == nil && !result.Cancelled {
			return
		}
	}
	// A veto can leave the source alive. A shutdown invalidates the offer.
	// Only a yielded tool request needs a continuation in the original log.
	if !ready() {
		return
	}
	ctx.Notify("DevFlow · 自动交接未完成，保留原会话。", "warning")
	if t.Continue {
		continueOrdinary(ctx)
	}
}

func (t *ordinaryTransfer) validTarget(sid, parent string) bool {
	pkg := t.Packet
	return sid != "" && parent != "" && t.SeedID == parent && pkg != nil && pkg.Version == 2 && pkg.SourceSessionID != "" &&
		pkg.SourceSessionID != sid && pkg.Workflow == nil && (pkg.Role == "" || pkg.Role.Valid()) && pkg.Validate() == nil
}

// Only session_start(new) with an otherwise empty setup can reach this path.
func (c *controller) receiveOrdinary(ctx sdk.Context, sid string, entry customBranchEntry) {
	var t ordinaryTransfer
	if json.Unmarshal(entry.Data, &t) != nil || !t.validTarget(sid, entry.ParentID) || !canSwitchSession(ctx) {
		return
	}
	if role := t.Packet.Role; role.Valid() {
		if _, err := c.switchRole(ctx, role, t.Packet.Goal); err != nil {
			ctx.Notify("DevFlow · 已载入交接背景，恢复角色失败，已暂停续做。"+err.Error(), "error")
			return
		}
	}
	if !canSwitchSession(ctx) {
		return
	}
	c.mu.Lock()
	if c.agentActive || c.userStopRequested || c.roleRecoveryPending || c.wf != nil {
		c.mu.Unlock()
		return
	}
	c.ordinary.progress.restore(t.Packet)
	if t.Continue {
		c.ordinary.next = &t
	}
	c.mu.Unlock()
	if t.Continue {
		ctx.Notify("DevFlow · 已切换新会话，继续当前任务。", "info")
		continueOrdinary(ctx)
	} else {
		ctx.Notify("DevFlow · 上轮已答复，已将背景带入新会话。", "info")
	}
}

func continueOrdinary(ctx sdk.Context) {
	const prompt = "【继续执行】接续用户最近的请求。先核对已写入的文件、工具返回状态和验证结果，仅完成剩余工作。不要重复有副作用的操作，无法确认结果时如实说明。"
	trigger := true
	if err := ctx.SendMessage("devflow.continue", prompt, false, sdk.SendMessageOptions{TriggerTurn: &trigger}); err != nil {
		ctx.Notify("DevFlow · 发送续做请求失败，已暂停。"+err.Error(), "error")
	}
}
