package sol

import (
	"strings"
	"testing"
)

func TestCacheBudgetRebuildRate(t *testing.T) {
	usage := func(write float64, long any) message {
		u := message{"input": 100, "cacheRead": 1000, "cacheWrite": 100,
			"cost": message{"input": 100.0, "cacheRead": 100.0, "cacheWrite": write * 100}}
		if long != nil {
			u["cacheWrite1h"] = long
		}
		return u
	}
	for _, tc := range []struct {
		name    string
		policy  cachePolicy
		usage   message
		rebuild float64
		ttl     float64
	}{
		{"short anthropic write", cachePolicy{}, usage(1.25, 0), 11.5, shortCacheTTL},
		{"long anthropic write", cachePolicy{}, usage(2, 100), 19, longCacheTTL},
		{"cheaper write keeps the input rate", cachePolicy{}, usage(.5, nil), 9, 0},
		{"no billed writes", cachePolicy{}, message{"input": 100, "cacheRead": 1000, "cost": message{"input": 100.0, "cacheRead": 100.0}}, 9, 0},
		{"configured write price", cachePolicy{ratio: 10, write: 12.5}, message{"cacheWrite": 10}, 11.5, 0},
		{"nothing written hides retention", cachePolicy{ratio: 10, write: 12.5}, message{"cacheWrite1h": 0}, 9, longCacheTTL},
		{"missing prices", cachePolicy{}, message{}, 19, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.policy.budget(message{"usage": tc.usage})
			if diff := got.rebuild - tc.rebuild; diff > 1e-9 || diff < -1e-9 || got.ttl != tc.ttl {
				t.Fatalf("got %+v, want rebuild %v ttl %v", got, tc.rebuild, tc.ttl)
			}
		})
	}
}

func TestBestSuffixWritePremium(t *testing.T) {
	// 16 future reads of 1000 saved bytes against a 1600-byte rebuild:
	// worth it at the input rate (9x) but not at the 1h write rate (19x).
	plan := func(rebuild float64) *cachePlan {
		return &cachePlan{
			pending:   []cacheCut{{o: observation{text: strings.Repeat("x", 1100), offset: 0}, short: strings.Repeat("y", 100)}},
			cachedEnd: 2600, seen: 1, budget: cacheBudget{rebuild: rebuild},
		}
	}
	if best, _ := plan(9).bestSuffix(); best != 0 {
		t.Fatal("input-rate rebuild should pay off")
	}
	if best, _ := plan(19).bestSuffix(); best != 1 {
		t.Fatal("write premium must protect the prefix")
	}
	expired := plan(19)
	expired.budget.ttl, expired.touched, expired.last = shortCacheTTL, 1, 1+shortCacheTTL+ttlMargin+1
	if best, _ := expired.bestSuffix(); best != 0 {
		t.Fatal("an expired prefix is rebuilt anyway")
	}
	expiredAtCeiling := plan(19)
	expiredAtCeiling.budget.window, expiredAtCeiling.budget.used = 200000, 180000
	expiredAtCeiling.budget.ttl, expiredAtCeiling.touched, expiredAtCeiling.last = shortCacheTTL, 1, 1+shortCacheTTL+ttlMargin+1
	if best, _ := expiredAtCeiling.bestSuffix(); best != 0 {
		t.Fatal("an expired prefix at handoff ceiling must still allow free rewrite")
	}
}

