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
	if plan(9).bestSuffix() != 0 {
		t.Fatal("input-rate rebuild should pay off")
	}
	if plan(19).bestSuffix() != 1 {
		t.Fatal("write premium must protect the prefix")
	}
	expired := plan(19)
	expired.budget.ttl, expired.touched, expired.last = shortCacheTTL, 1, 1+shortCacheTTL+ttlMargin+1
	if expired.bestSuffix() != 0 {
		t.Fatal("an expired prefix is rebuilt anyway")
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
			preview, _, _, _ := a.Store("read", strings.Repeat("x", 9000), false)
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
