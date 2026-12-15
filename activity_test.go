package devflow

import (
	"strings"
	"testing"
	"time"

	"devflow/internal/roles"
	"devflow/internal/sol"
	"devflow/internal/state"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestStatusTracksEachModelTurn(t *testing.T) {
	start := time.Unix(100, 0)
	a := activity{role: "开发测试"}
	a.observe("turn_start", nil, start)
	live := func(d time.Duration) string { return statusLine(96, a.live(start.Add(d))...) }
	if got := live(time.Second); !strings.Contains(got, "等待模型 1.0s") || strings.Contains(got, "TPS") {
		t.Fatal(got)
	}
	delta := map[string]any{"type": "thinking_delta", "delta": "abcd"}
	a.observe("message_update", map[string]any{"assistantMessageEvent": delta}, start.Add(time.Second))
	if got := live(2 * time.Second); !strings.Contains(got, "≈0.5 TPS") || !strings.Contains(got, "首包 1.0s") || strings.Contains(got, "abcd") {
		t.Fatal(got)
	}
	message := map[string]any{"role": "assistant", "stopReason": "toolUse", "durationMs": 2000,
		"usage": map[string]any{"output": 40.0, "cacheRead": 1234.0, "cacheWrite": 5.0}}
	a.observe("message_end", map[string]any{"message": message}, start.Add(3*time.Second))
	if got := statusLine(96, a.result...); !strings.Contains(got, "20.0 TPS") || !strings.Contains(got, "R1234 W5") || strings.Contains(got, "≈") {
		t.Fatal(got)
	}
	read := map[string]any{"toolCallId": "a", "toolName": "read"}
	a.observe("tool_execution_start", read, start.Add(3*time.Second))
	a.observe("tool_execution_start", map[string]any{"toolCallId": "b", "toolName": "bash"}, start.Add(4*time.Second))
	if got := live(5 * time.Second); !strings.Contains(got, "执行工具 ×2") || strings.Contains(got, "TPS") {
		t.Fatal(got)
	}
	a.observe("tool_execution_end", read, start.Add(6*time.Second))
	if got := live(7 * time.Second); !strings.Contains(got, "执行 bash") {
		t.Fatal(got)
	}
	a.observe("tool_execution_end", map[string]any{"toolCallId": "b"}, start.Add(8*time.Second))
	a.observe("turn_start", nil, start.Add(9*time.Second))
	if got := live(10 * time.Second); len(a.result) != 0 || !strings.Contains(got, "等待模型 1.0s") || strings.Contains(got, "TPS") {
		t.Fatal(got, a.result)
	}
}

func TestStatusDoesNotInventMetrics(t *testing.T) {
	r := requestSample{start: time.Now(), bytes: 160}
	for reason, want := range map[string]string{"error": "请求失败", "aborted": "已中止", "stop": "TPS — · 缓存 —"} {
		m := map[string]any{"stopReason": reason, "usage": map[string]any{"cacheRead": 0, "cacheWrite": 0}}
		if got := statusLine(80, r.metrics(m, r.start.Add(time.Second))...); got != want {
			t.Fatal(got)
		}
	}
}

func TestStatusPrioritiesAndSource(t *testing.T) {
	w := new(work)
	w.record.ID = "ABCDEFGHmore"
	if !strings.Contains(w.badge(), "ABCDEFGH") || strings.Contains(w.badge(), "more") {
		t.Fatal(w.badge())
	}
	b := statusBar{workflow: "DevFlow · 已完成 · 1/1", shortID: w.shortID(), last: []string{"20.0 TPS", "首包 1.2s", "缓存 R200 W20"}}
	now := time.Now()
	for _, width := range []int{18, 40, 60, 96} {
		got := b.line(width, now)
		if tui.VisibleWidth(got) > width || width >= 40 && !strings.Contains(got, "20.0 TPS") || width >= 96 && !strings.Contains(got, "ABCDEFGH") {
			t.Fatal(width, got)
		}
	}
	b.active = &activity{role: "架构师", phase: "准备中", changed: now}
	b.observe(false, "turn_start", nil)
	if got := b.line(96, now); !strings.Contains(got, "准备中") || strings.Contains(got, "TPS") {
		t.Fatal(got)
	}
	b.observe(true, "auto_compaction_start", nil)
	if got := b.line(96, time.Now()); !strings.Contains(got, "压缩上下文") {
		t.Fatal(got)
	}
	b.observe(true, "auto_retry_start", nil)
	if got := b.line(96, time.Now()); !strings.Contains(got, "等待重试") {
		t.Fatal(got)
	}
}

func TestRoleSwitchDisplay(t *testing.T) {
	for _, test := range []struct {
		from, to     roles.Role
		title, label string
	}{
		{"", roles.Architect, "自动选角", "架构师"},
		{roles.Architect, roles.Developer, "角色切换", "架构师 → 开发测试"},
		{roles.Docs, roles.Docs, "沿用角色", "文档提交"},
	} {
		h := roles.Handoff{From: test.from, To: test.to}
		if got := autoHeading(h); got != "› "+test.title+"  "+test.label || handoffLabel(h) != test.label {
			t.Fatal(got)
		}
	}
	now := time.Now()
	b := statusBar{shortID: "ABCDEFGH", workflow: "DevFlow · 已完成 · 1/1", lastRole: "架构师 → 开发测试", last: []string{"20.0 TPS", "首包 1.0s", "缓存 R200 W30"}, savings: newSavingsMeter(*sol.Defaults(), state.SoLSavings{Packed: 3100})}
	for _, a := range []*activity{nil,
		{phase: "↑ 等待模型", role: b.lastRole, changed: now},
		{phase: streamingLabel, role: b.lastRole, changed: now, request: requestSample{start: now.Add(-time.Second), first: now, output: 20}},
	} {
		b.active = a
		for _, width := range []int{18, 40, 48, 64, 80, 110} {
			line := b.line(width, now)
			if tui.VisibleWidth(line) > width || !strings.Contains(line, "开发测试") || width >= 64 && !strings.HasPrefix(line, b.lastRole) {
				t.Fatal(width, line)
			}
			if width >= 40 && (!strings.Contains(line, "SoL") || (a == nil || a.phase == streamingLabel) && !strings.Contains(line, "20.0 TPS")) {
				t.Fatal(width, line)
			}
			if width >= 40 && a != nil && !strings.Contains(line, a.phase) {
				t.Fatal(width, line)
			}
		}
	}
	b.active = &activity{phase: "↑ 等待模型", changed: now}
	if got := b.line(100, now); !strings.HasPrefix(got, "主会话") || strings.Contains(got, "开发测试") {
		t.Fatal(got)
	}
	b.active = nil
	b.lastRole = parentLabel
	if got := b.line(100, now); !strings.HasPrefix(got, "主会话") || strings.Contains(got, "开发测试") {
		t.Fatal(got)
	}
}
