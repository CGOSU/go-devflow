package devflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"devflow/internal/handoff"
	"devflow/internal/roles"
)

func TestOrdinaryProgressResumesFromReceipts(t *testing.T) {
	var p ordinaryProgress
	p.observe(map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "修改支付页面"},
		map[string]any{"type": "text", "text": "保持接口兼容"},
	}})
	p.observe(map[string]any{"role": "assistant", "content": []any{
		map[string]any{"type": "thinking", "text": "PRIVATE_THINKING"},
		map[string]any{"type": "toolCall", "arguments": map[string]any{"content": "RAW_CONTENT"}},
		map[string]any{"type": "text", "text": "我已检查表单。"},
	}})
	p.observe(map[string]any{"role": "toolResult", "content": "PRIVATE_RESULT"})
	p.tool("write", "op1", map[string]any{"path": "payment.go", "content": "RAW_CONTENT"}, false)
	p.tool("bash", "op2", map[string]any{"command": "printf PRIVATE_COMMAND >> result.txt"}, false)
	p.tool("edit", "op3", map[string]any{"path": "details.go"}, true)
	p.observe(map[string]any{"role": "user", "content": "继续处理"})
	pkg := p.packet("source", roles.Developer, true)
	if pkg == nil || pkg.Workflow != nil || pkg.Role != roles.Developer || pkg.SourceSessionID != "source" ||
		pkg.Goal != "继续处理" || len(pkg.Remaining) == 0 || len(pkg.Completed) != 1 || len(pkg.Verification) != 1 {
		t.Fatalf("invalid checkpoint: %+v", pkg)
	}
	seed := pkg.RenderOrdinarySeed()
	for _, s := range []string{"修改支付页面", "保持接口兼容", "我已检查表单", "payment.go", "result.txt", "op1", "op2", "op3", "details.go", "报错", "避免重复执行"} {
		if !strings.Contains(seed, s) {
			t.Errorf("missing %q in %s", s, seed)
		}
	}
	for _, s := range []string{"PRIVATE_", "RAW_CONTENT", "printf"} {
		if strings.Contains(seed, s) {
			t.Errorf("unexpected %q in %s", s, seed)
		}
	}
	for i := 0; i < 5; i++ {
		var restored ordinaryProgress
		restored.restore(pkg)
		pkg = restored.packet("next", roles.Developer, true)
		if pkg == nil || pkg.RenderOrdinarySeed() != seed {
			t.Fatalf("a repeated handoff changed or nested the notes: %+v", pkg)
		}
	}
}

func TestOrdinaryProgressNeedsUserText(t *testing.T) {
	var p ordinaryProgress
	p.observe(map[string]any{"role": "assistant", "content": "助手的回复"})
	if p.packet("s", "", true) != nil {
		t.Fatal("assistant text became the user goal")
	}
	p.observe(map[string]any{"role": "user", "content": "分析部署问题"})
	p.observe(map[string]any{"role": "assistant", "content": "要部署到哪个环境？"})
	wait := p.packet("s", "", false)
	if wait == nil || len(wait.Remaining) != 0 || !strings.Contains(wait.RenderOrdinarySeed(), "要部署到哪个环境") || !strings.Contains(wait.NextStep, "等待用户") {
		t.Fatalf("expected a handoff awaiting input: %+v", wait)
	}
	p.observe(map[string]any{"role": "user", "content": []any{map[string]any{"type": "image", "data": "XXXXX"}}})
	if p.packet("s", roles.Developer, true) != nil {
		t.Fatal("resumed old goal after an image-only request")
	}
}

func TestOrdinaryProgressIsBoundedAndIndependent(t *testing.T) {
	for _, text := range []string{strings.Repeat("中文", 5000), strings.Repeat("<>&", 5000)} {
		var p ordinaryProgress
		for i := 0; i < 20; i++ {
			label := fmt.Sprint(i)
			p.observe(map[string]any{"role": "user", "content": label + text})
			p.observe(map[string]any{"role": "assistant", "content": label + text})
			p.tool("edit", label, map[string]any{"path": label + text}, false)
			p.tool("bash", label, map[string]any{"command": "go test ./..."}, false)
		}
		snapshot := p
		for i := 0; i < 100; i++ {
			p.tool("read", fmt.Sprint(i), map[string]any{"path": "readme"}, false)
		}
		pkg := p.packet("s", roles.Developer, true)
		if pkg == nil || pkg.Validate() != nil || !utf8.ValidString(pkg.RenderOrdinarySeed()) || len(pkg.Completed) == 0 || !strings.Contains(pkg.Completed[len(pkg.Completed)-1], "· 19") {
			t.Fatalf("unusable checkpoint, packet=%v", pkg != nil)
		}
		data, err := json.Marshal(pkg)
		if err != nil || len(data) > handoff.MaxBytes {
			t.Fatalf("packet size=%d err=%v", len(data), err)
		}
		pkg.Completed[0] = "modified"
		if snapshot.changes != p.changes || snapshot.changes[0] == "modified" || snapshot.recent.Recent == p.recent.Recent {
			t.Fatal("progress or packet aliased mutable state")
		}
	}
}

func TestOrdinaryProgressCheckLabels(t *testing.T) {
	var p ordinaryProgress
	p.observe(map[string]any{"role": "user", "content": "HEAD" + strings.Repeat("内容", 4000) + "TAIL"})
	p.tool("bash", "verify-lint", map[string]any{"command": "mise run lint PRIVATE"}, false)
	p.tool("bash", "verify-go", map[string]any{"command": "go test ./... -token PRIVATE"}, true)
	p.tool("bash", "verify-build", map[string]any{"command": "pnpm run build --config PRIVATE"}, false)
	p.tool("bash", "other", map[string]any{"command": "echo go test PRIVATE"}, false)
	pkg := p.packet("s", roles.Developer, true)
	if pkg == nil || !strings.HasPrefix(pkg.Goal, "HEAD") || !strings.HasSuffix(pkg.Goal, "TAIL") || len(pkg.Verification) != 4 {
		t.Fatal("lost the user's first or last instruction or a command receipt")
	}
	for i, want := range []string{"检查", "测试", "构建", "bash"} {
		line := pkg.Verification[i]
		if !strings.HasPrefix(line, want) || strings.Contains(line, "PRIVATE") || strings.Contains(line, "通过") ||
			strings.Contains(line, "报错") != (i == 1) {
			t.Errorf("shell evidence %d = %q", i, line)
		}
	}
}
