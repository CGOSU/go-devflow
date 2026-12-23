package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	writeFixture(t, path, usageLine(1)+"\n"+usageLine(2))
	events, stats := loadFixture(t, root, db, false, now.Add(59*time.Minute))
	if stats.Refreshed || !stats.CheckedAt.Equal(now) || len(events) != 1 || events[0].Source == "" {
		t.Fatalf("cached events=%+v stats=%+v", events, stats)
	}
	events, stats = loadFixture(t, root, db, false, now.Add(time.Hour))
	if !stats.Refreshed || stats.FilesAppended != 1 || len(events) != 2 {
		t.Fatalf("hourly refresh %+v", stats)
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