func TestCacheHorizonCalibration(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan cachePlan
		min  float64
		max  float64
	}{
		{"short chat stays conservative", cachePlan{seen: 5, budget: cacheBudget{window: 272000, used: 30000}, firstUsed: 20000, firstSeen: 1}, 16, 16},
		{"established session ramps up", cachePlan{seen: 45, budget: cacheBudget{window: 272000, used: 80000}, firstUsed: 20000, firstSeen: 1}, 45, 45},
		{"caps at max horizon on huge windows", cachePlan{seen: 120, budget: cacheBudget{window: 1000000, used: 180000}, firstUsed: 20000, firstSeen: 1}, 64, 64},
		{"headroom caps near 85% handoff", cachePlan{seen: 80, budget: cacheBudget{window: 272000, used: 215000}, firstUsed: 20000, firstSeen: 1}, 5, 8},
		{"at or above 85% floors to 1 read", cachePlan{seen: 80, budget: cacheBudget{window: 272000, used: 235000}, firstUsed: 20000, firstSeen: 1}, 1, 1},
		{"unknown window uses survival curve", cachePlan{seen: 40}, 40, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.plan.horizon()
			if got < tc.min || got > tc.max {
				t.Fatalf("horizon = %.2f, want in [%.2f, %.2f]", got, tc.min, tc.max)
			}
		})
	}
}

func TestExpiredPrefixAllowsFreeRewrite(t *testing.T) {
	const minute = 60 * 1000
	for _, tc := range []struct {
		name string
		idle float64
		long int
		want int
	}{
		{"warm short cache", 4 * minute, 0, 0},
		{"expired short cache", 6 * minute, 0, 1},
		{"long retention still warm", 6 * minute, 100, 0},
		{"long retention expired", 62 * minute, 100, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Archive
			a.RememberModel("p", "test", 0, 10, 1, 12.5)
			preview := mustReadPreview(t, &a, "x")
			history := exchange("big", "read", preview, nil)
			history = append(history, exchange("suffix", "bash", strings.Repeat("x", 5000), nil)...)
			last := exchange("new", "bash", strings.Repeat("new", 4000), nil)
			reply, result := last[0].(message), last[1].(message)
			reply["provider"], reply["model"], reply["timestamp"] = "p", "test", 1000.0
			reply["usage"] = message{"input": 1, "cacheRead": 6000, "cacheWrite": 100, "cacheWrite1h": tc.long}
			result["timestamp"] = 1000 + tc.idle
			history = append(history, last...)
			if got := projectCopy(&a, history); got.Previews != tc.want {
				t.Fatalf("got %+v, want %d previews", got, tc.want)
			}
			// Replaying with a later reply must reproduce the decision.
			next := message{"role": "assistant", "stopReason": "stop", "provider": "p", "model": "test", "timestamp": 2000 + tc.idle}
			if got := projectCopy(&a, append(history, next)); got.Previews != tc.want {
				t.Fatalf("replay changed the cut: %+v", got)
			}
		})
	}
}

// Anonymous aggregates from a session replay. Keep the original decisions
// fixed so the observations and both estimates describe the same edits.
// The reported misses are PiG's prompt-overlap metric, not a provider bill.
func TestRebuildReplay(t *testing.T) {
	var oldError, newError int
	for _, r := range []struct {
		seen, age, anchor, prompt int
		spanBytes, savedBytes     int
		oldTokens, missedTokens   int
		keep                      bool
	}{
		{6, 3, 7532, 11058, 12873, 8303, 1063, 2012, true},
		{19, 4, 15744, 20370, 17304, 10970, 1553, 3237, true},
		{32, 17, 15744, 59667, 171436, 129501, 9955, 13292, true},
		{35, 2, 29033, 30570, 5590, 3108, 499, 1120, true},
		{71, 33, 32336, 75280, 181098, 85732, 23708, 51971, true},
		{76, 2, 63625, 70335, 26395, 3331, 1676, 6713, false},
		{79, 2, 73466, 77077, 14150, 2863, 1725, 3560, false},
		{115, 2, 130367, 132172, 7021, 2993, 815, 1808, true},
		{119, 2, 140488, 142707, 8619, 2862, 1252, 2222, true},
	} {
		plan := cachePlan{
			seen: r.seen, cachedEnd: r.spanBytes,
			budget: cacheBudget{prompt: r.prompt, reportsCache: true, rebuild: 24},
			boundaries: []promptBoundary{
				{seen: r.seen - r.age, tokens: r.anchor},
				{seen: r.seen, tokens: r.prompt, offset: r.spanBytes},
			},
			pending: []cacheCut{{o: observation{text: strings.Repeat("x", r.savedBytes)}}},
		}
		_, guarded := plan.rebuildBytes(0, r.savedBytes)
		predicted := (guarded + 3) / 4
		best, cost := plan.bestSuffix()
		if (best == 0) != r.keep || (r.keep && cost != guarded) {
			t.Errorf("after %d replies: best=%d, cost=%d, expected keep=%t budget=%d", r.seen, best, cost, r.keep, guarded)
		}
		oldError += max(r.oldTokens-r.missedTokens, r.missedTokens-r.oldTokens)
		newError += max(predicted-r.missedTokens, r.missedTokens-predicted)
	}
	t.Logf("total absolute difference vs PiG, original %d tokens, guarded %d tokens", oldError, newError)
	if newError >= oldError {
		t.Errorf("rebuild budget has not improved on the byte estimate")
	}
}

