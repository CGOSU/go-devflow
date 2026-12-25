package devflow

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"devflow/internal/sol"
)

// Keep cumulative first-pass savings separate from the most recent request.
type savingsMeter struct {
	mu               sync.Mutex
	projection       sol.Projection
	previewCount     int
	originalTokens   int
	previewTokens    int
	turnCount        int
	turnOriginal     int
	turnPreview      int
	started          time.Time
	runID            int64
	seq              int
	pending          bool
	l2Bytes, l3Bytes int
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
	m.started = time.Time{}
	m.pending = false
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
	m.pending = true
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
	m.started = time.Now()
	// Older usage readers decode every value as an integer. Use a positive
	// JSON-safe number alongside startedAt to distinguish concurrent runs.
	m.runID = 1 + rand.Int64N(1<<53-1)
	m.seq = 0
	m.pending = false
	m.l2Bytes, m.l3Bytes = 0, 0
}

// The host may rebuild context several times or abort before sending. Charge
// the last projection once, and only when the corresponding reply succeeds.
func (m *savingsMeter) finishRequest(stop string, usage map[string]any) (runProgress, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.pending || m.started.IsZero() {
		return runProgress{}, false
	}
	m.pending = false
	if !sol.SuccessfulRequest(stop) {
		return runProgress{}, false
	}
	beforeL2, beforeL3 := m.l2Bytes/4, m.l3Bytes/4
	m.l2Bytes += m.projection.PreviewSavedBytes
	m.l3Bytes += m.projection.ReadSavedBytes
	if m.l2Bytes/4 == beforeL2 && m.l3Bytes/4 == beforeL3 {
		return runProgress{}, false
	}
	// Cumulative byte totals preserve rounding and tolerate a missed write.
	m.seq++
	progress := runProgress{
		RunID: m.runID, StartedAt: m.started.UnixMilli(), Seq: m.seq,
		L2Saved: m.l2Bytes / 4, L3Saved: m.l3Bytes / 4,
	}
	if m.projection.NewSavedTokens > 0 {
		progress.recordRebuild(m.projection, usage)
	}
	return progress, true
}

type runProgress struct {
	RunID     int64 `json:"runId"`
	StartedAt int64 `json:"startedAt"`
	Seq       int   `json:"seq"`
	L2Saved   int   `json:"l2Saved"`
	L3Saved   int   `json:"l3Saved"`
	// Only the request that first shortens these results carries a prediction.
	// Omit unavailable observations so a measured zero stays distinguishable.
	NewSavedTokens int    `json:"newSavedTokens,omitempty"`
	RebuildTokens  *int   `json:"rebuildTokens,omitempty"`
	CacheRead      *int64 `json:"cacheRead,omitempty"`
	MissedTokens   *int64 `json:"missedTokens,omitempty"`
	BreakEvenReads *int   `json:"breakEvenReads,omitempty"`
}

func (p *runProgress) recordRebuild(projection sol.Projection, usage map[string]any) {
	p.NewSavedTokens = projection.NewSavedTokens
	p.RebuildTokens = new(projection.RebuildTokens)
	in, read, write := number(usage["input"]), number(usage["cacheRead"]), number(usage["cacheWrite"])
	if in == nil || read == nil || write == nil || *in < 0 || *read < 0 || *write < 0 {
		return
	}
	prompt := *in + *read + *write
	if prompt <= 0 {
		return
	}
	p.CacheRead = read
	// Match PiG's detectMiss. New input beyond the previous prompt cannot miss.
	if projection.PreviousPromptTokens <= 0 || (!projection.PreviousReportedCache && *read+*write == 0) {
		return
	}
	const cacheNoiseFloorTokens = 1024
	missed := min(int64(projection.PreviousPromptTokens), prompt) - *read
	if missed <= cacheNoiseFloorTokens {
		missed = 0
	}
	p.MissedTokens = &missed
	// Compare to later reuse at the same rates the planner used. This is
	// a threshold in equivalent full reads, not an assertion of savings.
	reads := math.Ceil(float64(missed) * projection.RebuildPremium / float64(p.NewSavedTokens))
	if reads >= 0 && reads < math.MaxInt {
		p.BreakEvenReads = new(int(reads))
	}
}

// Stored as a private session entry. No message content or cumulative timer
// is copied into a new session during handoff.
type runUsage struct {
	RunID      int64 `json:"runId"`
	StartedAt  int64 `json:"startedAt"`
	DurationMS int64 `json:"durationMs"`
	L1Saved    int   `json:"l1Saved"`
	L2Saved    int   `json:"l2Saved"`
	L3Saved    int   `json:"l3Saved"`
}

func (m *savingsMeter) takeRun() (runUsage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started.IsZero() {
		return runUsage{}, false
	}
	start := m.started
	m.started = time.Time{}
	return runUsage{
		RunID: m.runID, StartedAt: start.UnixMilli(), DurationMS: time.Since(start).Milliseconds(),
		L1Saved: max(0, m.turnOriginal-m.turnPreview), L2Saved: m.l2Bytes / 4, L3Saved: m.l3Bytes / 4,
	}, true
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
		return fmt.Sprintf("省 Token（首轮预览）：已开启（read %d KiB，其他工具 %d KiB / 架构师 %d KiB，本会话尚未触发）",
			sol.ReadPreviewThreshold>>10, sol.PreviewThreshold>>10, sol.PreviewLimit>>10)
	}
	saved := orig - prev
	pct := 100 * float64(saved) / float64(orig)
	return fmt.Sprintf("省 Token（首轮预览）：已精简 %d 次 · 原文≈%s → 预览≈%s · 省≈%s tok（-%.1f%%）", count, formatTok(orig), formatTok(prev), formatTok(saved), pct)
}
