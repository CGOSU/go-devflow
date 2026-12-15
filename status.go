package devflow

import (
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// Parent and role sessions share one footer. Only the active source can
// publish a sample. The ticker bounds redraws independent of stream speed.
type statusBar struct {
	mu                sync.Mutex
	active            *activity
	savings           *savingsMeter
	done              chan struct{}
	workflow, shortID string
	last              []string
	total             time.Duration
	rendered          string
}

func (b *statusBar) register(e *sdk.Extension) {
	for _, kind := range []string{"agent_start", "turn_start", "message_update", "message_end", "tool_execution_start", "tool_execution_end", "session_before_compact", "session_compact", "session_compact_failed", "agent_end"} {
		e.OnEvent(kind, func(ctx sdk.Context, event map[string]any) (any, error) {
			if ctx.Mode() != "tui" {
				return nil, nil
			}
			switch kind {
			case "agent_start":
				b.begin(ctx, "", "", "")
			case "agent_end":
				b.finish(ctx, false, nil)
			default:
				b.observe(false, kind, event)
			}
			return nil, nil
		})
	}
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
	b.savings = nil
	b.workflow, b.shortID, b.rendered, b.last, b.total = "", "", "", nil, 0
	ctx.ClearStatus("devflow")
}

func (b *statusBar) begin(ctx sdk.Context, role, model, progress string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active != nil && b.active.role != "" && role == "" {
		return
	}
	b.stopLocked()
	now := time.Now()
	a := &activity{started: now, changed: now, phase: "准备中", role: role, model: cleanLine(model), progress: progress}
	b.active = a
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

func (b *statusBar) observe(child bool, kind string, event map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active != nil && (b.active.role != "") == child {
		b.active.observe(kind, event, time.Now())
	}
}

func (b *statusBar) finish(ctx sdk.Context, child bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.active
	if a == nil || (a.role != "") != child {
		return
	}
	now := time.Now()
	b.total += now.Sub(a.started)
	b.last = a.result
	if err != nil && len(b.last) == 0 {
		b.last = []string{"请求未完成"}
	}
	b.last = append(b.last, "累计 "+elapsed(b.total), a.role)
	b.stopLocked()
	// The command updates the queue phase after the child returns.
	if !child {
		b.paintLocked(ctx, ctx.Width(), now)
	}
}

func (b *statusBar) attach(w *work) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w.bar = b
	b.savings = w.savings
	b.last = nil
	b.shortID = w.shortID()
}

func (b *statusBar) update(ctx sdk.Context, w *work) {
	if ctx.Mode() != "tui" {
		ctx.SetStatus("devflow", w.badge())
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.workflow = w.progressBadge(w.phaseLabel())
	b.paintLocked(ctx, ctx.Width(), time.Now())
}

func (b *statusBar) line(width int, now time.Time) string {
	parts := []string{b.workflow}
	if b.active != nil {
		parts = b.active.live(now)
		if b.active.role == "" {
			parts = append(parts, b.workflow)
		}
	} else {
		parts = append(parts, b.last...)
	}
	if label := b.savings.label(); label != "" {
		// Keep the current action and TPS first, ahead of optional details.
		pos := 1
		if len(parts) > 1 && (strings.HasSuffix(parts[1], " TPS") || parts[1] == "TPS —") {
			pos++
		}
		if width > 0 {
			fits := func() bool { return tui.VisibleWidth(statusLine(0, parts[:pos]...))+3+tui.VisibleWidth(label) <= width }
			if b.active == nil && !fits() {
				parts[0] = strings.TrimPrefix(parts[0], "DevFlow · ")
			}
			if !fits() {
				label = strings.TrimSuffix(strings.Replace(label, "省≈", "≈", 1), " tok")
			}
		}
		parts = slices.Insert(parts, pos, label)
	}
	parts = append(parts, b.shortID)
	return statusLine(width, parts...)
}

func (b *statusBar) paintLocked(ctx sdk.Context, width int, now time.Time) {
	line := b.line(width, now)
	if line != b.rendered {
		b.rendered = line
		ctx.SetStatus("devflow", line)
	}
}
