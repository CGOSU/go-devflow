package devflow

import (
	"strings"
	"testing"

	"devflow/internal/roles"
	"devflow/internal/workflow"
)

func readyWorkflow(t *testing.T) *workflow.State {
	t.Helper()
	wf, err := workflow.NewPlan("session", "goal", nil, []workflow.StepInput{
		{ID: "T1", Role: string(roles.Developer), Task: "implement"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	return wf
}

func TestCompactDispatchRequiresLiveReadyQueue(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*controller)
	}{
		{"outside run", func(c *controller) { c.agentActive = false }},
		{"previous recovery", func(c *controller) { c.armRecoveryLocked("reload") }},
		{"stopped", func(c *controller) { c.userStopRequested = true }},
		{"executing", func(c *controller) { c.wf.StartNext() }},
		{"awaiting review", func(c *controller) { c.wf.Status = workflow.StatusPaused }},
		{"replanning", func(c *controller) { c.wf.Status = workflow.StatusReplanning }},
		{"unknown", func(c *controller) { c.wf.Tasks[0].OutcomeUnknown = true }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &controller{wf: readyWorkflow(t), agentActive: true}
			tt.change(c)
			c.armRecoveryLocked("threshold")
			if !c.roleRecoveryPending || c.compactDispatch != nil {
				t.Fatal("must require role confirmation")
			}
		})
	}
}

func TestCompactDispatchOneSettlementOnly(t *testing.T) {
	for _, tt := range []struct {
		name          string
		change        func(*controller)
		aborted, want bool
	}{
		{name: "normal", want: true},
		{name: "manual", change: func(c *controller) { c.armRecoveryLocked("manual") }},
		{name: "branch", change: func(c *controller) { c.armRecoveryLocked("branch") }},
		{name: "new snapshot", change: func(c *controller) { c.wf = c.wf.Clone() }},
		{name: "user stopped", change: func(c *controller) { c.userStopRequested = true }},
		{name: "aborted", aborted: true},
		{name: "error", change: func(c *controller) { c.lastAssistantStop = "error" }},
		{name: "unfinished", change: func(c *controller) { c.lastAssistantStop = "toolUse" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &controller{wf: readyWorkflow(t), agentActive: true, lastAssistantStop: "stop"}
			c.armRecoveryLocked("threshold")
			if tt.change != nil {
				tt.change(c)
			}
			if got := c.takeCompactDispatchLocked(tt.aborted); got != tt.want {
				t.Fatalf("unexpected automatic dispatch: %v", got)
			}
			if !c.roleRecoveryPending || c.compactDispatch != nil || c.takeCompactDispatchLocked(false) {
				t.Fatal("consuming permission must not unlock tools or allow a second dispatch")
			}
		})
	}
}

func TestWorkflowIdleHints(t *testing.T) {
	c := &controller{wf: readyWorkflow(t), agentActive: true}
	check := func(want string) {
		t.Helper()
		got := c.idleHintLocked()
		if (want == "" && got != "") || !strings.Contains(got, want) {
			t.Fatalf("want hint containing %q, got %q", want, got)
		}
	}
	check("")
	c.agentActive = false
	check("/devflow resume")
	c.armRecoveryLocked("manual")
	check("职责待确认")
	c.userStopRequested = true
	check("用户已停止")
	c.userStopRequested = false
	c.wf.StartNext()
	check("/devflow role developer-test")
	c.roleRecoveryPending = false
	check("继续当前任务")
	c.wf.MarkCurrentUnknown("aborted")
	check("/devflow retry --confirm-unknown")
	c.wf = readyWorkflow(t)
	c.wf.Status = workflow.StatusPaused
	c.wf.PauseReason = workflow.PauseReview
	check("待审阅")
	c.wf.Status = workflow.StatusReplanning
	check("重规划")
	c.wf.Status = workflow.StatusRunning
	c.wf.Tasks[0].DependsOn = []string{"missing"}
	check("依赖")
	c.wf.Status = workflow.StatusCompleted
	check("")
	c.wf = nil
	check("")
}
