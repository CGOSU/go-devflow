package main

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func TestWorkflowHandoffAndSavings(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	base := now.UnixMilli()
	var events []usageEvent
	add := func(file string, ms int, fields string) {
		t.Helper()
		line := fmt.Sprintf(`{"id":"%d","timestamp":%d,%s}`, len(events)+1, base+int64(ms), fields)
		e, ok := parseEntry([]byte(line), file, len(events)+1)
		if !ok {
			t.Fatal(line)
		}
		events = append(events, e)
	}
	const header = `"type":"session","cwd":"/code/Example"`
	const prompt = `"type":"message","message":{"role":"user"}`
	const reply = `"type":"message","message":{"role":"assistant","provider":"p","model":"alias","responseModel":"m","durationMs":1000,"usage":{"input":100,"output":20,"cacheRead":180,"cacheWrite":20,"cost":{"input":1,"cacheRead":0.18,"cacheWrite":0.25,"total":1.83,"totalFromProvider":true}}}`
	const preview = `"type":"message","message":{"role":"toolResult","content":[{"type":"text","text":"[DevFlow 已精简 read · 省≈6.2k tok (-86%) · 28.1 KiB → 4.0 KiB · 归档 df_855]\n..."}]}`
	run := func(start, duration int64) string {
		return fmt.Sprintf(`"type":"custom","customType":"devflow.usage.v1","data":{"startedAt":%d,"durationMs":%d,"l1Saved":6214,"l2Saved":121,"l3Saved":32}`, base+start, duration)
	}
	add("a", 0, header)
	add("a", 100, `"type":"model_change"`)
	add("a", 220, `"type":"message","message":{"role":"system"}`)
	add("a", 230, prompt)
	add("a", 1200, reply)
	add("a", 1500, `"type":"custom","customType":"devflow.workflow.v2","data":{"workflowId":"wf1","status":"running"}`)
	add("a", 1700, preview)
	add("a", 2300, run(200, 2000))
	add("a", 2400, `"type":"custom","customType":"devflow.workflow.transferred.v2","data":"wf1"`)
	add("b", 100000, header)
	add("b", 100000, `"type":"custom","customType":"devflow.workflow.received.v2","data":{"workflowId":"wf1","status":"running"}`)
	add("b", 101100, `"type":"custom","customType":"devflow.workflow.v2","data":{"workflowId":"wf1","status":"completed"}`)
	add("b", 102000, reply)
	add("b", 102100, preview)
	add("b", 103000, run(100000, 3000))
	add("b", 120000, prompt)
	add("b", 122000, reply)
	add("b", 122050, preview)
	for _, group := range []string{"project", "date", "model", "workflow"} {
		s := summarize(events, options{GroupBy: group, Project: "Example", Workflow: "wf1", Model: "m"}, now)
		r := s.Total
		if len(s.Rows) != 1 || r.Sessions != 2 || r.Calls != 2 || r.Tokens != 640 || r.MeasuredRuns != 2 || r.L1Saved != 12428 || r.L2Saved != 242 || r.L3Saved != 64 {
			t.Fatalf("handoff (%s): %+v", group, s)
		}
		if r.CacheHitRate != 0.6 || math.Abs(r.Cost-3.66) > 1e-8 || math.Abs(r.CacheSavings-3.14) > 1e-8 || r.CostSource != "provider" || r.PricedCacheCalls != 2 {
			t.Fatalf("cache and cost: %+v", r)
		}
		if math.Abs(r.ActiveSeconds-5) > 1e-8 || r.ModelWaitSeconds != 2 || r.AvgTPS != 20 {
			t.Fatalf("timing: %+v", r)
		}
	}
	s := summarize(events, options{GroupBy: "workflow"}, now)
	if len(s.Rows) != 2 || s.Total.Calls != 3 || s.Total.L1Saved != 12428+6200 || s.Total.Sessions != 2 || s.Rows[0].Name != "wf1" {
		t.Fatalf("terminal workflow leaked or wrong L1 fallback: %+v", s)
	}
}

func TestUsageSourcesAndCostCoverage(t *testing.T) {
	lines := []string{
		`{"type":"message","message":{"role":"assistant","timestamp":1720000000000,"usage":{"input":40,"output":6,"cacheRead":60,"cost":{"total":2.5,"totalFromProvider":true}}}}`,
		`{"type":"usage","kind":"subagent","timestamp":"2024-07-03T09:46:41Z","provider":"p","model":"x","usage":{"input":10,"cacheRead":90,"cost":{"input":0,"total":1}}}`,
		`{"type":"compaction","timestamp":"2024-07-03T09:46:42Z","usage":{"input":10,"cacheWrite":20,"cost":{"total":4,"input":1,"cacheWrite":3}}}`,
		`{"type":"branch_summary","timestamp":"2024-07-03T09:46:43Z","usage":{"output":11}}`,
		`{"type":"message","timestamp":"2024-07-03T09:46:44Z","message":{"role":"toolResult","usage":{"input":20,"cost":{"total":0,"totalFromProvider":true}}}}`,
	}
	var events []usageEvent
	for n, line := range lines {
		e, ok := parseEntry([]byte(line), "s", n+1)
		if !ok {
			t.Fatal(line)
		}
		events = append(events, e)
	}
	s := summarize(events, options{GroupBy: "model"}, time.Now())
	r := s.Total
	if len(s.Rows) != 3 || r.Calls != 5 || r.Cost != 7.5 || r.CostSource != "mixed" || r.UnpricedCalls != 1 || r.CacheCalls != 3 || r.PricedCacheCalls != 1 || r.CacheSavings != -1 || r.Tokens != 267 || r.CacheHitRate != 0.6 {
		t.Fatalf("usage sources: %+v", s)
	}
	for _, line := range []string{"null", "bad", `{"type":"message","timestamp":"invalid"}`, `{"type":"message","message":{"usage":"x"}}`} {
		if _, ok := parseEntry([]byte(line), "s", 1); ok {
			t.Fatal(line)
		}
	}
}

