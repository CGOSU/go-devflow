package devflow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"devflow/internal/sol"
	"github.com/Pi-in-Go/PiG/extensions/sdk/tui"
)

func TestActivityLiveAndFinalMetrics(t *testing.T) {
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	a := &activity{started: start, changed: start, phase: "准备中", role: "开发测试", model: "openai/gpt-5"}

	a.observe("turn_start", nil, start)
	a.observe("message_update", map[string]any{
		"assistantMessageEvent": map[string]any{
			"type":  "text_delta",
			"delta": strings.Repeat("a", 80),
		},
	}, start.Add(500*time.Millisecond))

	live := strings.Join(a.live(start.Add(time.Second)), " · ")
	if !strings.Contains(live, "模型响应") || !strings.Contains(live, "TPS") || !strings.Contains(live, "首包 0.5s") {
		t.Fatalf("unexpected live metrics: %s", live)
	}

	a.observe("tool_execution_start", map[string]any{"toolCallId": "c1", "toolName": "read"}, start.Add(1500*time.Millisecond))
	if a.phase != "执行 read" {
		t.Fatalf("expected tool phase, got %q", a.phase)
	}
	a.observe("tool_execution_end", map[string]any{"toolCallId": "c1"}, start.Add(2*time.Second))

	a.observe("message_end", map[string]any{
		"message": map[string]any{
			"role":       "assistant",
			"stopReason": "stop",
			"durationMs": float64(2000),
			"usage": map[string]any{
				"output":     float64(100),
				"cacheRead":  float64(400),
				"cacheWrite": float64(50),
			},
		},
	}, start.Add(2*time.Second))
	final := strings.Join(a.result, " · ")
	if !strings.Contains(final, "50.0 TPS") || !strings.Contains(final, "缓存 R400 W50") || !strings.Contains(final, "输出 100") {
		t.Fatalf("unexpected final metrics: %s", final)
	}
}

func TestStatusBarTaskTime(t *testing.T) {
	start := time.Unix(100, 0)
	b := &statusBar{role: "开发测试", total: 3 * time.Minute}
	if got := b.line(100, start); strings.Contains(got, "本次") {
		t.Fatalf("unexpected timer before first request: %s", got)
	}
	a := &activity{started: start, changed: start, role: b.role, phase: "准备中"}
	b.active = a
	a.observe("turn_start", nil, start)
	a.observe("tool_execution_start", map[string]any{"toolCallId": "id", "toolName": "read"}, start.Add(time.Minute))
	now := start.Add(62 * time.Second)
	if got := b.line(100, now); !strings.Contains(got, "本次用时 1m2s") || !strings.Contains(got, "执行 read 2.0s") {
		t.Fatalf("task and phase timers: %s", got)
	}
	a.observe("tool_execution_end", map[string]any{"toolCallId": "id"}, now)
	a.observe("turn_start", nil, now)
	now = now.Add(time.Second)
	for _, width := range []int{16, 32, 40, 80} {
		if got := b.line(width, now); !strings.Contains(got, "1m3s") || tui.VisibleWidth(got) > width {
			t.Errorf("timer at width %d: %q", width, got)
		}
	}
	b.finishLocked(now, nil)
	if got := b.line(100, now.Add(time.Hour)); !strings.Contains(got, "本次用时 1m3s") || !strings.Contains(got, "会话累计 4m3s") {
		t.Fatalf("frozen task and session totals: %s", got)
	}
}

func TestStatusBarCompactWidthAndSavings(t *testing.T) {
	m := newSavingsMeter()
	m.beginTurn()
	m.recordPreview(sol.PreviewUsage{Original: 16000, Shown: 4000})
	if m.saved() != 3000 {
		t.Fatalf("expected 3000 saved tokens, got %d", m.saved())
	}
	b := &statusBar{
		savings:  m,
		role:     "开发测试",
		progress: "执行中 1/3",
		taskTime: 3 * time.Second,
		last:     []string{"42.0 TPS", "会话累计 3.0s"},
	}
	wide := b.line(120, time.Now())
	if !strings.Contains(wide, "开发测试") || !strings.Contains(wide, "42.0 TPS") || !strings.Contains(wide, "↓省≈3.0k tok (-75%)") {
		t.Fatalf("unexpected wide status line: %s", wide)
	}
	narrow := b.line(40, time.Now())
	if tui.VisibleWidth(narrow) > 40 || !strings.Contains(narrow, "本次 3.0s") {
		t.Fatalf("unexpected narrow status line: %q (%d)", narrow, tui.VisibleWidth(narrow))
	}
	notice1 := m.finishTurnNotice()
	if !strings.Contains(notice1, "本轮精简 1 次") || !strings.Contains(notice1, "省≈3.0k tok (-75%)") {
		t.Fatalf("unexpected first turn notice: %s", notice1)
	}
	if again := m.finishTurnNotice(); again != "" {
		t.Fatalf("expected empty notice on second call, got: %s", again)
	}
	m.beginTurn()
	m.recordPreview(sol.PreviewUsage{Original: 8000, Shown: 2000})
	notice2 := m.finishTurnNotice()
	if !strings.Contains(notice2, "本轮精简 1 次") || !strings.Contains(notice2, "本会话累计省≈4.5k tok") {
		t.Fatalf("unexpected cumulative turn notice: %s", notice2)
	}
}

