package queue

import (
	"testing"

	"devflow/internal/roles"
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
		if got := Detect(tc.text, roles.Docs).Role; got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
	if Detect("继续", "").Role != "" || Route("未明确类别的工作").Role != roles.Developer {
		t.Fatal("plain conversation must not inherit the explicit command fallback")
	}
}

func TestHandoffIntent(t *testing.T) {
	for _, text := range []string{
		"嗯规划实现", "嗯，规划实现", "规划实现", "先规划，再实现登录", "规划一下并实现", "好的，按架构师的建议执行吧",
		"按建议把该对接的都对接了，无法给出建议和缺少证据的先标记不要影响规划好的任务的执行，记住合适时机commit",
		"按建议啦", "按建议做", "那就按照刚才的方案来吧", "按方案实现", "plan and implement caching",
	} {
		want := Intent{Role: roles.Architect, Plan: true}
		if got := Detect(text, roles.Developer); got != want || Route(text) != want {
			t.Errorf("%q = %+v", text, got)
		}
	}
	for _, text := range []string{"规划实现方案", "规划实现了吗？", "按建议做了吗", "按建议实现，不要修改文件", "先规划，别实现", "看看项目还有什么要做的", "规划一下再实现？"} {
		if got := Detect(text, roles.Developer); got != (Intent{Role: roles.Architect}) {
			t.Errorf("%q = %+v", text, got)
		}
	}
	for _, text := range []string{"好的", "谢谢\n嗯规划实现", "不要执行", "我刚才把「规划实现」当成了让我直接改代码"} {
		if got := Detect(text, roles.Architect); got != (Intent{}) {
			t.Errorf("%q = %+v", text, got)
		}
	}
	if got := Detect("嗯，继续", ""); !got.Continue || got.Role != "" || Route("继续").Role != "" {
		t.Fatal(got)
	}
}

func TestConversationalHandoffs(t *testing.T) {
	for _, s := range []string{"我的pi-devflow pi插件版又更新了，感觉这一版很棒，你看之后帮我移植到go的版本里来，另外，我感觉go版的使用上不如pi插件的版的好用你看看是哪里出了问题", "插件刚更新了，请帮我把这版移植到 Go", "先看一下，然后帮我移植到 Go 版"} {
		if got := Detect(s, ""); got != (Intent{Role: roles.Architect, Plan: true}) {
			t.Errorf("no review plan: %q %+v", s, got)
		}
	}
	for _, s := range []string{"选 A", "选择第二个", "第二个方案呢？"} {
		if got := Detect(s, roles.Architect); got != (Intent{Role: roles.Architect}) {
			t.Errorf("lost follow-up %q: %+v", s, got)
		}
		for _, prev := range []roles.Role{"", roles.Developer, roles.Docs} {
			if got := Detect(s, prev); got != (Intent{}) {
				t.Errorf("unintended %q: %+v", s, got)
			}
		}
	}
	for _, s := range []string{"选 A 并执行", "选 A\n修复文件", "我在讨论「帮我移植到 Go」", "不要帮我移植到 Go", "帮我移植到 Go 吗？", "这句话是例子：帮我移植到 Go", "不要修改，帮我移植到 Go", "谢谢\n请帮我移植到 Go"} {
		if got := Detect(s, roles.Architect); got.Plan || got.Role == roles.Developer || got.Role == roles.Docs {
			t.Errorf("unsafe %q: %+v", s, got)
		}
	}
}

func TestPlanClarification(t *testing.T) {
	if got := Clarification(`{"clarify":" 范围？ "}`); got != "范围？" {
		t.Fatal(got)
	}
	for _, v := range []string{`{"clarify":"Q","role":"docs-commit"}`, `{"clarify":"Q"} []`, `[]`, `null`} {
		if Clarification(v) != "" {
			t.Fatal(v)
		}
	}
}