func TestForkAndLegacySpeed(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	base := now.UnixMilli()
	history := []usageEvent{
		{Kind: "session", ID: "source", TimeMS: base},
		{Kind: "assistant", ID: "one", Model: "p/m", TimeMS: base + 60000, Input: 10, Output: 5, CostSource: "estimated"},
		{Kind: "user", ID: "u", TimeMS: base + 120000},
	}
	line := fmt.Sprintf(`{"type":"custom","customType":"pi-token-speed","timestamp":%d,"data":{"version":1,"provider":"p","model":"m","outputTokens":10,"elapsedMs":1000}}`, base+60000)
	speed, ok := parseEntry([]byte(line), "a", 4)
	if !ok {
		t.Fatal("missing legacy speed")
	}
	history = append(history, speed)
	var all []usageEvent
	for _, file := range []string{"a", "b", "c"} {
		for _, e := range history {
			e.Source = file
			if file == "c" && e.Kind == "session" {
				e.ID = "fork"
				e.TimeMS += 600000
			}
			all = append(all, e)
		}
	}
	all = append(all, usageEvent{Source: "c", Kind: "assistant", ID: "two", TimeMS: base + 660000, Model: "p/m", Input: 20, Output: 10, CostSource: "estimated"},
		usageEvent{Source: "c", Kind: "speed", ID: "speed2", TimeMS: base + 660000, Model: "p/m", Output: 40, DurationMS: 2000})
	r := summarize(all, options{GroupBy: "model"}, now).Total
	if r.Calls != 2 || r.Tokens != 45 || r.Sessions != 2 || r.AvgTPS != 50.0/3 || r.ActiveSeconds != 180 || r.ModelWaitSeconds != 120 || r.SessionSpanSeconds != 180 {
		t.Fatalf("fork prefix counted: %+v", r)
	}
}

func TestDatesAndRepeatedShortIDs(t *testing.T) {
	now := time.Date(2026, 12, 22, 23, 59, 59, 0, time.Local)
	e := usageEvent{Source: "a", Kind: "assistant", ID: "e11ea", TimeMS: now.UnixMilli(), Input: 10, CostSource: "estimated"}
	next := e
	next.TimeMS += 2000
	next.Input = 13
	entries := []usageEvent{e, next}
	s := summarize(entries, options{GroupBy: "date"}, now)
	if len(s.Rows) != 2 || s.Rows[0].Input != 10 || s.Rows[1].Input != 13 || s.Total.Sessions != 1 || s.Total.ActiveSeconds != 0 {
		t.Fatalf("dates: %+v", s)
	}
	s = summarize(entries, options{GroupBy: "date", Start: "2026-12-23", End: "2026-12-23"}, now)
	if len(s.Rows) != 1 || s.Total.Input != 13 {
		t.Fatalf("date filter: %+v", s)
	}
}

func TestRunExcludesSetupAndDispatchGaps(t *testing.T) {
	events := []usageEvent{
		{Kind: "session", TimeMS: 1000},
		{Kind: "model_change", TimeMS: 1001},
		{Kind: "system", TimeMS: 1022},
		{Kind: "user", TimeMS: 1023},
		{Kind: "assistant", TimeMS: 1050, Model: "p/m", CostSource: "estimated"},
		{Kind: "run", TimeMS: 1050, StartedAt: 1022, DurationMS: 28},
		{Kind: "custom", TimeMS: 1051},
		{Kind: "workflow", TimeMS: 1052, Workflow: "wf", Status: "running"},
		{Kind: "system", TimeMS: 1053},
		{Kind: "custom_message", TimeMS: 1054},
		{Kind: "assistant", TimeMS: 1063, Model: "p/m", CostSource: "estimated"},
		{Kind: "run", TimeMS: 1064, StartedAt: 1054, DurationMS: 9},
	}
	if r := summarize(events, options{GroupBy: "model"}, time.Now()).Total; r.ActiveSeconds != 0.037 || r.MeasuredRuns != 2 {
		t.Fatalf("setup leaked into measured time: %+v", r)
	}
}
