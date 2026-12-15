package queue

import (
	"devflow/internal/roles"
	"testing"
)

func TestEvidenceIsBoundToCurrentAttempt(t *testing.T) {
	p, err := Decode("example", `[{"role":"developer-test","task":"write","check":"tests","require":["change","shell"]},{"role":"docs-commit","task":"docs","check":"README"}]`)
	if err != nil {
		t.Fatal(err)
	}
	done := `{"status":"complete","summary":"done"}`
	if p.Finish(done, []string{"c1:flow_write"}) == nil {
		t.Fatal("unbound finish")
	}
	if err = p.Begin(); err != nil {
		t.Fatal(err)
	}
	if p.Finish(done, []string{"c1:flow_write"}) == nil || p.Index != 0 || p.Phase != Blocked {
		t.Fatal("missing shell")
	}
	if err = p.Continue(false); err != nil {
		t.Fatal(err)
	}
	if err = p.Begin(); err != nil {
		t.Fatal(err)
	}
	if len(p.Current().Evidence) != 0 || p.Current().Attempt != 2 {
		t.Fatal("stale receipts")
	}
	if err = p.Finish(done, []string{"c1:flow_edit", "c2:flow_bash"}); err != nil {
		t.Fatal(err)
	}
	if p.Current().Role != roles.Docs || p.Index != 1 {
		t.Fatal("task transition")
	}
	if err = p.Begin(); err != nil {
		t.Fatal(err)
	}
	if p.Finish(done, nil) == nil || p.Phase != Blocked {
		t.Fatal("missing evidence")
	}
}

func TestUnknownIsNotReady(t *testing.T) {
	p, _ := New("", []Step{{Task: "task", Role: roles.Developer}})
	p.Phase = Unknown
	if p.Continue(false) == nil || p.Begin() == nil {
		t.Fatal("unconfirmed retry")
	}
	if p.Continue(true) != nil || p.Begin() != nil {
		t.Fatal("explicit retry failed")
	}
}

func TestRejectInvalidPlan(t *testing.T) {
	for _, input := range []string{"[]", "invalid", `[{"role":"developer-test","task":"X","check":"Y","requires":["change"]}]`, `[{"role":"architect","task":"X","check":"Y"}]`, `[{"role":"developer-test","task":"X"}]`, `[{"role":"docs-commit","task":"X","check":"Y","require":["shell"]}]`} {
		if _, err := Decode("", input); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestAutomaticRoleSelection(t *testing.T) {
	for _, tc := range []struct {
		text string
		want roles.Role
	}{
		{"请帮我分析模型缓存命中率", roles.Architect},
		{"先审查 README 的说明", roles.Architect},
		{"修复了吗？", roles.Architect},
		{"Review the implementation", roles.Architect},
		{"麻烦你更新一下 README.md", roles.Docs},
		{"再把文档补齐", roles.Docs},
		{"请提交这次文档变更", roles.Docs},
		{"Please update the docs", roles.Docs},
		{"帮我修复下问题", roles.Developer},
		{"继续实现自动选角", roles.Developer},
		{"把推理配置也做到面板里", roles.Developer},
		{"Run the unit tests", roles.Developer},
		{"继续", roles.Docs},
		{"你好", ""},
		{"谢谢\n修复是引用内容", ""},
		{"不要修改文件", ""},
		{"planet", ""},
	} {
		if got := DetectRole(tc.text, roles.Docs); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
	if DetectRole("继续", "") != "" || Route("未明确类别的工作") != roles.Developer {
		t.Fatal("plain conversation must not inherit the explicit command fallback")
	}
}
