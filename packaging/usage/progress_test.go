package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveSavingsAndSettlement(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PIG_CODING_AGENT_SESSION_DIR", dir)
	t.Setenv("PI_USAGE_DB", filepath.Join(dir, "usage.json"))
	path := filepath.Join(dir, "live.jsonl")
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var log string
	read := func(lines string) summary {
		t.Helper()
		log += lines
		writeFixture(t, path, log)
		var out bytes.Buffer
		if err := run([]string{"all", "--json", "--workflow", "w"}, now, &out); err != nil {
			t.Fatal(err)
		}
		var s summary
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := read(`{"type":"custom","customType":"devflow.workflow.v2","timestamp":1000,"data":{"workflowID":"w","status":"running"}}
{"type":"message","timestamp":1100,"message":{"role":"toolResult","content":[{"type":"text","text":"[DevFlow 已精简 read · 省≈1.2k tok (-75%) · 细节 · 归档 df_abc]"}]}}
{"type":"custom","customType":"devflow.usage.progress.v1","timestamp":1800,"data":{"runId":11,"startedAt":1000,"seq":1,"l2Saved":12,"l3Saved":0}}
{"type":"message","timestamp":2100,"message":{"role":"assistant","provider":"p","model":"one","usage":{"input":10,"cacheRead":90,"output":5,"cost":{"total":1}}}}
`)
	if r := s.Total; r.PendingRuns != 1 || r.MeasuredRuns != 0 || r.L1Saved != 1200 || r.L2Saved != 12 ||
		r.L3Saved != 0 || r.ModelWaitSeconds != 1 || r.ActiveSeconds != 1.1 || r.SessionSpanSeconds != 1.1 {
		t.Fatalf("first snapshot: %+v", r)
	}
	for _, report := range []string{formatReport(s, 100, false, true), billSVG(s, now)} {
		if !strings.Contains(report, "1 轮未结算") || !strings.Contains(strings.Join(strings.Fields(report), " "), "L2 12") {
			t.Fatalf("live savings missing: %s", report)
		}
	}
	// A lost second snapshot must not lose any savings. The latest
	// snapshot belongs to the following reply, even after a model switch.
	s = read(`{"type":"custom","customType":"devflow.usage.progress.v1","timestamp":3100,"data":{"runId":11,"startedAt":1000,"seq":3,"l2Saved":44,"l3Saved":9}}
{"type":"message","timestamp":3200,"message":{"role":"assistant","provider":"p","model":"two","usage":{"input":10,"cacheRead":90,"output":6,"cost":{"total":2}}}}
`)
	if r := s.Total; r.PendingRuns != 1 || r.MeasuredRuns != 0 || r.L2Saved != 44 || r.L3Saved != 9 ||
		r.Calls != 2 || r.Tokens != 211 || r.Cost != 3 || r.CacheHitRate != 0.9 || r.ModelWaitSeconds != 1 ||
		len(s.Rows) != 2 || s.Rows[0].Name != "p/two" || s.Rows[0].L3Saved != 9 || s.Rows[1].L2Saved != 0 {
		t.Fatalf("in flight: %+v", s)
	}
	s = read(`{"type":"custom","customType":"devflow.usage.v1","timestamp":3300,"data":{"runId":11,"startedAt":1000,"durationMs":2200,"l1Saved":1234,"l2Saved":48,"l3Saved":10}}
`)
	if r := s.Total; r.PendingRuns != 0 || r.MeasuredRuns != 1 || r.L1Saved != 1234 || r.L2Saved != 48 ||
		r.L3Saved != 10 || r.ActiveSeconds != 2.2 || r.Calls != 2 || r.Tokens != 211 || r.Cost != 3 || r.CacheHitRate != 0.9 {
		t.Fatalf("settled: %+v", r)
	}
}

func TestProgressAcrossForksAndInterruptedRuns(t *testing.T) {
	events := []usageEvent{
		{Source: "fork", Kind: "progress", RunID: 11, StartedAt: 1000, TimeMS: 1500, Seq: 1, L2Saved: 50},
		{Source: "origin", Kind: "progress", RunID: 11, StartedAt: 1000, TimeMS: 1500, Seq: 1, L2Saved: 50},
		{Source: "origin", Kind: "run", RunID: 11, StartedAt: 1000, TimeMS: 1800, L2Saved: 100},
		{Source: "other", Kind: "progress", RunID: 12, StartedAt: 1000, TimeMS: 1500, Seq: 2, L3Saved: 75},
		{Source: "other", Kind: "progress", RunID: 12, StartedAt: 1000, TimeMS: 1501, Seq: 1, L3Saved: 30},
		{Source: "other", Kind: "run", StartedAt: 2000, TimeMS: 3000, L2Saved: 5},
	}
	r := summarize(events, options{}, time.Now()).Total
	if r.MeasuredRuns != 2 || r.PendingRuns != 1 || r.L2Saved != 105 || r.L3Saved != 75 || r.Sessions != 2 {
		t.Fatalf("stale or duplicated savings: %+v", r)
	}
}
