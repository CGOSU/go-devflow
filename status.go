package devflow

import (
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// Single-session live status bar rendered in PiG's footer.
type statusBar struct {
	mu       sync.Mutex
	active   *activity
	savings  *savingsMeter
	done     chan struct{}
	role     string
	progress string
	model    string
	last     []string
	total    time.Duration
	rendered string
}

func (b *statusBar) attachSavings(m *savingsMeter) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.savings = m
}

func (b *statusBar) stopLocked() {
	if b.done != nil {
		close(b.done)
	}
	b.done = nil
	b.active = nil
}

func (b *statusBar) reset(ctx sdk.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
	b.role, b.progress, b.model, b.rendered, b.last, b.total = "", "", "", "", nil, 0
	if b.savings != nil {
		b.savings.reset()
	}
	ctx.ClearStatus("devflow")
}

func (b *statusBar) begin(ctx sdk.Context, role, model, progress string) {
	if ctx.Mode() != "tui" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
	now := time.Now()
	a := &activity{started: now, changed: now, phase: "准备中", role: role, model: cleanLine(model), progress: progress}
	b.active = a
	b.role = role
	b.model = cleanLine(model)
	b.progress = progress
	b.last = nil
	width := ctx.Width()
	b.paintLocked(ctx, width, now)
	done := make(chan struct{})
	b.done = done
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				b.mu.Lock()
				if b.active == a {
					b.paintLocked(ctx, width, time.Now())
				}
				b.mu.Unlock()
			}
		}
	}()
}

func (b *statusBar) observe(kind string, event map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active != nil {
		b.active.observe(kind, event, time.Now())
	}
}

func (b *statusBar) finish(ctx sdk.Context, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.active
	if a == nil {
		return
	}
	now := time.Now()
	b.total += now.Sub(a.started)
	b.last = a.result
	if err != nil && len(b.last) == 0 {
		b.last = []string{"请求未完成"}
	}
	b.last = append(b.last, "累计 "+elapsed(b.total))
	b.stopLocked()
	if ctx.Mode() == "tui" {
		b.paintLocked(ctx, ctx.Width(), now)
	}
}

func (b *statusBar) update(ctx sdk.Context, role, progress, model string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.role = role
	b.progress = progress
	b.model = cleanLine(model)
	if b.active != nil {
		b.active.role = role
		b.active.progress = progress
		b.active.model = cleanLine(model)
	}
	if ctx.Mode() != "tui" {
		ctx.SetStatus("devflow", statusLine(0, role, progress, b.savings.label()))
		return
	}
	b.paintLocked(ctx, ctx.Width(), time.Now())
}

func (b *statusBar) line(width int, now time.Time) string {
	return b.renderLine(width, now, nil)
}

func (b *statusBar) renderLine(width int, now time.Time, styleSavings func(string) string) string {
	role, action, extras := b.role, b.progress, b.last
	if a := b.active; a != nil {
		live := a.live(now)
		role, action, extras = a.role, live[0], live[1:]
	}
	speed := ""
	if len(extras) > 0 && (strings.HasSuffix(extras[0], " TPS") || extras[0] == "TPS —") {
		speed, extras = extras[0], extras[1:]
	}
	savings := b.savings.label()
	fits := func() bool {
		return width <= 0 || tui.VisibleWidth(statusLine(0, role, action, speed, savings)) <= width
	}
	if !fits() && savings != "" {
		savings = b.savings.compactLabel()
	}
	if !fits() && savings != "" {
		savings = b.savings.tinyLabel()
	}
	if !fits() {
		if b.active != nil {
			action = b.active.phase
		} else {
			action, _, _ = strings.Cut(action, " ")
		}
	}
	styledSavings := savings
	if styledSavings != "" && styleSavings != nil {
		styledSavings = styleSavings(styledSavings)
	}
	if !fits() {
		var compact []string
		for _, field := range []string{role, action, speed, styledSavings} {
			next := append(compact, field)
			if field != "" && tui.VisibleWidth(strings.Join(next, " ")) <= width {
				compact = next
			}
		}
		return strings.Join(compact, " ")
	}
	parts := []string{role, action, speed, styledSavings}
	parts = append(parts, extras...)
	return statusLine(width, parts...)
}

func (b *statusBar) paintLocked(ctx sdk.Context, width int, now time.Time) {
	var styleSavings func(string) string
	if ctx.Mode() == "tui" {
		theme := ctx.UITheme()
		if _, err := theme.GetFgAnsi("success"); err == nil {
			styleSavings = func(s string) string { return theme.Fg("success", s) }
		}
	}
	line := b.renderLine(width, now, styleSavings)
	if line != b.rendered {
		b.rendered = line
		ctx.SetStatus("devflow", line)
	}
}
