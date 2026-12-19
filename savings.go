package devflow

import (
	"fmt"
	"sync"

	"devflow/internal/sol"
)

// savingsMeter tracks first-pass ObservationPack preview token savings in the current session.
type savingsMeter struct {
	mu             sync.Mutex
	previewCount   int
	originalTokens int
	previewTokens  int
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
	m.previewCount = 0
	m.originalTokens = 0
	m.previewTokens = 0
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
}

func (m *savingsMeter) saved() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return max(0, m.originalTokens-m.previewTokens)
}

func (m *savingsMeter) label() string {
	n := m.saved()
	switch {
	case n == 0:
		return ""
	case n >= 1_000_000:
		return fmt.Sprintf("预览省≈%.1fM tok", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("预览省≈%.1fk tok", float64(n)/1e3)
	default:
		return fmt.Sprintf("预览省≈%d tok", n)
	}
}

func (m *savingsMeter) detail() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.previewCount == 0 || m.originalTokens <= m.previewTokens {
		return ""
	}
	saved := m.originalTokens - m.previewTokens
	pct := 100 * float64(saved) / float64(m.originalTokens)
	return fmt.Sprintf("首轮预览：%d 次 · 原文≈%d → 预览≈%d · 省≈%d tok（%.1f%%）", m.previewCount, m.originalTokens, m.previewTokens, saved, pct)
}
