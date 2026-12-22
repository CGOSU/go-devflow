package devflow

import (
	"slices"
	"strings"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

func TestStatusProgressLabelOnlyShowsActiveWorkflow(t *testing.T) {
	c := &controller{}
	check := func(want string) {
		t.Helper()
		if got := c.statusProgressLabel(); got != want {
			t.Errorf("footer progress = %q, want %q", got, want)
		}
	}
	check("")
	wf, err := workflow.NewPlan("session", "goal", nil, []workflow.StepInput{
		{ID: "code", Role: string(roles.Developer), Task: "implement"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	c.wf = wf
	next := wf.Clone()
	wf.StartNext()
	check("执行中 1/1")
	if _, err := wf.CompleteCurrent("code", "done", nil); err != nil {
		t.Fatal(err)
	}
	check("")
	c.wf = next
	check("待派发 0/1")
	if err := next.Cancel(); err != nil {
		t.Fatal(err)
	}
	check("")
}

func TestWorkflowExecutionBoundary(t *testing.T) {
	wf, err := workflow.NewPlan("session", "goal", nil, []workflow.StepInput{
		{ID: "code", Role: string(roles.Developer), Task: "implement"},
		{ID: "docs", Role: string(roles.Docs), Task: "document"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	check := func(role roles.Role, recovery bool, tool, arg string, blocked bool) {
		t.Helper()
		input := map[string]any{"action": arg, "role": arg}
		reason := workflowBlockReason(wf, role, recovery, tool, input)
		if (reason != "") != blocked {
			t.Fatalf("%s: role=%s tool=%s arg=%s blocked=%v, got %q", wf.PhaseLabel(), role, tool, arg, blocked, reason)
		}
	}
	check(roles.Architect, false, policy.ToolTaskWorkflow, "resume", true)
	check(roles.Architect, false, policy.ToolSwitchRole, "developer-test", true)
	if err := wf.Resume(); err != nil {
		t.Fatal(err)
	}
	check(roles.Architect, true, policy.ToolSwitchRole, "architect", false)
	check(roles.Architect, true, policy.ToolSwitchRole, "developer-test", true)
	check(roles.Architect, false, policy.ToolTaskWorkflow, "status", false)
	check(roles.Architect, false, "read", "", false)
	wf.StartNext()
	check(roles.Developer, true, policy.ToolSwitchRole, "developer-test", false)
	check(roles.Developer, false, "write", "", false)
	check(roles.Docs, false, "bash", "", true)
	if err := wf.BlockCurrent("code", "blocked", false); err != nil {
		t.Fatal(err)
	}
	check(roles.Developer, false, "bash", "", true)
	check(roles.Developer, false, policy.ToolTaskWorkflow, "retry", false)
	if err := wf.Retry("code", false); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"bash", "edit", "write", "codemode", "mcp__external", policy.ToolSwitchRole} {
		check(roles.Developer, false, tool, "docs-commit", true)
	}
	check(roles.Developer, false, policy.ToolTaskWorkflow, "request-replan", false)
	if err := wf.RequestReplan("revise"); err != nil {
		t.Fatal(err)
	}
	check(roles.Developer, false, "write", "", true)
	check(roles.Architect, false, policy.ToolTaskWorkflow, "replan", false)
	if err := wf.Cancel(); err != nil {
		t.Fatal(err)
	}
	check(roles.Developer, false, "write", "", false)
}

func TestCancelIsNotAModelAction(t *testing.T) {
	tool := new(controller).taskWorkflowTool()
	actions := tool.Parameters["properties"].(sdk.Schema)["action"].(sdk.Schema)["enum"].([]string)
	if slices.Contains(actions, "cancel") {
		t.Fatal("tool advertises cancellation")
	}
	if _, err := tool.Execute(sdk.Context{}, map[string]any{"action": "cancel"}); err == nil || !strings.Contains(err.Error(), "/devflow cancel") {
		t.Fatalf("legacy cancel must direct the user to the command: %v", err)
	}
}
