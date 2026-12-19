package devflow

import (
	"strings"
	"testing"
	"time"

	"devflow/internal/sol"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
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
		last:     []string{"42.0 TPS", "累计 3.0s"},
	}
	wide := b.line(120, time.Now())
	if !strings.Contains(wide, "开发测试") || !strings.Contains(wide, "42.0 TPS") || !strings.Contains(wide, "↓省≈3.0k tok (-75%)") {
		t.Fatalf("unexpected wide status line: %s", wide)
	}
	narrow := b.line(40, time.Now())
	if tui.VisibleWidth(narrow) > 40 {
		t.Fatalf("narrow line exceeds width 40: %q (%d)", narrow, tui.VisibleWidth(narrow))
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