func TestRebuildReserveProtectsDeepEdits(t *testing.T) {
	// The same 8k reduction readily pays for a 2k suffix. If the 60k
	// prefix is too old to rely on, even 64 reads may not pay for it.
	c := cachePlan{
		seen: 70, cachedEnd: 40000,
		budget:     cacheBudget{prompt: 70000, reportsCache: true, rebuild: 24},
		boundaries: []promptBoundary{{seen: 54, tokens: 60000}, {offset: 40000, seen: 70, tokens: 70000}},
		pending:    []cacheCut{{o: observation{offset: 100, text: strings.Repeat("x", 32100)}, short: strings.Repeat("s", 100)}},
	}
	if best, cost := c.bestSuffix(); best != 0 || cost != 8000 {
		t.Fatalf("recent read should pay only for the suffix: %d, %d", best, cost)
	}
	c.boundaries[0].seen = 46
	if base, guarded := c.rebuildBytes(100, 32000); base != 8000 || guarded != 128000 {
		t.Fatalf("expected half the prefix reserved, got %d and %d bytes", base, guarded)
	}
	c.boundaries[0].seen = 38
	if best, _ := c.bestSuffix(); best != 1 {
		t.Fatal("deep rewrite ignored the prefix reserve")
	}
	c.budget.ttl, c.touched, c.last = shortCacheTTL, 1, 2+shortCacheTTL+ttlMargin
	if best, cost := c.bestSuffix(); best != 0 || cost != 0 {
		t.Fatalf("expired prefix should be free to rebuild: %d, %d", best, cost)
	}
}

func TestRebuildTracksOnlyIntactBoundaries(t *testing.T) {
	var c cachePlan
	key := modelKey{"provider", "model"}
	c.recordPrompt(100, 0, key, cacheBudget{prompt: 1000, reportsCache: true})
	c.recordPrompt(2000, 0, key, cacheBudget{prompt: 1500, reportsCache: true})
	c.recordPrompt(4000, 0, key, cacheBudget{prompt: 2000, reportsCache: true})
	c.pending = []cacheCut{{
		o:     observation{offset: 300, text: strings.Repeat("x", 1300), message: message{}},
		short: "receipt", ready: 1,
	}}
	c.seen = 2
	var stats Projection
	c.apply(&Archive{}, &stats)
	if stats.SavedBytes == 0 || len(c.boundaries) != 1 {
		t.Fatalf("rewrite left stale prompt boundaries: %+v", c.boundaries)
	}
	// The old reduction lies after the surviving boundary and must not be
	// charged again. A new edit at 2500 cannot reuse the old 2000 boundary.
	c.recordPrompt(6100+stats.SavedBytes, stats.SavedBytes, key, cacheBudget{prompt: 2500, reportsCache: true})
	if base, _ := c.rebuildBytes(2500, 1000); base != 5000 {
		t.Fatalf("expected 6000 projected bytes less 1000 newly saved, got %d", base)
	}
	c.recordPrompt(9000, stats.SavedBytes, modelKey{"other", "model"}, cacheBudget{prompt: 500, reportsCache: true})
	if base, risk := c.rebuildBytes(2500, 1000); base != 5500 || risk != base {
		t.Fatal("must use the byte estimate across model boundaries")
	}
	c.recordPrompt(20000, stats.SavedBytes, modelKey{"other", "model"}, cacheBudget{prompt: 600, reportsCache: true})
	if _, risk := c.rebuildBytes(9100, 1000); risk > 600*4 {
		t.Fatal("rebuild exceeded the entire low-density prompt")
	}
}

