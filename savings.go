package devflow

import (
	"fmt"
	"sync"

	"devflow/internal/sol"
)

// Keep cumulative first-pass savings separate from the most recent request.
type savingsMeter struct {
	mu             sync.Mutex
	projection     sol.Projection
	previewCount   int
	originalTokens int
	previewTokens  int
	turnCount      int
	turnOriginal   int
	turnPreview    int
}

func newSavingsMeter() *savingsMeter {
	return &savingsMeter{}
}

func (m *savingsMeter) reset() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.projection = sol.Projection{}
	m.previewCount = 0
	m.originalTokens = 0
	m.previewTokens = 0
	m.turnCount = 0
	m.turnOriginal = 0
	m.turnPreview = 0
}

func (m *savingsMeter) setProjection(p sol.Projection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.projection = p
}

func (m *savingsMeter) projectionDetail() string {
	m.mu.Lock()
	p := m.projection
	m.mu.Unlock()
	return fmt.Sprintf("动态精简（最近一次请求）：历史预览 %d 条 · 工作流只读结果 %d 条 · 额外减少≈%s tok", p.Previews, p.Reads, formatTok(p.SavedBytes/4))
}

func (m *savingsMeter) beginTurn() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turnCount = 0
	m.turnOriginal = 0
	m.turnPreview = 0
}

func (m *savingsMeter) recordPreview(u sol.PreviewUsage) {
	if m == nil || u.Shown <= 0 || u.Original <= u.Shown {
		return
	}
	before, after := (u.Original+3)/4, (u.Shown+3)/4
	m.mu.Lock()
	defer m.mu.Unlock()
	m.previewCount++
	m.originalTokens += before
	m.previewTokens += after
	m.turnCount++
	m.turnOriginal += before
	m.turnPreview += after
}

func (m *savingsMeter) saved() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return max(0, m.originalTokens-m.previewTokens)
}

func formatTok(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func savedPercent(saved, orig int) int {
	if orig <= 0 || saved <= 0 {
		return 0
	}
	return (saved*100 + orig/2) / orig
}

func (m *savingsMeter) label() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	saved := max(0, m.originalTokens-m.previewTokens)
	orig := m.originalTokens
	m.mu.Unlock()
	if saved == 0 {
		return ""
	}
	return fmt.Sprintf("↓省≈%s tok (-%d%%)", formatTok(saved), savedPercent(saved, orig))
}

func (m *savingsMeter) compactLabel() string {
	n := m.saved()
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("↓省≈%s tok", formatTok(n))
}

func (m *savingsMeter) tinyLabel() string {
	n := m.saved()
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("↓≈%s", formatTok(n))
}

// finishTurnNotice returns a single calm turn-end notification if this turn saved tokens, and clears turn counters.
func (m *savingsMeter) finishTurnNotice() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	tc, to, tp := m.turnCount, m.turnOriginal, m.turnPreview
	sc, so, sp := m.previewCount, m.originalTokens, m.previewTokens
	m.turnCount, m.turnOriginal, m.turnPreview = 0, 0, 0
	m.mu.Unlock()

	turnSaved := max(0, to-tp)
	if tc == 0 || turnSaved == 0 {
		return ""
	}
	turnPct := savedPercent(turnSaved, to)
	if sc <= tc {
		return fmt.Sprintf("DevFlow · 本轮精简 %d 次，省≈%s tok (-%d%%)", tc, formatTok(turnSaved), turnPct)
	}
	sessionSaved := max(0, so-sp)
	sessionPct := savedPercent(sessionSaved, so)
	return fmt.Sprintf("DevFlow · 本轮精简 %d 次，省≈%s tok（本会话累计省≈%s tok，-%d%%）", tc, formatTok(turnSaved), formatTok(sessionSaved), sessionPct)
}

func (m *savingsMeter) detail(enabled bool) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	count, orig, prev := m.previewCount, m.originalTokens, m.previewTokens
	m.mu.Unlock()
	if count == 0 || orig <= prev {
		if !enabled {
			return "省 Token（首轮预览）：已关闭（可在 .devflow.json 设置 observationPack: true 开启）"
		}
		return "省 Token（首轮预览）：已开启（阈值 6 KiB / 架构师 8 KiB，本会话尚未触发）"
	}
	saved := orig - prev
	pct := 100 * float64(saved) / float64(orig)
	return fmt.Sprintf("省 Token（首轮预览）：已精简 %d 次 · 原文≈%s → 预览≈%s · 省≈%s tok（-%.1f%%）", count, formatTok(orig), formatTok(prev), formatTok(saved), pct)
}
