package devflow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"devflow/internal/handoff"
	"devflow/internal/roles"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

func ordinaryController() *controller {
	c := &controller{canAutoHandoff: true, canCheckpoint: true, agentActive: true, activeRole: roles.Developer, lastAssistantStop: "toolUse"}
	c.observeProgressLocked(map[string]any{"role": "user", "content": "核对导出文件"})
	return c
}

func TestOrdinaryThresholds(t *testing.T) {
	for _, tt := range []struct {
		usage                       float64
		compact, atStop, afterTools bool
	}{
		{79.99, false, false, false},
		{80, false, true, false},
		{84.99, false, true, false},
		{85, false, true, true},
		{0, true, true, true},
	} {
		c := ordinaryController()
		if c.ordinaryDueLocked(tt.usage, tt.compact, true) != tt.afterTools {
			t.Errorf("tool boundary: %+v", tt)
		}
		c.lastAssistantStop = "stop"
		if c.ordinaryDueLocked(tt.usage, tt.compact, false) != tt.atStop || c.ordinaryDueLocked(tt.usage, tt.compact, true) {
			t.Errorf("reply boundary: %+v", tt)
		}
	}
}

func TestOrdinaryCheckpointNeedsSafeBoundary(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*controller)
	}{
		{"no user", func(c *controller) { c.ordinary = ordinarySession{} }},
		{"user stop", func(c *controller) { c.userStopRequested = true }},
		{"unpatched", func(c *controller) { c.canCheckpoint = false }},
		{"waiting for role", func(c *controller) { c.roleRecoveryPending = true }},
		{"manual handoff", func(c *controller) { c.handoffPkg = &handoff.Packet{Goal: "manual"} }},
		{"tool running", func(c *controller) { c.activeTools = map[string]bool{"edit": true} }},
		{"aborted", func(c *controller) { c.lastAssistantStop = "aborted" }},
		{"error", func(c *controller) { c.lastAssistantStop = "error" }},
		{"no receipt", func(c *controller) { c.lastAssistantStop = "stop" }},
		{"paused", func(c *controller) { c.wf = readyWorkflow(t); c.wf.Status = workflow.StatusPaused }},
		{"queue transferred", func(c *controller) { c.transferred = readyWorkflow(t) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := ordinaryController()
			tt.change(c)
			if c.armCheckpointLocked("session", true) || c.autoHandoff != nil {
				t.Fatal("unexpected ordinary handoff")
			}
		})
	}
}

func TestOrdinaryHandoffIsSingleUse(t *testing.T) {
	c := ordinaryController()
	if !c.armCheckpointLocked("source", true) {
		t.Fatal("missing checkpoint")
	}
	c.saveTaskTime(11 * time.Second)
	c.agentActive = false
	h := c.autoHandoff
	h.token = "once"
	if c.takeAutoHandoff("bad") != nil || c.takeAutoHandoff("once") != h || c.takeAutoHandoff("once") != nil {
		t.Fatal("incorrect token claim")
	}
	transfer := h.ordinary
	transfer.SeedID = "seed"
	if !transfer.validTarget("target", "seed") || transfer.validTarget("source", "seed") || transfer.validTarget("target", "different") {
		t.Fatal("incorrect destination binding")
	}
	next := &controller{canAutoHandoff: true, canCheckpoint: true, agentActive: true, lastAssistantStop: "toolUse"}
	next.ordinary.progress.restore(transfer.Packet)
	next.ordinary.next = transfer
	if next.ordinary.begin() != 11*time.Second || next.ordinaryDueLocked(98, true, true) {
		t.Fatal("lost task timer or immediately bounced into a new session")
	}
	if next.ordinaryDueLocked(30, false, true) || !next.ordinaryDueLocked(85, false, true) || !next.armCheckpointLocked("target", true) {
		t.Fatal("a subsequent long task did not regain handoff capability")
	}
	if next.ordinary.begin() != 0 || next.ordinary.active {
		t.Fatal("reused continuation on a later run")
	}
	c.activeRole = roles.Architect
	if c.readyToTransferLocked(h) {
		t.Fatal("stale role after settlement")
	}
}

func TestOrdinaryHistoryHasNoReplayAuthority(t *testing.T) {
	pkg := ordinaryController().ordinary.progress.packet("source", roles.Developer, true)
	data, err := json.Marshal(ordinaryTransfer{Packet: pkg, SeedID: "seed", Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	entries := []customBranchEntry{{ParentID: "seed", CustomType: entryOrdinaryReceived, Data: data}}
	branch := []sdk.BranchEntry{
		{Type: "message", Role: "user", ID: "seed", Content: "DO_NOT_NEST"},
		{Type: "message", Role: "toolResult", Content: "PRIVATE_OUTPUT"},
		{Type: "message", Role: "assistant", Content: "已核对文件格式", Thinking: "PRIVATE_REASONING"},
	}
	s := ordinarySession{progress: ordinaryHistory(branch, entries, "target")}
	if s.begin() != 0 || s.active {
		t.Fatal("replayed history")
	}
	s.observe(map[string]any{"role": "user", "content": "继续处理"})
	seed := s.progress.packet("target", roles.Developer, true).RenderOrdinarySeed()
	if !strings.Contains(seed, pkg.Goal) || !strings.Contains(seed, "已核对文件格式") || strings.Contains(seed, "PRIVATE") || strings.Contains(seed, "DO_NOT_NEST") {
		t.Fatal(seed)
	}
	branch = append(branch, sdk.BranchEntry{Type: "compaction"})
	if p := ordinaryHistory(branch, entries, "target"); p.goal != "" {
		t.Fatal("crossed a prior compaction")
	}
}
