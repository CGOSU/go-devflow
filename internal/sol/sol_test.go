package sol

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestObservationEligibilityAndCost(t *testing.T) {
	c := Defaults()
	c.Excluded = []string{"keep"}
	for _, name := range []string{"codemode", "architect_codemode", "docs_codemode", "obs_recall", "keep"} {
		if c.Eligible(name) {
			t.Fatal(name)
		}
	}
	block := map[string]any{"type": "text", "text": strings.Repeat("x", Threshold)}
	m := map[string]any{"role": "toolResult", "toolName": "read", "content": []any{block}}
	if c.Observation(m) != "" {
		t.Fatal("threshold")
	}
	block["text"] = strings.Repeat("x", Threshold+1)
	if c.Observation(m) != block["text"] {
		t.Fatal("missing eligible observation")
	}
	m["isError"] = true
	if c.Observation(m) != "" {
		t.Fatal("packed failure")
	}
	delete(m, "isError")
	m["content"] = []any{block, map[string]any{"type": "image"}}
	if c.Observation(m) != "" {
		t.Fatal("packed mixed content")
	}
	m["content"] = []any{block, map[string]any{"type": "text", "text": ReceiptPrefix}}
	if c.Observation(m) != "" {
		t.Fatal("packed receipt")
	}
	if c.PackWorthwhile(4000, 150, 1000, 1) || !c.PackWorthwhile(4000, 150, 1000, 5) {
		t.Fatal("suffix rewrite cost")
	}
	zero := 0.0
	c.Ratio = &zero
	if !c.PackWorthwhile(4000, 150, 1000, 1) {
		t.Fatal("explicit zero was ignored")
	}
}

func TestUTF8PagesAndBoundHandles(t *testing.T) {
	text := strings.Repeat("档案🗂", 5000)
	id := Handle("one", "a", text)
	if id == Handle("two", "a", text) || id == Handle("one", "b", text) || id == Handle("one", "a", text+"x") {
		t.Fatal("unbound handle")
	}
	var got strings.Builder
	for offset := 0; offset < len(text); {
		page, next, err := Page(text, offset)
		if err != nil || !utf8.ValidString(page) || next <= offset || len(page) > PageBytes {
			t.Fatal(next, err)
		}
		got.WriteString(page)
		offset = next
	}
	if got.String() != text || !utf8.ValidString(Placeholder(id, text)) {
		t.Fatal("corrupt text")
	}
	for _, bad := range []int{-1, 1, len(text)} {
		if _, _, err := Page(text, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestBudget(t *testing.T) {
	b := Budget{}
	b.Observe(30000, 1)
	if b.Decision(64000, 4000, 28000, 12, 12.5) != "" {
		t.Fatal("no warmup")
	}
	b.Observe(32000, 1)
	if b.Decision(64000, 4000, 28000, 1, 12.5) != "" || b.Decision(64000, 4000, 28000, 5, 12.5) != "economic" {
		t.Fatal("bad break-even")
	}
	if b.Decision(64000, 4000, 28000, 0, 1) != "" || b.Decision(38000, 4000, 28000, 0, 1) != "pressure" {
		t.Fatal("follow-up must retain pressure protection without speculative compaction")
	}
	b.Debt = 100000
	if b.Decision(64000, 4000, 28000, 5, 12.5) != "" || b.Decision(38000, 4000, 28000, 1, 12.5) != "pressure" {
		t.Fatal("debt or pressure ignored")
	}
	b.Compacted(5000, 12.5)
	debt := b.Debt
	b.Observe(6000, 1)
	if b.Debt >= debt || b.Growth != 0 || b.Since != 1 || b.Decision(64000, 4000, 5000, 200, 12.5) != "" {
		t.Fatal("cooldown", b)
	}
}

func TestReducerQuotesOnlyOfferedLines(t *testing.T) {
	source := strings.Repeat("normal\n", 3000) + strings.Repeat("FAIL example\n", 500)
	for _, test := range []struct{ command, source string }{
		{"cat output", source}, {"go test", source + "password=secret"}, {"go test", strings.Repeat("normal\n", 3000)}, {"go test", "short"},
	} {
		if got, _ := Reduce(test.command, test.source, true, func(string) string { t.Fatal("unexpected model"); return "" }); got != "" {
			t.Fatal("unsafe reduction")
		}
	}
	for _, bogus := range []string{"bad json", "[2]", "[3500]", "[]"} {
		if got, _ := Reduce("go test", source, true, func(string) string { return bogus }); got != "" {
			t.Fatal("accepted unverified selection", bogus)
		}
	}
	quotes, mode := Reduce("go test", source, true, func(excerpt string) string {
		if len(excerpt) > 4096 || strings.Contains(excerpt, "normal") {
			t.Fatal("unbounded or unrelated input")
		}
		return "[3012]"
	})
	if mode != "model" || quotes != "L3001 FAIL example\nL3012 FAIL example\nL3500 FAIL example\n" {
		t.Fatal(mode, quotes)
	}
}

func TestInvalidSettings(t *testing.T) {
	neg := -1.0
	for _, c := range []Config{{Ratio: &neg}, {ReducerModel: "bare"}, {Excluded: []string{" "}}} {
		if c.Validate() == nil {
			t.Fatal(c)
		}
	}
}
