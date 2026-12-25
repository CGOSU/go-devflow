package sol

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"sort"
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
	handoffPercent    = 85
	priorTurnGrowth   = 1500.0
	growthPriorWeight = 4.0
)

type cacheBudget struct {
	prompt       int // reported input, including cache reads and writes
	reportsCache bool
	zeroRead     bool    // explicit zero, not a missing usage field
	rebuild      float64 // extra cost of rebuilding one cached byte, in cache-read units
	used         float64 // latest observed prompt+output tokens (0 when absent)
	window       int     // model context window (0 when unknown)
	ttl          float64 // milliseconds; zero when unknown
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
	n, _ := parseNumber(v)
	return n
}

func parseNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func finite(x float64) bool {
	return x > 0 && !math.IsNaN(x) && !math.IsInf(x, 0)
}

func (p cachePolicy) budget(reply map[string]any) cacheBudget {
	u, _ := reply["usage"].(map[string]any)
	in, written := numeric(u["input"]), numeric(u["cacheWrite"])
	read, hasRead := parseNumber(u["cacheRead"])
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
		prompt:       int(in + read + written),
		reportsCache: read+written > 0,
		zeroRead:     hasRead && read == 0,
		rebuild:      unit - 1,
		used:         max(numeric(u["totalTokens"]), in+read+written+numeric(u["output"])),
		window:       p.window,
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
	o       observation
	short   string
	ready   int  // zero for workflow reads, otherwise the first eligible L2 reply count
	archive bool // full text must be archived before replacing it
}

// An observed prompt ends immediately before its assistant reply. Tool calls
// in that reply share one boundary, even if the results arrive separately.
type promptBoundary struct {
	offset, seen, tokens int
	saved                int // bytes already removed when this prompt was sent
}

type cachePlan struct {
	scope                   readScope
	flow                    workflowHorizon
	model                   modelKey
	nextProvider            string
	lastCold                int // prompt offset of the last full miss on a warm model
	boundaries              []promptBoundary
	previousPrompt          int
	reportedCache           bool
	pending                 []cacheCut
	seen, offset, cachedEnd int
	budget                  cacheBudget
	firstUsed               float64
	firstSeen               int
	waiting                 bool
	// Message timestamps (ms). touched is the latest successful or metered
	// reply, last the latest observed message. Use history for stable retries.
	touched, last float64
}

func (c *cachePlan) recordPrompt(pos, saved int, key modelKey, budget cacheBudget) {
	// A full miss may itself have primed the next request. Keep protecting
	// that prefix while we have prompt measurements for the same model.
	if key == c.model && c.budget.reportsCache && budget.prompt > 0 {
		budget.reportsCache = true
		if budget.zeroRead {
			c.lastCold = pos
		}
	}
	c.cachedEnd, c.budget = pos, budget
	if c.firstUsed == 0 && budget.used > 0 {
		c.firstUsed, c.firstSeen = budget.used, c.seen
	}
	if key != c.model {
		c.model, c.boundaries = key, c.boundaries[:0]
		c.lastCold = 0
	}
	if budget.prompt > 0 {
		c.boundaries = append(c.boundaries, promptBoundary{pos, c.seen, budget.prompt, saved})
	}
}

func (c *cachePlan) unchangedPrefix(offset int) []promptBoundary {
	n := sort.Search(len(c.boundaries), func(i int) bool { return c.boundaries[i].offset > offset })
	return c.boundaries[:n]
}

// Price the whole group once, starting at the last intact prompt before it.
// Both costs use the same four-byte token equivalents as the savings.
func (c *cachePlan) rebuildBytes(offset, saved int) (base, guarded int) {
	prefix := c.unchangedPrefix(offset)
	if len(prefix) == 0 || !c.budget.reportsCache || c.budget.prompt <= 0 {
		suffix := max(0, c.cachedEnd-offset-saved)
		if offset < c.lastCold && c.budget.reportsCache {
			return suffix, max(suffix, c.budget.prompt*4-saved)
		}
		return suffix, suffix
	}
	anchor := prefix[len(prefix)-1]
	last := c.boundaries[len(c.boundaries)-1]
	// Only reductions made since the anchor can fall inside this suffix.
	span := last.offset - anchor.offset - (last.saved - anchor.saved)
	base = max(0, span-saved)
	// Use the observed token density if this span is denser than 4 B/token.
	if delta := last.tokens - anchor.tokens; span > 0 && delta > span/4 {
		base = int(math.Ceil(float64(base) * float64(delta) * 4 / float64(span)))
	}
	// A low-density suffix cannot cost more than the entire prior prompt.
	base = min(base, last.tokens*4)
	// Gradually reserve for losing the older prefix as well. These are
	// conservative planning horizons, independent of provider TTLs.
	const recent = 16
	depth := min(recent, max(0, last.seen-anchor.seen-recent))
	remaining := max(0, last.tokens*4-saved)
	// A hit on a rebuilt prompt says nothing about earlier checkpoints.
	// For a fully at-risk prefix, price the remaining prompt directly:
	// the density adjustment above is specific to the suffix.
	if anchor.offset < c.lastCold || depth == recent {
		return base, max(base, remaining)
	}
	reserve := anchor.tokens * 4 * depth / recent
	return base, max(base, min(remaining, base+reserve))
}

