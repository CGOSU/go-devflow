package devflow

import (
	"testing"

	"devflow/internal/handoff"
	"devflow/internal/workflow"
)

func TestAutomaticTransferRequiresLiveReadyQueue(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*controller)
		want   bool
	}{
		{"ready", func(*controller) {}, true},
		{"new input", func(c *controller) { c.autoHandoff = nil }, false},
		{"stopped", func(c *controller) { c.userStopRequested = true }, false},
		{"error", func(c *controller) { c.lastAssistantStop = "error" }, false},
		{"aborted", func(c *controller) { c.lastAssistantStop = "aborted" }, false},
		{"running", func(c *controller) { c.agentActive = true }, false},
		{"tool active", func(c *controller) { c.activeTools = map[string]bool{"read": true} }, false},
		{"changed queue", func(c *controller) { c.wf = c.wf.Clone() }, false},
		{"already dispatched", func(c *controller) { c.wf.StartNext() }, false},
		{"unknown", func(c *controller) { c.wf.Tasks[0].OutcomeUnknown = true }, false},
		{"needs review", func(c *controller) { c.wf.Status = workflow.StatusPaused }, false},
		{"replanning", func(c *controller) { c.wf.Status = workflow.StatusReplanning }, false},
		{"manual compaction", func(c *controller) { c.armRecoveryLocked("manual") }, false},
		{"recovery", func(c *controller) { c.roleRecoveryPending = true }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &controller{wf: readyWorkflow(t), agentActive: true, canAutoHandoff: true}
			if !c.prepareAutoHandoff(c.wf, nil) {
				t.Fatal("expected a handoff candidate")
			}
			c.agentActive = false
			c.lastAssistantStop = "stop"
			c.autoHandoff.token = "once"
			tt.change(c)
			if c.takeAutoHandoff("") != nil || c.takeAutoHandoff("stale") != nil {
				t.Fatal("unmatched command initiated a transfer")
			}
			if got := c.takeAutoHandoff("once"); (got != nil) != tt.want {
				t.Fatalf("received %v, want transfer %v", got, tt.want)
			}
			if c.takeAutoHandoff("once") != nil {
				t.Fatal("replayed an internal command")
			}
		})
	}
}

func TestAutomaticTransferCannotStartFromRestoredPacket(t *testing.T) {
	wf := readyWorkflow(t)
	c := &controller{wf: wf, canAutoHandoff: true, handoffPkg: &handoff.Packet{Workflow: wf.Clone()}}
	if c.prepareAutoHandoff(wf, c.handoffPkg) || c.takeAutoHandoff("old") != nil {
		t.Fatal("restored handoff should not schedule a transfer")
	}
	c.agentActive = true
	if c.prepareAutoHandoff(wf.Clone(), nil) {
		t.Fatal("replaced queue created a transfer")
	}
	c.canAutoHandoff = false
	if c.prepareAutoHandoff(wf, c.handoffPkg) {
		t.Fatal("unmodified host scheduled unsupported command")
	}
}
