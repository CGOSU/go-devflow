package sol

import (
	"encoding/json"
	"maps"
	"math"
)

// Keep each model's first known window and prices for this session. Replaying
// older replies with the current role's rates could undo an earlier cut.
type modelKey struct{ provider, id string }
type cachePolicy struct {
	window int
	ratio  float64 // price of normal input divided by price of a cache read
}

func (a *Archive) RememberModel(provider, id string, window int, input, read float64) {
	if id == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := modelKey{provider, id}
	if _, ok := a.models[key]; ok {
		return
	}
	if a.models == nil {
		a.models = make(map[modelKey]cachePolicy)
	}
	p := cachePolicy{window: window}
	if input > 0 && read > 0 {
		p.ratio = input / read
	}
	a.models[key] = p
}

func (a *Archive) policies() map[modelKey]cachePolicy {
	a.mu.Lock()
	defer a.mu.Unlock()
	return maps.Clone(a.models)
}

func numeric(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

func (p cachePolicy) budget(reply map[string]any) (ratio float64, pressure bool) {
	u, _ := reply["usage"].(map[string]any)
	in, read := numeric(u["input"]), numeric(u["cacheRead"])
	cost, _ := u["cost"].(map[string]any)
	ratio = p.ratio
	// Use the rates actually recorded for this request when available.
	if ic, rc := numeric(cost["input"]), numeric(cost["cacheRead"]); in > 0 && read > 0 && ic > 0 && rc > 0 {
		ratio = (ic / in) / (rc / read)
	}
	if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		ratio = 20 // conservative default when pricing metadata is absent
	}
	used := max(numeric(u["totalTokens"]), in+read+numeric(u["cacheWrite"])+numeric(u["output"]))
	return max(1, ratio), p.window > 0 && used >= 0.75*float64(p.window)
}

// Estimate payload offsets in the same units as the savings. Include tool
// arguments (notably edits), but never serialize full tool details or usage.
func messageBytes(m map[string]any) int {
	const overhead = 40
	switch content := m["content"].(type) {
	case string:
		return overhead + len(content)
	case []any:
		size := overhead
		for _, part := range content {
			b, _ := part.(map[string]any)
			switch b["type"] {
			case "text":
				text, _ := b["text"].(string)
				size += len(text)
			case "toolCall":
				args, _ := json.Marshal(b["arguments"])
				size += len(args) + overhead
			case "image":
				size += 4800
			case "thinking":
				text, _ := b["thinking"].(string)
				size += len(text)
			}
		}
		return size
	}
	return overhead
}

type previewCut struct {
	o     observation
	short string
	ready int
}

type cachePlan struct {
	pending                 []previewCut
	closed                  []observation
	seen, offset, cachedEnd int
	ratio                   float64
	pressure                bool
	waiting                 bool
}

// Only bytes already sent in the previous prompt need rebuilding. Its
// assistant response and the newly produced tool results are still uncached.
// Scan candidate suffixes newest first. Saving S bytes for R future reads
// pays for rebuilding B remaining bytes if R*S > B*(input/read - 1).
func (c *cachePlan) apply(a *Archive, stats *Projection) {
	// A completion receipt is normally followed by a final assistant reply.
	// Wait for actual continuation, even when there are only L2 candidates.
	if c.waiting {
		return
	}
	end := c.cachedEnd
	for _, o := range c.closed {
		if item, ok := a.StoreHistory(o.id, o.tool, o.text); ok && stats.shorten(o, receipt(o, item, false), false) {
			end = min(end, o.offset)
		}
	}
	c.closed = nil
	if len(c.pending) == 0 {
		return
	}
	// Explicit payback budget, not a forecast of how many turns remain.
	// Near the session handoff thresholds give window space more weight.
	const futureReads = 16
	horizon := futureReads
	if c.pressure {
		horizon *= 4
	}
	// The L3 cut already invalidates its suffix. Include mature previews
	// there for free without letting them subsidize an earlier rewrite.
	last := len(c.pending)
	for last > 0 && c.pending[last-1].ready > c.seen {
		last--
	}
	best := last
	benefit := 0.0
	saved := 0
	for i := last - 1; i >= 0; i-- {
		cut := c.pending[i]
		if cut.o.offset >= end {
			best = i
			continue
		}
		saved += len(cut.o.text) - len(cut.short)
		rebuild := max(0, end-cut.o.offset-saved)
		gain := float64(horizon*saved) - float64(rebuild)*(c.ratio-1)
		if gain > benefit {
			best, benefit = i, gain
		}
	}
	for _, cut := range c.pending[best:last] {
		stats.shorten(cut.o, cut.short, true)
	}
	c.pending = append(c.pending[:best], c.pending[last:]...)
}