func TestColdRequestKeepsSameModelBoundary(t *testing.T) {
	key := modelKey{"p", "model"}
	for _, tc := range []struct {
		name         string
		model        modelKey
		prompt, want int
	}{
		{"same model", key, 2000, 3000},
		{"other model", modelKey{"p", "other"}, 2000, 500},
		{"other provider", modelKey{"other", "model"}, 2000, 500},
		{"missing usage", key, 0, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c cachePlan
			c.recordPrompt(100, 0, key, cacheBudget{prompt: 1000, reportsCache: true})
			c.recordPrompt(4100, 0, tc.model, cacheBudget{prompt: tc.prompt})
			// Changing the last result in a parallel batch can invalidate
			// the entire batch even if the last request missed the cache.
			if base, _ := c.rebuildBytes(2600, 1000); base != tc.want {
				t.Fatalf("rebuild = %d, want %d", base, tc.want)
			}
		})
	}
}

func TestRebuildAcrossFullMiss(t *testing.T) {
	key := modelKey{"p", "model"}
	for _, tc := range []struct {
		name  string
		usage message
		want  int
	}{
		{"cold input", message{"input": 11000, "cacheRead": 0}, 42000},
		{"cold write", message{"input": 3, "cacheRead": 0, "cacheWrite": 10997}, 42000},
		{"partial hit", message{"input": 1000, "cacheRead": 10000}, 2000},
		{"missing cache read", message{"input": 11000}, 2000},
		{"invalid cache read", message{"input": 11000, "cacheRead": "unknown"}, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c cachePlan
			c.recordPrompt(100, 0, key, cacheBudget{prompt: 10000, reportsCache: true})
			c.recordPrompt(4100, 0, key, cachePolicy{}.budget(message{"usage": tc.usage}))
			if base, guarded := c.rebuildBytes(200, 2000); base != 2000 || guarded != tc.want {
				t.Fatalf("before miss: base=%d guarded=%d want=%d", base, guarded, tc.want)
			}
			if _, guarded := c.rebuildBytes(50, 2050); guarded != max(2000, tc.want-50) {
				t.Fatalf("unexpected reserve before the first boundary: %d", guarded)
			}
			c.recordPrompt(8100, 0, key, cacheBudget{prompt: 12000, reportsCache: true})
			if _, guarded := c.rebuildBytes(200, 2000); guarded != tc.want+4000 {
				t.Fatal("a later hit should not restore an older boundary")
			}
			if _, guarded := c.rebuildBytes(4200, 2000); guarded != 2000 {
				t.Fatal("the rebuilt boundary itself should be reusable")
			}
		})
	}
}

func TestDeepReserveCoversDensePrompt(t *testing.T) {
	// The suffix is denser than 4 B/token. Pricing only the shortened
	// suffix plus the original anchor would understate a full miss.
	c := cachePlan{
		budget:     cacheBudget{prompt: 20000, reportsCache: true},
		boundaries: []promptBoundary{{seen: 2, tokens: 10000}, {seen: 34, tokens: 20000, offset: 20000}},
	}
	if base, guarded := c.rebuildBytes(100, 12000); base != 16000 || guarded != 68000 {
		t.Fatalf("base=%d guarded=%d", base, guarded)
	}
}