func (c *cachePlan) horizon() float64 {
	life := min(maxFutureReads, max(minFutureReads, float64(c.seen)))
	if remaining, ok := c.flow.estimate(c.scope.taskID, c.seen-c.scope.started); ok {
		life = min(maxFutureReads, max(1, remaining))
	}
	if c.budget.window <= 0 || c.budget.used <= 0 {
		return life
	}
	// Apply the integer percentage before subtracting usage. A fused
	// 0.85*window-used can put exactly 32 reads just below the cutoff.
	room := float64(c.budget.window)*handoffPercent/100 - c.budget.used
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

// A long pause plus a provider change makes reusing the old prefix
// unlikely. Fold ready cuts into this request before the new cache warms.
func (c *cachePlan) coldSwitch() bool {
	return c.model.provider != "" && c.nextProvider != "" && c.model.provider != c.nextProvider &&
		c.touched > 0 && c.last-c.touched > longCacheTTL+ttlMargin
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
		c.pending = append(c.pending, historyCut(o, 0))
	}
	slices.SortFunc(c.pending, func(a, b cacheCut) int {
		return cmp.Compare(a.o.offset, b.o.offset)
	})
}

// Only share prefix risk at dispatch, with another verified task in the
// queue and room for at least two short chats before the window fills.
func (c *cachePlan) longWorkflowHandoff(horizon float64) bool {
	return c.seen == c.scope.started && c.flow.remaining[c.scope.taskID] && len(c.flow.remaining) > 1 &&
		c.budget.window > 0 && c.budget.used > 0 && horizon >= 2*minFutureReads
}

// Only bytes already sent in the previous prompt need rebuilding. Its
// assistant response and the newly produced tool results are still uncached.
// Scan candidate suffixes newest first. Saving S bytes for R future reads
// pays for rebuilding B remaining bytes if R*S > B*(rebuild/read - 1), where
// rebuild is the cache-write price, or the input price without billed writes.
// An expired prefix is rebuilt anyway, so every ready cut is free.
func (c *cachePlan) bestSuffix() (int, int) {
	horizon := c.horizon()
	longHandoff := c.longWorkflowHandoff(horizon)
	// Another L2 batch may soon touch the same prefix. Require a standalone
	// rewrite to pay back within one short chat, or before a likely handoff.
	previewHorizon := horizon
	if c.budget.reportsCache {
		previewHorizon = min(horizon, minFutureReads)
		if left := minFutureReads - float64(c.seen-c.scope.started); c.scope.architect && left > 0 {
			previewHorizon = min(previewHorizon, left)
		}
	}
	unit := c.budget.rebuild
	rebuilding := c.expired() || c.coldSwitch()
	best, costBytes := len(c.pending), 0
	benefit, bestReadGain := 0.0, 0.0
	saved, reads, bestReads := 0, 0, 0
	for i := len(c.pending) - 1; i >= 0; i-- {
		cut := c.pending[i]
		if cut.ready > c.seen {
			continue
		}
		saved += len(cut.o.text) - len(cut.short)
		if cut.ready == 0 {
			reads++
		}
		var base, guarded int
		if !rebuilding {
			base, guarded = c.rebuildBytes(cut.o.offset, saved)
		}
		// Reject plans that cannot cover the reserve. Rank survivors by normal
		// cost so a large reserve cannot make even earlier edits look free.
		life := horizon
		if reads == 0 {
			life = previewHorizon
		}
		gain := life*float64(saved) - float64(base)*unit
		guardedGain := life*float64(saved) - float64(guarded)*unit
		if guardedGain <= 0 || gain <= benefit {
			continue
		}
		// Older L3 reads must justify their incremental rebuild. On long
		// handoffs split the additional reserve evenly between those reads
		// and the batch. The full reserve still gates and prices the batch.
		readGain := guardedGain
		if longHandoff {
			readGain = (gain + guardedGain) / 2
		}
		if bestReads > 0 && reads > bestReads && readGain <= bestReadGain {
			continue
		}
		best, benefit, costBytes = i, gain, guarded
		bestReads, bestReadGain = reads, readGain
	}
	return best, costBytes
}

func (c *cachePlan) apply(a *Archive, stats *Projection) int {
	// The completion receipt may be followed by a handoff to a new session.
	if c.waiting || len(c.pending) == 0 {
		return 0
	}
	for {
		best, costBytes := c.bestSuffix()
		if best == len(c.pending) {
			return 0
		}
		// A failed archive must not subsidize other rewrites. Reprice the
		// remaining candidates before changing any messages.
		if !c.archiveReads(a, best) {
			continue
		}
		c.boundaries = c.unchangedPrefix(c.pending[best].o.offset)
		kept := c.pending[:best]
		for _, cut := range c.pending[best:] {
			if cut.ready > c.seen {
				kept = append(kept, cut)
				continue
			}
			stats.shorten(cut.o, cut.short, cut.ready != 0)
		}
		c.pending = kept
		return costBytes
	}
}

func (c *cachePlan) archiveReads(a *Archive, best int) bool {
	for i := len(c.pending) - 1; i >= best; i-- {
		cut := c.pending[i]
		if cut.archive && cut.ready <= c.seen {
			o := cut.o
			if _, ok := a.StoreHistory(o.id, o.tool, o.text); !ok {
				c.pending = slices.Delete(c.pending, i, i+1)
				return false
			}
		}
	}
	return true
}
