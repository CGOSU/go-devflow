package handoff

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"devflow/internal/roles"
	"devflow/internal/workflow"
)

func TestPacketValidateAndRender(t *testing.T) {
	pkg := &Packet{
		Version:         2,
		SourceSessionID: "s1",
		Role:            roles.Developer,
		Goal:            "重构 DevFlow Go 版",
		Constraints:     []string{"单主会话"},
		Completed:       []string{"重写 internal/policy"},
		Remaining:       []string{"补全集成测试"},
		Decisions:       []Decision{{Statement: "放弃三子会话黑盒", Status: "confirmed", Rationale: "实时流式体验更好"}},
		ApproachesTried: []Attempt{{Approach: "正则路由", Outcome: "容易掉进失忆主会话"}},
		NextStep:        "运行 mise run check",
	}
	if err := pkg.Validate(); err != nil {
		t.Fatal(err)
	}
	seed := pkg.RenderSeedPrompt()
	for _, want := range []string{"重构 DevFlow Go 版", "放弃三子会话黑盒", "正则路由", "运行 mise run check"} {
		if !strings.Contains(seed, want) {
			t.Fatalf("seed missing %q:\n%s", want, seed)
		}
	}

	oversized := &Packet{Goal: strings.Repeat("x", MaxBytes+10)}
	if err := oversized.Validate(); err == nil {
		t.Fatal("expected >32 KiB packet to be rejected")
	}
}

func TestLargeWorkflowHandoff(t *testing.T) {
	wf := &workflow.State{
		SessionID: "source", Status: workflow.StatusRunning,
		Summary: "升级服务", Constraints: []string{"保持兼容"},
		Tasks: []workflow.Task{
			{ID: "A", Status: workflow.TaskCompleted, Task: "迁移",
				Summary:      "已迁移" + strings.Repeat("记录", 8192) + "已核对",
				Verification: []string{"迁移测试通过"}},
			{ID: "C", Status: workflow.TaskPending, Task: "文档", DependsOn: []string{"B"}},
			{ID: "B", Status: workflow.TaskPending, Task: "集成测试", DependsOn: []string{"A"}},
		},
	}
	before := wf.Clone()
	p := NewWorkflowPacket(wf)
	p.Decisions = []Decision{{Statement: "分批上线"}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if p.SourceSessionID != "source" || p.NextStep != "B" || p.CreatedAt <= 0 || p.Version != 2 {
		t.Fatal("missing source metadata or selected a task with unmet dependencies")
	}
	seed := p.RenderWorkflowSeed()
	if !utf8.ValidString(seed) || len(seed) > MaxBytes {
		t.Fatalf("bad workflow seed (%d bytes)", len(seed))
	}
	for _, want := range []string{"升级服务", "保持兼容", "分批上线", "已迁移", "已核对", "迁移测试通过", "B 集成测试", "C 文档"} {
		if !strings.Contains(seed, want) {
			t.Errorf("missing %q in large workflow seed", want)
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var restored Packet
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wf, before) || !reflect.DeepEqual(restored.Workflow, before) {
		t.Fatal("rendering or persistence lost workflow data")
	}
	wf.StartNext()
	current := NewWorkflowPacket(wf)
	if current.NextStep != "B" || !strings.Contains(current.RenderWorkflowSeed(), "执行中") {
		t.Fatal("in-progress handoff lost the current task")
	}
}

func TestIndependentPacketLimits(t *testing.T) {
	size := func(v any) int {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	p := &Packet{Goal: "a"}
	p.Goal += strings.Repeat("x", MaxBytes-size(p))
	p.Workflow = &workflow.State{}
	p.Workflow.Summary = strings.Repeat("x", MaxWorkflowBytes-size(p.Workflow))
	if err := p.Validate(); err != nil {
		t.Fatalf("both limits are inclusive: %v", err)
	}
	p.Workflow.Summary += "x"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "工作流快照") {
		t.Fatalf("expected oversized workflow, got %v", err)
	}
	p.Workflow.Summary = strings.Repeat("<", 48<<10)
	p.Goal += "x"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "交接摘要") {
		t.Fatalf("workflow bypassed the notes limit: %v", err)
	}
	if err := NewWorkflowPacket(p.Workflow).Validate(); err != nil {
		t.Fatalf("automatic notes counted the full JSON-escaped goal: %v", err)
	}
}