func TestStandaloneHistoryPayback(t *testing.T) {
	c := cachePlan{
		seen: 64, cachedEnd: 3000,
		budget:  cacheBudget{reportsCache: true, rebuild: 10},
		pending: []cacheCut{{ready: 32, o: observation{text: strings.Repeat("x", 1000)}}},
	}
	// A single rewrite needs 20 reads to pay back. A long session alone
	// should not justify it, but a second result can share the rebuild.
	if best, _ := c.bestSuffix(); best != 1 {
		t.Fatal("slow standalone L2 rewrite")
	}
	c.pending = append(c.pending, cacheCut{ready: 64, o: observation{offset: 1000, text: strings.Repeat("y", 1000)}})
	if best, cost := c.bestSuffix(); best != 0 || cost != 1000 {
		t.Fatalf("expected both results in one rewrite, got %d at %d bytes", best, cost)
	}
	c.pending = c.pending[:1]
	c.pending[0].ready = 0
	if best, _ := c.bestSuffix(); best != 0 {
		t.Fatal("workflow handoff lost its longer horizon")
	}
}

func TestPlanningPreviewPayback(t *testing.T) {
	c := cachePlan{
		scope: readScope{architect: true, started: 20}, seen: 32, cachedEnd: 2000,
		budget:  cacheBudget{reportsCache: true, rebuild: 12},
		pending: []cacheCut{{ready: 30, o: observation{text: strings.Repeat("x", 1000)}}},
	}
	// The standalone preview needs 12 reads. Only four are expected
	// before handoff, so keep the option to share the next rebuild.
	if best, _ := c.bestSuffix(); best != 1 {
		t.Fatal("premature L2 rewrite during planning")
	}
	c.cachedEnd = 1100
	if best, _ := c.bestSuffix(); best != 0 {
		t.Fatal("fast payback should still allow a separate preview")
	}
	c.cachedEnd = 2000
	c.seen = 36
	if best, _ := c.bestSuffix(); best != 0 {
		t.Fatal("long planning session starved an eligible preview")
	}
}

func TestOlderReadsMustCoverAdditionalReserve(t *testing.T) {
	c := cachePlan{
		seen: 64, cachedEnd: 14000,
		budget: cacheBudget{reportsCache: true, prompt: 13500, rebuild: 24},
		boundaries: []promptBoundary{
			{seen: 44, tokens: 10000},
			{seen: 60, tokens: 11000, offset: 4000},
			{seen: 64, tokens: 13500, offset: 14000},
		},
		pending: []cacheCut{
			{o: observation{text: strings.Repeat("a", 2500), offset: 100}},
			{o: observation{text: strings.Repeat("b", 8000), offset: 4100}},
		},
	}
	// Both together pay for the entire rebuild, but the older 2500 bytes
	// alone cannot justify risking another quarter of the old prefix.
	if best, cost := c.bestSuffix(); best != 1 || cost != 2000 {
		t.Fatalf("expected only the recent read, got %d at %d bytes", best, cost)
	}
	c.boundaries[0].seen = 48
	if best, cost := c.bestSuffix(); best != 0 || cost != 3500 {
		t.Fatalf("a recoverable prefix should allow both reads: %d, %d", best, cost)
	}

	// Even at a long handoff, the older group must cover half the extra
	// reserve. Moving its anchor one turn further back exceeds that limit.
	c.scope = readScope{taskID: "A", started: c.seen}
	c.flow = workflowHorizon{remaining: map[string]bool{"A": true, "B": true}, replies: 48, samples: 1}
	c.budget.window, c.budget.used = 200000, 13500
	c.boundaries[0].seen = 44
	if best, cost := c.bestSuffix(); best != 0 || cost != 13500 {
		t.Fatalf("expected both reads with the full reserve: %d, %d", best, cost)
	}
	c.boundaries[0].seen = 43
	if best, cost := c.bestSuffix(); best != 1 || cost != 2000 {
		t.Fatalf("older reads ignored their share of the reserve: %d, %d", best, cost)
	}
	// Half the incremental reserve would still be affordable, but the
	// full batch costs 31000*24 units against 10500*64 saved.
	c.boundaries[0].seen, c.boundaries[1].seen = 37, 41
	if best, cost := c.bestSuffix(); best != 1 || cost != 21250 {
		t.Fatalf("entire batch must clear the full reserve: %d, %d", best, cost)
	}
}

