package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCacheFreshnessAndSessionRoot(t *testing.T) {
	dir := t.TempDir()
	root, db := filepath.Join(dir, "sessions"), filepath.Join(dir, "cache", "usage.json")
	path := filepath.Join(root, "s.jsonl")
	now := time.Date(2026, 12, 22, 22, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))
	writeFixture(t, path, usageLine(1)+"\n")
	loadFixture(t, root, db, false, now)
	before, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	events, stats := loadFixture(t, root, db, false, now.Add(time.Minute))
	if stats.Refreshed || stats.FilesSkipped != 1 || stats.BytesRead != 0 || len(events) != 1 || events[0].Source == "" {
		t.Fatalf("cached events=%+v stats=%+v", events, stats)
	}
	if after, err := os.Stat(db); err != nil || !os.SameFile(before, after) {
		t.Fatalf("unchanged cache rewritten %v", err)
	}
	progress := `{"type":"custom","customType":"devflow.usage.progress.v1","timestamp":"2026-12-22T12:00:01Z","data":{"runId":23,"seq":1,"startedAt":1797940800000,"l2Saved":17,"l3Saved":8}}`
	writeFixture(t, path, usageLine(1)+"\n"+progress)
	live := now.Add(59 * time.Minute)
	events, stats = loadFixture(t, root, db, false, live)
	if !stats.Refreshed || !stats.CheckedAt.Equal(live) || stats.FilesAppended != 1 || stats.BytesRead != int64(len(progress)) ||
		len(events) != 2 || events[1].Kind != "progress" || events[1].L2Saved != 17 || events[1].L3Saved != 8 {
		t.Fatalf("live events=%+v stats=%+v", events, stats)
	}
	events, stats = loadFixture(t, root, db, false, live)
	if stats.Refreshed || len(events) != 2 || events[1].RunID != 23 || events[1].Seq != 1 {
		t.Fatalf("cached progress events=%+v stats=%+v", events, stats)
	}
	// A normal live refresh must not reset the hourly fingerprint check.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, usageLine(3)+"\n"+progress)
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	events, stats = loadFixture(t, root, db, false, now.Add(time.Hour))
	if !stats.Refreshed || stats.FilesRebuilt != 1 || len(events) != 2 || events[0].Input != 3 {
		t.Fatalf("hourly events=%+v stats=%+v", events, stats)
	}
	midnight := now.Add(90 * time.Minute)
	if _, stats := loadFixture(t, root, db, false, midnight); !stats.Refreshed {
		t.Fatal("expected refresh after local midnight")
	}
	other := filepath.Join(dir, "other")
	writeFixture(t, filepath.Join(other, "s.jsonl"), usageLine(9))
	events, stats = loadFixture(t, other, db, false, midnight)
	if len(events) != 1 || events[0].Input != 9 || stats.FilesRebuilt != 1 {
		t.Fatalf("cache reused across roots, events=%+v stats=%+v", events, stats)
	}
	data, err := os.ReadFile(db)
	if err != nil || strings.Contains(string(data), "secret-text") {
		t.Fatalf("unsafe or missing cache %v", err)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{db, filepath.Dir(db)} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatalf("cache is not private %s %v", path, err)
			}
		}
	}
}

func TestCacheTracksSessionRotation(t *testing.T) {
	dir := t.TempDir()
	root, db := filepath.Join(dir, "sessions"), filepath.Join(dir, "cache.json")
	now := time.Now()
	if events, stats := loadFixture(t, root, db, false, now); len(events) != 0 || !stats.Refreshed {
		t.Fatalf("missing root events=%+v stats=%+v", events, stats)
	}
	first := filepath.Join(root, "project", "first.jsonl")
	writeFixture(t, first, usageLine(1))
	if events, stats := loadFixture(t, root, db, false, now); len(events) != 1 || stats.FilesRebuilt != 1 {
		t.Fatalf("created events=%+v stats=%+v", events, stats)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(root, "project", "second.jsonl")
	writeFixture(t, second, usageLine(2))
	events, stats := loadFixture(t, root, db, false, now)
	if len(events) != 1 || events[0].Input != 2 || stats.FilesRemoved != 1 || stats.FilesRebuilt != 1 {
		t.Fatalf("rotated events=%+v stats=%+v", events, stats)
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if events, stats := loadFixture(t, root, db, false, now); len(events) != 0 || !stats.Refreshed || stats.FilesRemoved != 1 {
		t.Fatalf("removed events=%+v stats=%+v", events, stats)
	}
	if events, stats := loadFixture(t, root, db, false, now); len(events) != 0 || stats.Refreshed {
		t.Fatalf("empty events=%+v stats=%+v", events, stats)
	}
}

func TestCacheDoesNotReplaceUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions")
	for name, content := range map[string]string{
		"old.duckdb":   "\x00DUCK",
		"renamed.db":   "\x00DUCK",
		"s.jsonl":      usageLine(1),
		"empty":        "",
		"config.json":  `{"files":{}}`,
		"invalid.json": `{"format":"devflow/pi-usage/v1"`,
	} {
		path := filepath.Join(dir, name)
		writeFixture(t, path, content)
		if _, _, err := loadUsage(root, path, true, time.Now()); err == nil {
			t.Errorf("accepted %s", name)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("overwrote %s", name)
		}
	}
}

func TestConcurrentUsageQueries(t *testing.T) {
	dir := t.TempDir()
	root, db := filepath.Join(dir, "sessions"), filepath.Join(dir, "usage.json")
	now := time.Now()
	var content string
	for n := 1; n <= 2; n++ {
		content += usageLine(n) + "\n"
		writeFixture(t, filepath.Join(root, "a.jsonl"), content)
		start := make(chan struct{})
		var queries sync.WaitGroup
		for range 8 {
			queries.Go(func() {
				<-start
				events, _, err := loadUsage(root, db, false, now)
				if err != nil || len(events) != n {
					t.Errorf("concurrent query events=%+v err=%v", events, err)
				}
			})
		}
		close(start)
		queries.Wait()
		if events, stats := loadFixture(t, root, db, false, now); len(events) != n || stats.Refreshed {
			t.Fatalf("after concurrent queries events=%+v stats=%+v", events, stats)
		}
	}
}

func TestCacheInstallConflicts(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "usage.json")
	loadFixture(t, filepath.Join(dir, "sessions"), db, true, time.Now())
	cache, original, err := readCache(db)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(db, link); err == nil {
		if _, _, err := readCache(link); err == nil {
			t.Fatal("accepted symlink to cache")
		}
	}
	writeFixture(t, db, "changed during scan")
	for _, previous := range []os.FileInfo{nil, original} {
		if err := writeCache(db, previous, cache); err == nil {
			t.Fatal("replaced file changed during scan")
		}
	}
	if got, err := os.ReadFile(db); err != nil || string(got) != "changed during scan" {
		t.Fatal("conflicting file was changed")
	}
}
