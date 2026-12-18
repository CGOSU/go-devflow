package devflow

import (
	"strings"
	"testing"

	"devflow/internal/queue"
	"devflow/internal/roles"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestPlainInputBoundary(t *testing.T) {
	for _, event := range []map[string]any{
		{"source": "rpc", "text": "实现"},
		{"source": "extension", "text": "实现"},
		{"source": "interactive", "text": "实现", "images": []any{"image"}},
		{"source": "interactive", "text": "实现", "streamingBehavior": "steer"},
		{"source": "interactive", "text": "实现", "streamingBehavior": "followUp"},
		{"source": "interactive", "text": " /devflow auto 实现"},
		{"source": "interactive", "text": "!echo test"},
	} {
		if text := plainInput(event); text != "" {
			t.Fatal(event, text)
		}
	}
	if text := plainInput(map[string]any{"source": "interactive", "text": " 修复错误\n保留格式  "}); text != "修复错误\n保留格式" {
		t.Fatal(text)
	}
}

func TestCompletedQueueFollowUp(t *testing.T) {
	p, err := queue.Decode("设计缓存", `[{"role":"developer-test","task":"开发","check":"测试"},{"role":"docs-commit","task":"说明","check":"核对"}]`)
	if err != nil {
		t.Fatal(err)
	}
	c := controller{work: &work{release: func() {}}}
	c.work.record.Plan = p
	plan := &c.work.record.Plan
	const question = "刚才那个方案还有没有更好的实现？"
	for _, phase := range []queue.Phase{queue.Ready, queue.Running, queue.Paused, queue.Blocked, queue.Unknown, queue.Review} {
		plan.Phase = phase
		if intent := c.takeIntent(question); intent != (queue.Intent{}) {
			t.Errorf("unexpected %s: %+v", phase, intent)
		}
	}
	plan.Phase = queue.Done
	plan.Index = len(plan.Tasks)
	for _, q := range []string{question, "上面的实现还有哪些风险？", "刚才的结果靠谱吗", "这个方案的取舍呢？", "有没有其他办法？"} {
		if intent := c.takeIntent(q); intent != (queue.Intent{Role: roles.Architect}) {
			t.Errorf("lost %q: %+v", q, intent)
		}
	}
	for _, q := range []string{"今天的天气呢？", "刚才那个方案直接改掉", "谢谢\n" + question, question + "\n再修改文件", "刚才那个方案我明白了"} {
		if intent := c.takeIntent(q); intent != (queue.Intent{}) {
			t.Errorf("unrelated %q: %+v", q, intent)
		}
	}
	if intent := c.takeIntent("继续"); intent != (queue.Intent{Continue: true}) {
		t.Error(intent)
	}
	if intent := c.takeIntent("修复新的问题"); intent.Role != roles.Developer {
		t.Error(intent)
	}
	c.work.clarification = "plan"
	if intent := c.takeIntent(question); intent.Role != "" {
		t.Error("pending clarification", intent)
	}
	c.work.clarification = ""
	c.work.broken = true
	if intent := c.takeIntent(question); intent.Role != "" {
		t.Error("broken", intent)
	}
	c.reset()
	if intent := c.takeIntent(question); intent.Role != "" {
		t.Error("reset", intent)
	}
	c.follow = roles.Developer
	if intent := c.takeIntent("继续"); intent.Role != roles.Developer || !intent.Continue || c.follow != "" {
		t.Error(intent)
	}
}

func TestRoleEntryDisplay(t *testing.T) {
	lines, err := renderRouteEntry(sdk.Context{}, map[string]any{"data": "› 开发测试\n\n\x1b[2J多行答复测试"}, sdk.EntryRenderOptions{}, 10)
	if err != nil || len(lines) < 4 || lines[1] != "" {
		t.Fatal(lines, err)
	}
	for _, line := range lines {
		if strings.ContainsAny(line, "\x1b\n") || tui.VisibleWidth(line) > 10 {
			t.Fatalf("invalid line %q", line)
		}
	}
}
