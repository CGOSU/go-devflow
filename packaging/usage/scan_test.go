package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func usageLine(input int) string {
	return fmt.Sprintf(`{"type":"message","id":"a%d","timestamp":"2026-12-22T12:00:00Z","message":{"role":"assistant","provider":"example","model":"demo","content":"secret-text","usage":{"input":%d}}}`, input, input)
}

func writeFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func loadFixture(t *testing.T, root, db string, update bool, now time.Time) ([]usageEvent, scanStats) {
	t.Helper()
	events, stats, err := loadUsage(root, db, update, now)
	if err != nil {
		t.Fatal(err)
	}
	return events, stats
}

func TestSessionLayoutAndLargeRecords(t *testing.T) {
	dir := t.TempDir()
	root, db := filepath.Join(dir, "sessions"), filepath.Join(dir, "cache.json")
	writeFixture(t, filepath.Join(root, "a.jsonl"), "null\r\n{broken}\n[]\n"+usageLine(1)+"\r\n")
	big := strings.Replace(usageLine(2), "secret-text", strings.Repeat("x", 100000), 1)
	writeFixture(t, filepath.Join(root, "project", "b.jsonl"), big+"\n")
	writeFixture(t, filepath.Join(root, "project", "archive", "c.jsonl"), usageLine(3))
	writeFixture(t, filepath.Join(root, "other.log"), usageLine(4))
	events, stats := loadFixture(t, root, db, false, time.Now())
	if stats.FilesSeen != 2 || stats.FilesRebuilt != 2 || stats.LatestUpdatedAt.IsZero() ||
		len(events) != 2 || events[0].Line != 4 || events[0].Input != 1 || events[1].Input != 2 {
		t.Fatalf("events=%+v stats=%+v", events, stats)
	}
}

func TestSessionCheckpoints(t *testing.T) {
	dir := t.TempDir()
	root, db := filepath.Join(dir, "sessions"), filepath.Join(dir, "cache.json")
	path := filepath.Join(root, "s.jsonl")
	now := time.Now()
	refresh := func(inputs ...int64) scanStats {
		t.Helper()
		events, stats := loadFixture(t, root, db, false, now)
		if len(events) != len(inputs) {
			t.Fatalf("events=%+v, want inputs %v", events, inputs)
		}
		for i, event := range events {
			if event.Input != inputs[i] || event.Line != i+1 || filepath.Base(event.Source) != "s.jsonl" {
				t.Fatalf("event %d = %+v, want input %d", i, event, inputs[i])
			}
		}
		return stats
	}
	first, second := usageLine(1)+"\n", usageLine(2)
	writeFixture(t, path, first)
	refresh(1)
	partial := second[:len(second)-1]
	writeFixture(t, path, first+partial)
	if stats := refresh(1); stats.FilesAppended != 1 || stats.BytesRead != int64(len(partial)) {
		t.Fatalf("partial line %+v", stats)
	}
	if stats := refresh(1); stats.FilesSkipped != 1 || stats.BytesRead != 0 {
		t.Fatalf("unchanged partial line %+v", stats)
	}
	writeFixture(t, path, first+second)
	refresh(1, 2)
	writeFixture(t, path, first+second+"\n"+usageLine(3)+"\n")
	if stats := refresh(1, 2, 3); stats.FilesAppended != 1 {
		t.Fatalf("append after unterminated line %+v", stats)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, first+second+"\n"+usageLine(4)+"\n")
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	events, stats := loadFixture(t, root, db, true, now)
	if stats.FilesRebuilt != 1 || len(events) != 3 || events[2].Input != 4 {
		t.Fatalf("forced same-size rewrite events=%+v stats=%+v", events, stats)
	}
	writeFixture(t, path, first+second+"\n"+usageLine(5)+"\n")
	changed := info.ModTime().Add(time.Minute)
	if err := os.Chtimes(path, changed, changed); err != nil {
		t.Fatal(err)
	}
	if stats := refresh(1, 2, 5); stats.FilesRebuilt != 1 {
		t.Fatalf("same-size rewrite with changed mtime %+v", stats)
	}
	writeFixture(t, path, first)
	if stats := refresh(1); stats.FilesRebuilt != 1 {
		t.Fatalf("truncated %+v", stats)
	}
	writeFixture(t, path, usageLine(5)+"\n"+second)
	if stats := refresh(5, 2); stats.FilesRebuilt != 1 {
		t.Fatalf("replaced with larger file %+v", stats)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if stats := refresh(); stats.FilesRemoved != 1 || stats.FilesSeen != 0 {
		t.Fatalf("removed %+v", stats)
	}
}
