package sol

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"slices"
)

// Keep each model's first known window and prices for this session. Replaying
// older replies with the current role's rates could undo an earlier cut.
type modelKey struct{ provider, id string }
type cachePolicy struct {
	window int
	ratio  float64 // price of normal input divided by price of a cache read
	write  float64 // price of a cache write divided by price of a cache read
}

// Only Anthropic-style usage reports cacheWrite1h; other providers do not
// expose a retention we can rely on, so their prefixes never count as expired.
const (
	shortCacheTTL = 5 * 60 * 1000
	longCacheTTL  = 60 * 60 * 1000
	ttlMargin     = 30 * 1000

	// Calibrated against real Pi/PiG sessions (heavy-tailed lifetimes):
	// start conservative at 16 future reads for short chats, ramp with
	// observed turns up to 64 (Lindy survival), and cap by estimated turns
	// remaining before the 85% handoff ceiling.
	minFutureReads    = 16.0
	maxFutureReads    = 64.0
	handoffCeiling    = 0.85
	priorTurnGrowth   = 1500.0
	growthPriorWeight = 4.0
)

type cacheBudget struct {
	rebuild float64 // extra cost of rebuilding one cached byte, in cache-read units
	used    float64 // latest observed prompt+output tokens (0 when absent)
	window  int     // model context window (0 when unknown)
	ttl     float64 // milliseconds; zero when unknown
}