func TestRunUsageCountsSuccessfulProjectionsOnce(t *testing.T) {
	m := newSavingsMeter()
	m.beginTurn()
	m.recordPreview(sol.PreviewUsage{Original: 16001, Shown: 4001})
	p := sol.Projection{PreviewSavedBytes: 400, ReadSavedBytes: 800}
	m.setProjection(p)
	m.setProjection(p)
	first, ok := m.finishRequest("toolUse", nil)
	if !ok || first.RunID == 0 || first.Seq != 1 || first.L2Saved != 100 || first.L3Saved != 200 {
		t.Fatalf("missing first projection: %+v", first)
	}
	if _, ok := m.finishRequest("stop", nil); ok {
		t.Fatal("duplicate message_end recorded")
	}
	for _, reason := range []string{"aborted", "error"} {
		m.setProjection(p)
		if _, ok := m.finishRequest(reason, nil); ok {
			t.Fatalf("recorded %s", reason)
		}
	}
	m.setProjection(sol.Projection{})
	if _, ok := m.finishRequest("stop", nil); ok {
		t.Fatal("recorded unchanged totals")
	}
	m.setProjection(p)
	second, ok := m.finishRequest("stop", nil)
	if !ok || second.RunID != first.RunID || second.Seq != 2 || second.L2Saved != 200 || second.L3Saved != 400 {
		t.Fatalf("incorrect cumulative progress: %+v", second)
	}
	run, ok := m.takeRun()
	if !ok || run.StartedAt <= 0 || run.StartedAt != second.StartedAt || run.RunID != second.RunID ||
		run.L1Saved != 3000 || run.L2Saved != 200 || run.L3Saved != 400 {
		t.Fatalf("incorrect run totals: %+v", run)
	}
	if _, ok := m.takeRun(); ok {
		t.Fatal("duplicated agent_end")
	}
	m.beginTurn()
	other, _ := m.takeRun()
	if other.RunID == run.RunID || other.L1Saved+other.L2Saved+other.L3Saved != 0 {
		t.Fatalf("previous run counted again: %+v", other)
	}
}

func TestProgressAccumulatesPartialTokens(t *testing.T) {
	m := newSavingsMeter()
	m.beginTurn()
	for i := 1; i <= 4; i++ {
		m.setProjection(sol.Projection{PreviewSavedBytes: 1, ReadSavedBytes: 3})
		progress, ok := m.finishRequest("length", nil)
		if ok != (i > 1) || progress.L2Saved != i/4 || progress.L3Saved != 3*i/4 {
			t.Fatalf("request %d: %+v, emitted=%t", i, progress, ok)
		}
	}
	m.reset()
	m.setProjection(sol.Projection{PreviewSavedBytes: 100})
	if _, ok := m.finishRequest("toolUse", nil); ok {
		t.Fatal("previous session leaked a late reply")
	}
}

func TestProgressRecordsRebuildOnlyForNewCuts(t *testing.T) {
	m := newSavingsMeter()
	m.beginTurn()
	p := sol.Projection{ReadSavedBytes: 8000, NewSavedTokens: 2000, RebuildTokens: 4500, PreviousPromptTokens: 12000, RebuildPremium: 24}
	usage := map[string]any{"input": 3, "cacheRead": 5300.0, "cacheWrite": 4697}
	m.setProjection(p)
	first, ok := m.finishRequest("toolUse", usage)
	if !ok {
		t.Fatal("missing progress after a new cut")
	}
	m.setProjection(p)
	m.setProjection(sol.Projection{ReadSavedBytes: p.ReadSavedBytes})
	next, ok := m.finishRequest("stop", usage)
	if !ok || next.L3Saved != 4000 || next.NewSavedTokens != 0 || next.RebuildTokens != nil || next.CacheRead != nil || next.MissedTokens != nil || next.BreakEvenReads != nil {
		t.Fatalf("a replay must only update cumulative savings: %+v", next)
	}
	// Older readers decode every field as an integer.
	b, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]int64
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["newSavedTokens"] != 2000 || fields["rebuildTokens"] != 4500 || fields["cacheRead"] != 5300 || fields["missedTokens"] != 4700 || fields["breakEvenReads"] != 57 {
		t.Fatalf("unexpected rebuild counters: %s", b)
	}
}

func TestRebuildMissUsesPromptOverlapAndCacheHistory(t *testing.T) {
	m := newSavingsMeter()
	m.beginTurn()
	p := sol.Projection{PreviewSavedBytes: 400, NewSavedTokens: 100, PreviousPromptTokens: 5000}
	for _, tc := range []struct {
		name               string
		previousCache      bool
		input, read, write int
		wantMiss           int // -1 means no measurement
	}{
		{"no usage", true, 0, 0, 0, -1},
		{"cache never reported", false, 8000, 0, 0, -1},
		{"cold after prior hit", true, 8000, 0, 0, 5000},
		{"at noise floor", true, 2000, 3976, 0, 0},
		{"above noise floor", false, 0, 3975, 2000, 1025},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.PreviousReportedCache = tc.previousCache
			m.setProjection(p)
			got, ok := m.finishRequest("stop", map[string]any{"input": tc.input, "cacheRead": tc.read, "cacheWrite": tc.write})
			if !ok || got.RebuildTokens == nil || *got.RebuildTokens != 0 {
				t.Fatal("a free rewrite still has a prediction")
			}
			if tc.wantMiss < 0 {
				if got.MissedTokens != nil {
					t.Fatal("unknown cache usage reported as a miss")
				}
				return
			}
			if got.CacheRead == nil || *got.CacheRead != int64(tc.read) || got.MissedTokens == nil || *got.MissedTokens != int64(tc.wantMiss) {
				t.Fatalf("incorrect cache measurement: %+v", got)
			}
		})
	}
}
