package devflow

import (
	"strings"
	"testing"
	"time"

	"devflow/internal/sol"
	"devflow/internal/state"
	"devflow/internal/trace"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestPreviewSavingsWithoutTracing(t *testing.T) {
	m := newSavingsMeter(*sol.Defaults(), state.SoLSavings{Packed: 7})
	if line := m.preview("read", sol.PreviewUsage{Original: 12001, Shown: 4003, Nested: 2}); !strings.Contains(line, "3001 → 预览 1001 · 省约 2000 tok（66.6%）") {
		t.Fatal(line)
	}
	m.preview("codemode", sol.PreviewUsage{Original: 20000, Shown: 4000})
	if line := m.preview("read", sol.PreviewUsage{Nested: 1}); line != "" {
		t.Fatal(line)
	}
	restored := newSavingsMeter(*sol.Defaults(), m.snapshot())
	for range 2 {
		detail := restored.detail()
		if !strings.Contains(detail, "首轮预览 2 次 · 嵌套归档 3 次") || !strings.Contains(detail, "8001 → 预览 2001 · 省约 6000 tok（75.0%）") || restored.snapshot().Total() != 6007 {
			t.Fatal(detail)
		}
	}
}

func TestSavingsWithoutTracing(t *testing.T) {
	// Two role sessions share one workflow, with no JSONL emitter.
	m := newSavingsMeter(*sol.Defaults(), state.SoLSavings{})
	if m.label() != "SoL 0 tok" {
		t.Fatal(m.label())
	}
	architect, dev := efficiency{savings: m}, efficiency{savings: m}
	architect.report(trace.Event{Event: "sol.pack", Status: "packed", SavedTokens: 2000, Forecast: 10})
	for _, e := range []trace.Event{
		{Event: "sol.reduce", Status: "local", SavedTokens: 400},
		{Event: "sol.reduce", Status: "model", SavedTokens: 100},
		{Event: "sol.compact", Status: "pressure", SavedTokens: 300},
		{Event: "sol.compact", Status: "economic", SavedTokens: 200},
		{Event: "sol.compact", Status: "pressure", SavedTokens: -100},
		{Event: "sol.pack", Status: "keep_prefix", SavedTokens: 500},
		{Event: "sol.compact", Status: "fallback", SavedTokens: 500},
		{Event: "sol.reduce", Status: "archive_failed", SavedTokens: 500},
		{Event: "sol.fusion", Status: "validated"},
		{Event: "sol.fusion", Status: "failed"},
		{Event: "sol.recall", AfterBytes: 200},
	} {
		dev.report(e)
	}
	want := state.SoLSavings{Packed: 2000, Reduced: 500, Compacted: 500, Recalls: 1, Fusions: 1}
	if m.snapshot() != want || m.label() != "SoL 省≈3.0k tok" || !strings.Contains(m.detail(), "工具归档 2000 · 日志精简 500 · 上下文压缩 500") {
		t.Fatal(m.detail())
	}
	off := newSavingsMeter(sol.Config{}, state.SoLSavings{})
	if off.label() != "" || off.detail() != "SoL 已关闭" {
		t.Fatal(off.detail())
	}
}

func TestSavingsFooter(t *testing.T) {
	m := newSavingsMeter(*sol.Defaults(), state.SoLSavings{Packed: 3100})
	now := time.Now()
	b := statusBar{workflow: "DevFlow · 已完成 · 1/1", savings: m, last: []string{"20.0 TPS", "首包 1.0s", "缓存 R200 W30"}}
	for _, a := range []*activity{nil,
		{phase: "↑ 等待模型", role: "架构师", changed: now},
		{phase: streamingLabel, role: "开发测试", changed: now, request: requestSample{start: now.Add(-time.Second), first: now, output: 20}},
	} {
		b.active = a
		for _, width := range []int{18, 40, 60, 96} {
			line := b.line(width, now)
			if tui.VisibleWidth(line) > width || width >= 40 && !strings.Contains(line, "SoL") || width >= 60 && !strings.Contains(line, m.label()) {
				t.Fatal(width, line)
			}
			if width >= 40 && (a == nil || a.phase == streamingLabel) && !strings.Contains(line, "20.0 TPS") {
				t.Fatal(width, line)
			}
			if width >= 40 && a != nil && !strings.Contains(line, a.phase) {
				t.Fatal(width, line)
			}
		}
	}
	b.active = nil
	b.attach(&work{savings: newSavingsMeter(*sol.Defaults(), state.SoLSavings{})})
	if got := b.line(90, now); !strings.Contains(got, "SoL 0 tok") || strings.Contains(got, "3.1k") {
		t.Fatal(got)
	}
}