func (a *Archive) RememberModel(provider, id string, window int, input, read, write float64) {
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
	if write > 0 && read > 0 {
		p.write = write / read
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

func finite(x float64) bool {
	return x > 0 && !math.IsNaN(x) && !math.IsInf(x, 0)
}

func (p cachePolicy) budget(reply map[string]any) cacheBudget {
	u, _ := reply["usage"].(map[string]any)
	in, read, written := numeric(u["input"]), numeric(u["cacheRead"]), numeric(u["cacheWrite"])
	cost, _ := u["cost"].(map[string]any)
	ratio, write := p.ratio, p.write
	// Use the rates actually recorded for this request when available.
	if rc := numeric(cost["cacheRead"]); read > 0 && rc > 0 {
		readRate := rc / read
		if ic := numeric(cost["input"]); in > 0 && ic > 0 {
			ratio = (ic / in) / readRate
		}
		if wc := numeric(cost["cacheWrite"]); written > 0 && wc > 0 {
			write = (wc / written) / readRate
		}
	}
	if !finite(ratio) {
		ratio = 20 // conservative default when pricing metadata is absent
	}
	// Providers that bill cache writes rebuild the prefix at the write rate.
	// Without reported writes, fall back to the plain input rate.
	unit := max(1, ratio)
	if written > 0 && finite(write) {
		unit = max(unit, write)
	}
	b := cacheBudget{
		rebuild: unit - 1,
		used:    max(numeric(u["totalTokens"]), in+read+written+numeric(u["output"])),
		window:  p.window,
	}
	if long, ok := u["cacheWrite1h"]; ok {
		// A request that wrote nothing does not reveal its retention.
		b.ttl = shortCacheTTL
		if numeric(long) > 0 || written == 0 {
			b.ttl = longCacheTTL
		}
	}
	return b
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

type cacheCut struct {
	o     observation
	short string
	ready int // zero for completed reads, otherwise the first eligible L2 reply count
}

type cachePlan struct {
	pending                 []cacheCut
	seen, offset, cachedEnd int
	budget                  cacheBudget
	firstUsed               float64
	firstSeen               int
	waiting                 bool
	// Message timestamps (ms). touched is the latest assistant reply, last
	// the latest message of any kind. Both come from history, so a replay
	// reaches the same decision as the original request.
	touched, last float64
}

func (c *cachePlan) horizon() float64 {
	life := min(maxFutureReads, max(minFutureReads, float64(c.seen)))
	if c.budget.window <= 0 || c.budget.used <= 0 {
		return life
	}
	room := handoffCeiling*float64(c.budget.window) - c.budget.used
	if room <= 0 {
		return 1
	}
	// Smooth the net token growth per turn toward a prior so early replies
	// with high initial system-prompt overhead or small test windows stay stable.
	prior := min(priorTurnGrowth, 0.02*float64(c.budget.window))
	dt := float64(max(0, c.seen-c.firstSeen))
	delta := max(0.0, c.budget.used-c.firstUsed)
	growth := max(prior/4, (delta+growthPriorWeight*prior)/(dt+growthPriorWeight))
	return min(life, max(1.0, room/growth))
}

// The idle gap runs from the previous reply's stream start to the newest
// local message, which underestimates the provider-side idle time.
func (c *cachePlan) expired() bool {
	return c.budget.ttl > 0 && c.touched > 0 && c.last-c.touched > c.budget.ttl+ttlMargin
}

func (c *cachePlan) observe(m map[string]any) {
	ts := numeric(m["timestamp"])
	if ts <= 0 {
		return
	}
	c.last = max(c.last, ts)
	if m["role"] == "assistant" {
		c.touched = ts
	}
}

// Completed reads become eligible together, interleaved with pending L2
// previews. Score both in message order so overlapping rebuilds count once.
func (c *cachePlan) closeReads(reads []observation) {
	c.waiting = true
	if len(reads) == 0 {
		return
	}
	for _, o := range reads {
		_, item := historyItem(o.id, o.tool, o.text)
		c.pending = append(c.pending, cacheCut{o: o, short: receipt(o, item, false)})
	}
	slices.SortFunc(c.pending, func(a, b cacheCut) int {
		return cmp.Compare(a.o.offset, b.o.offset)
	})
}

// Only bytes already sent in the previous prompt need rebuilding. Its
// assistant response and the newly produced tool results are still uncached.
// Scan candidate suffixes newest first. Saving S bytes for R future reads
// pays for rebuilding B remaining bytes if R*S > B*(rebuild/read - 1), where
// rebuild is the cache-write price, or the input price without billed writes.
// An expired prefix is rebuilt anyway, so every ready cut is free.
func (c *cachePlan) bestSuffix() int {
	horizon := c.horizon()
	unit := c.budget.rebuild
	if c.expired() {
		unit = 0
	}
	best := len(c.pending)
	benefit := 0.0
	saved := 0
	for i := len(c.pending) - 1; i >= 0; i-- {
		cut := c.pending[i]
		if cut.ready > c.seen {
			continue
		}
		saved += len(cut.o.text) - len(cut.short)
		rebuild := max(0, c.cachedEnd-cut.o.offset-saved)
		gain := horizon*float64(saved) - float64(rebuild)*unit
		if gain > benefit {
			best, benefit = i, gain
		}
	}
	return best
}

func (c *cachePlan) apply(a *Archive, stats *Projection) {
	// The completion receipt may be followed by a handoff to a new session.
	if c.waiting || len(c.pending) == 0 {
		return
	}
	for {
		best := c.bestSuffix()
		if best == len(c.pending) {
			return
		}
		// A failed archive must not subsidize other rewrites. Reprice the
		// remaining candidates before changing any messages.
		if !c.archiveReads(a, best) {
			continue
		}
		kept := c.pending[:best]
		for _, cut := range c.pending[best:] {
			if cut.ready > c.seen {
				kept = append(kept, cut)
				continue
			}
			stats.shorten(cut.o, cut.short, cut.ready != 0)
		}
		c.pending = kept
		return
	}
}

func (c *cachePlan) archiveReads(a *Archive, best int) bool {
	for i := len(c.pending) - 1; i >= best; i-- {
		cut := c.pending[i]
		if cut.ready == 0 {
			o := cut.o
			if _, ok := a.StoreHistory(o.id, o.tool, o.text); !ok {
				c.pending = slices.Delete(c.pending, i, i+1)
				return false
			}
		}
	}
	return true
}
