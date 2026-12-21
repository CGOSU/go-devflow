package workflow

import (
	"strings"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/roles"
)

func TestProgressLabelTracksCurrentStep(t *testing.T) {
	st, err := NewPlan("s1", "交付", nil, []StepInput{
		{ID: "docs", Role: string(roles.Docs), Task: "更新文档", DependsOn: []string{"code"}},
		{ID: "code", Role: string(roles.Developer), Task: "实现功能"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string, completed int) {
		t.Helper()
		if got := st.ProgressLabel(" "); got != want {
			t.Fatalf("progress label = %q, want %q", got, want)
		}
		if done, total := st.Progress(); done != completed || total != 2 {
			t.Fatalf("completed = %d/%d, want %d/2", done, total, completed)
		}
	}
	check("待派发 0/2", 0)
	st.StartNext()
	check("执行中 1/2", 0)
	if err := st.BlockCurrent("code", "等待确认", false); err != nil {
		t.Fatal(err)
	}
	check("已暂停 0/2", 0)
	if err := st.Retry("code", false); err != nil {
		t.Fatal(err)
	}
	st.StartNext()
	check("执行中 1/2", 0)
	if _, err := st.CompleteCurrent("code", "实现完成", nil); err != nil {
		t.Fatal(err)
	}
	check("待派发 1/2", 1)
	st.StartNext()
	check("执行中 2/2", 1)
	if got := st.Display(); !strings.Contains(got, "执行中 · 2/2") {
		t.Fatalf("unexpected status: %s", got)
	}
	if _, err := st.CompleteCurrent("docs", "文档完成", nil); err != nil {
		t.Fatal(err)
	}
	check("已完成 2/2", 2)
}

func TestShouldOrchestrate(t *testing.T) {
	if _, err := ShouldOrchestrate(policy.WorkflowOff, 5, ""); err == nil {
		t.Fatal("off mode must reject plans")
	}
	if ok, err := ShouldOrchestrate(policy.WorkflowAuto, 2, ""); err != nil || ok {
		t.Fatalf("auto mode with 2 tasks should skip: ok=%v err=%v", ok, err)
	}
	if ok, err := ShouldOrchestrate(policy.WorkflowAuto, 2, "required"); err != nil || !ok {
		t.Fatalf("auto mode with orchestration=required should orchestrate: ok=%v err=%v", ok, err)
	}
	if ok, err := ShouldOrchestrate(policy.WorkflowOn, 1, ""); err != nil || !ok {
		t.Fatalf("on mode should always orchestrate: ok=%v err=%v", ok, err)
	}
}

func TestWorkflowLifecycleAndGuards(t *testing.T) {
	// Reject architect as execution role
	if _, err := NewPlan("s1", "goal", nil, []StepInput{{ID: "T1", Role: string(roles.Architect), Task: "bad"}}, false); err == nil {
		t.Fatal("architect must not be an execution task role")
	}
	// Reject cycle
	if _, err := NewPlan("s1", "goal", nil, []StepInput{
		{ID: "T1", Role: string(roles.Developer), Task: "a", DependsOn: []string{"T2"}},
		{ID: "T2", Role: string(roles.Docs), Task: "b", DependsOn: []string{"T1"}},
	}, false); err == nil {
		t.Fatal("cycle must be rejected")
	}

	st, err := NewPlan("s1", "实现功能", []string{"保持兼容"}, []StepInput{
		{ID: "T1", Role: string(roles.Developer), Task: "实现逻辑", Acceptance: []string{"go test 通过"}},
		{ID: "T2", Role: string(roles.Docs), Task: "更新文档", DependsOn: []string{"T1"}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusPaused || st.PauseReason != PauseReview {
		t.Fatalf("expected review pause, got %s/%s", st.Status, st.PauseReason)
	}
	if err := st.Resume(); err != nil {
		t.Fatal(err)
	}
	t1, ok := st.StartNext()
	if !ok || t1.ID != "T1" || t1.Attempt != 1 {
		t.Fatalf("expected T1 to start, got %+v ok=%v", t1, ok)
	}

	// Simulate crash/interruption -> outcomeUnknown safety gate
	if !st.MarkCurrentUnknown("进程中断") {
		t.Fatal("expected MarkCurrentUnknown to mark T1")
	}
	if err := st.Resume(); err == nil {
		t.Fatal("Resume must reject unknown outcome")
	}
	if err := st.Retry("T1", false); err == nil {
		t.Fatal("Retry without confirmUnknown must fail")
	}
	if err := st.Retry("T1", true); err != nil {
		t.Fatalf("confirmed Retry failed: %v", err)
	}
	t1, ok = st.StartNext()
	if !ok || t1.Attempt != 2 {
		t.Fatalf("expected T1 attempt 2, got %+v", t1)
	}

	// Request replan while T1 is running: should defer until T1 completes
	if err := st.RequestReplan("顺便补个示例"); err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusRunning {
		t.Fatalf("replan while task running should stay running until boundary, got %s", st.Status)
	}
	done, err := st.CompleteCurrent("T1", "已实现逻辑", []string{"go test ./... ok"})
	if err != nil || done {
		t.Fatalf("expected T1 complete -> replanning, done=%v err=%v", done, err)
	}
	if st.Status != StatusReplanning {
		t.Fatalf("expected replanning status, got %s", st.Status)
	}
	if err := st.ApplyReplan("实现功能与示例", nil, false, []string{"T2"}, []StepInput{
		{ID: "T3", Role: string(roles.Developer), Task: "补示例", DependsOn: []string{"T1"}},
	}, false); err != nil {
		t.Fatalf("ApplyReplan failed: %v", err)
	}
	if st.PlanVersion != 2 || len(st.Constraints) != 1 || st.Constraints[0] != "保持兼容" {
		t.Fatalf("unexpected replan state: %+v", st)
	}

	// Finish remaining T2 and T3
	for _, wantID := range []string{"T2", "T3"} {
		next, ok := st.StartNext()
		if !ok || next.ID != wantID {
			t.Fatalf("expected %s, got %+v", wantID, next)
		}
		allDone, err := st.CompleteCurrent(wantID, "完成 "+wantID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if wantID == "T3" && !allDone {
			t.Fatal("expected workflow to complete after T3")
		}
	}
	if st.Status != StatusCompleted {
		t.Fatalf("expected completed, got %s", st.Status)
	}
}
