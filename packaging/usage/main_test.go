package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCommandUsesPiGAndPreservesLegacyFiles(t *testing.T) {
	root := t.TempDir()
	for _, k := range []string{"PIG_CODING_AGENT_DIR", "PIG_CODING_AGENT_SESSION_DIR", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "PI_USAGE_DB", "XDG_CONFIG_HOME", "PIG_HOME"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", root)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	log := filepath.Join(root, ".pig", "agent", "sessions", "proj", "a.jsonl")
	legacy := filepath.Join(root, ".pi", "agent", "pi-usage.duckdb")
	writeFixture(t, log, usageLine(7))
	writeFixture(t, legacy, "existing database")
	var out bytes.Buffer
	if err := run([]string{"all", "--json", "--update"}, now, &out); err != nil {
		t.Fatal(err)
	}
	var result summary
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Total.Input != 7 || result.Total.Sessions != 1 {
		t.Fatalf("live: %s, %v", out.String(), err)
	}
	cache := filepath.Join(root, ".pig", "agent", "pi-usage.json")
	if _, err := os.Stat(cache); err != nil {
		t.Fatal(err)
	}
	svg := filepath.Join(root, "bill.svg")
	if err := run([]string{"all", "--output", svg}, now, &out); err != nil {
		t.Fatal(err)
	}
	bill, err := os.ReadFile(svg)
	if err != nil || !bytes.Contains(bill, []byte("<svg")) {
		t.Fatalf("svg: %v", err)
	}
	link := filepath.Join(root, "link.svg")
	if err := os.Symlink(log, link); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--db", legacy}, {"--output", svg, "--db", svg}, {"--output", link}} {
		if err := run(args, now, &out); err == nil {
			t.Fatalf("accepted unsafe target: %v", args)
		}
	}
	for path, want := range map[string]string{legacy: "existing database", log: usageLine(7), svg: string(bill)} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("changed %s: %v", path, err)
		}
	}
}

func TestSessionOverrides(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", "/pig")
	t.Setenv("PI_CODING_AGENT_DIR", "/old")
	t.Setenv("PIG_CODING_AGENT_SESSION_DIR", "/pig-sessions")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "/old-sessions")
	t.Setenv("PI_USAGE_DB", "/custom-db")
	sessions, db, err := usagePaths("")
	if err != nil || sessions != "/pig-sessions" || db != "/custom-db" {
		t.Fatalf("env: %s %s %v", sessions, db, err)
	}
	if _, db, err = usagePaths("custom.json"); err != nil || db != "custom.json" {
		t.Fatalf("flag: %s %v", db, err)
	}
}
