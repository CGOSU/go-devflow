package devflow

import (
	"fmt"
	"sync"

	"devflow/internal/sol"
	"devflow/internal/state"
	"devflow/internal/trace"
)

// Each workflow shares one meter across roles. The TUI ticker can read it
// while a tool callback is running, even with JSONL tracing disabled.
type savingsMeter struct {
	mu     sync.Mutex
	totals state.SoLSavings
}

func newSavingsMeter(cfg sol.Config, initial state.SoLSavings) *savingsMeter {
	if !cfg.ObservationPack && !cfg.Reducer && !cfg.Compact && !cfg.ActionFusion {
		return nil
	}
	return &savingsMeter{totals: initial}
}

func (m *savingsMeter) observe(e trace.Event) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Count a successful change once. A forecast, a cache hit and a fused
	// tool call do not provide a measured reduction in context size.
	n := max(0, e.SavedTokens)
	switch {
	case e.Event == "sol.pack" && e.Status == "packed":
		m.totals.Packed += n
	case e.Event == "sol.reduce" && (e.Status == "local" || e.Status == "model"):
		m.totals.Reduced += n
	case e.Event == "sol.compact" && (e.Status == "pressure" || e.Status == "economic"):
		m.totals.Compacted += n
	case e.Event == "sol.recall" && e.AfterBytes > 0:
		m.totals.Recalls++
	case e.Event == "sol.fusion" && e.Status == "validated":
		m.totals.Fusions++
	}
}

// Called only after matching a successful tool-end event, never on render.
func (m *savingsMeter) preview(tool string, u sol.PreviewUsage) string {
	if m == nil || u == (sol.PreviewUsage{}) {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.totals.NestedCount += u.Nested
	if u.Shown <= 0 || u.Shown > sol.PreviewLimit || u.Original <= u.Shown {
		return ""
	}
	before, after := (u.Original+3)/4, (u.Shown+3)/4
	m.totals.PreviewCount++
	m.totals.OriginalTokens += before
	m.totals.PreviewTokens += after
	m.totals.Packed += before - after
	return "› " + tool + " · " + previewLabel(before, after)
}

func previewLabel(before, after int) string {
	return fmt.Sprintf("原文 %d → 预览 %d · 省约 %d tok（%.1f%%）", before, after, before-after, 100*float64(before-after)/float64(before))
}

func (m *savingsMeter) snapshot() state.SoLSavings {
	if m == nil {
		return state.SoLSavings{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totals
}

func (m *savingsMeter) label() string {
	if m == nil {
		return ""
	}
	n := m.snapshot().Total()
	switch {
	case n == 0:
		return "SoL 0 tok"
	case n >= 1_000_000:
		return fmt.Sprintf("SoL 省≈%.1fM tok", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("SoL 省≈%.1fk tok", float64(n)/1e3)
	default:
		return fmt.Sprintf("SoL 省≈%d tok", n)
	}
}

func (m *savingsMeter) detail() string {
	if m == nil {
		return "SoL 已关闭"
	}
	s := m.snapshot()
	detail := fmt.Sprintf("SoL · 本工作流累计精简约 %d tokens\n工具归档 %d · 日志精简 %d · 上下文压缩 %d\n召回 %d 次 · 动作融合 %d 次", s.Total(), s.Packed, s.Reduced, s.Compacted, s.Recalls, s.Fusions)
	if s.PreviewCount > 0 || s.NestedCount > 0 {
		detail += fmt.Sprintf("\n首轮预览 %d 次 · 嵌套归档 %d 次", s.PreviewCount, s.NestedCount)
		if s.OriginalTokens > 0 && s.PreviewTokens > 0 {
			detail += "\n" + previewLabel(s.OriginalTokens, s.PreviewTokens)
		}
	}
	return detail + "\n仅估算上下文缩短量，未扣召回和额外模型开销。"
}