func TestLongWorkflowReadReplay(t *testing.T) {
	// Two groups from the first dispatch of a three-task workflow. Offsets
	// exclude bytes already removed before this handoff. Extending the
	// recent group saves another 11231 bytes over an estimated 48 reads.
	c := cachePlan{
		seen: 27, cachedEnd: 106863,
		scope:  readScope{taskID: "T1", started: 27},
		budget: cacheBudget{reportsCache: true, prompt: 34149, used: 34268, window: 272000, rebuild: 19},
		boundaries: []promptBoundary{
			{seen: 2, tokens: 4838},
			{seen: 11, tokens: 13633, offset: 29650},
			{seen: 27, tokens: 34149, offset: 106863},
		},
		pending: []cacheCut{
			{o: observation{text: strings.Repeat("a", 11231), offset: 100}},
			{o: observation{text: strings.Repeat("b", 59115), offset: 29750}},
		},
	}
	c.flow.close(message{"action": "plan", "tasks": []any{message{}, message{}, message{}}}, "", 0)
	if best, cost := c.bestSuffix(); best != 0 || cost != 50950 {
		t.Fatalf("expected earlier group and full forecast: %d, %d", best, cost)
	}
	for _, tc := range []struct {
		name   string
		change func(*cachePlan)
	}{
		{"already running", func(p *cachePlan) { p.scope.started-- }},
		{"unknown window", func(p *cachePlan) { p.budget.window = 0 }},
		{"missing usage", func(p *cachePlan) { p.budget.used = 0 }},
		{"final task", func(p *cachePlan) {
			p.flow = workflowHorizon{remaining: map[string]bool{"T1": true}, replies: 80, samples: 1}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := c
			tc.change(&plan)
			if best, cost := plan.bestSuffix(); best != 1 || cost != 19236 {
				t.Fatalf("expected recent group only: %d, %d", best, cost)
			}
		})
	}
}

func TestWorkflowHorizonRespectsWindowAndTaskEnd(t *testing.T) {
	c := cachePlan{seen: 80, scope: readScope{taskID: "A", started: 80}}
	c.flow.close(message{"action": "plan", "tasks": []any{message{"id": "A"}}}, "", 0)
	if got := c.horizon(); got != 16 {
		t.Fatalf("expected a single task, got %g", got)
	}
	c.seen += 20
	if got := c.horizon(); got != 1 {
		t.Fatalf("overrunning the final task should protect the prefix, got %g", got)
	}
	c.flow.close(message{"action": "plan", "tasks": []any{message{"id": "A"}, message{}, message{}, message{}, message{}}}, "", 0)
	c.scope.started = c.seen
	if got := c.horizon(); got != 64 {
		t.Fatalf("a long queue exceeded the horizon limit: %g", got)
	}
	c.budget.window, c.budget.used = 200000, 122000
	c.firstUsed, c.firstSeen = c.budget.used, c.seen
	if !c.longWorkflowHandoff(c.horizon()) {
		t.Fatalf("expected to share the reserve at 32 reads, got %g", c.horizon())
	}
	c.scope.taskID = "unknown"
	if c.longWorkflowHandoff(c.horizon()) {
		t.Fatal("unverified dispatch shared the reserve")
	}
	c.scope.taskID = "A"
	c.budget.used++
	if c.longWorkflowHandoff(c.horizon()) {
		t.Fatal("a long queue cannot override less than 32 reads of window headroom")
	}
	c.budget.window, c.budget.used = 100000, 84900
	if got := c.horizon(); got != 1 {
		t.Fatalf("queue must not override window pressure, got %g", got)
	}
}
