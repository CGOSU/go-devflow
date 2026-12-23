package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const cacheFormat = "devflow/pi-usage/v1"

var errCacheChanged = errors.New("扫描期间缓存已被修改")

type usageCache struct {
	Format    string                    `json:"format"`
	Root      string                    `json:"sessions"`
	CheckedAt time.Time                 `json:"checkedAt"` // Last check of every file's fingerprint.
	Files     map[string]*cachedSession `json:"files"`
}

func loadUsage(sessions, db string, update bool, now time.Time) ([]usageEvent, scanStats, error) {
	var stats scanStats
	root, err := filepath.Abs(sessions)
	if err != nil {
		return nil, stats, err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, stats, err
	}
	cache, original, err := readCache(db)
	if err != nil {
		return nil, stats, err
	}
	if cache.Root != root {
		cache = usageCache{Format: cacheFormat, Root: root}
	}
	age := now.Sub(cache.CheckedAt)
	verify := update || cache.Files == nil || age < 0 || age >= time.Hour ||
		now.Format(time.DateOnly) != cache.CheckedAt.Format(time.DateOnly)
	cache.Files, err = scanSessions(root, cache.Files, verify, &stats)
	if err != nil {
		return nil, stats, err
	}
	// An active session must not keep postponing checks for silent rewrites
	// of other sessions with an unchanged size and modification time.
	if verify {
		cache.CheckedAt = now
	}
	if verify || stats.FilesAppended+stats.FilesRebuilt+stats.FilesRemoved > 0 {
		if err := writeCache(db, original, cache); err != nil {
			// Another query can publish its snapshot first. Keep serving our
			// own scan, without replacing that file or masking other errors.
			if !errors.Is(err, errCacheChanged) || !hasConcurrentCache(db, root) {
				return nil, stats, fmt.Errorf("写入统计缓存失败 %w", err)
			}
		}
		stats.Refreshed = true
	}

	stats.CheckedAt, stats.FilesSeen = now, len(cache.Files)
	count := 0
	for _, session := range cache.Files {
		count += len(session.Events)
		if session.Tail != nil {
			count++
		}
		if updated := time.Unix(0, session.ModifiedNS); updated.After(stats.LatestUpdatedAt) {
			stats.LatestUpdatedAt = updated
		}
	}
	events := make([]usageEvent, 0, count)
	for _, path := range slices.Sorted(maps.Keys(cache.Files)) {
		session := cache.Files[path]
		start := len(events)
		events = append(events, session.Events...)
		if session.Tail != nil {
			events = append(events, *session.Tail)
		}
		for i := start; i < len(events); i++ {
			events[i].Source = path
		}
	}
	return events, stats, nil
}

func hasConcurrentCache(path, root string) bool {
	cache, _, err := readCache(path)
	return err == nil && cache.Root == root
}

func readCache(path string) (usageCache, os.FileInfo, error) {
	var cache usageCache
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl", ".duckdb":
		return cache, nil, errors.New("--db 请指定独立的 JSON 统计缓存，不能使用会话文件或 DuckDB")
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return cache, nil, nil
	}
	if err != nil {
		return cache, nil, err
	}
	if !info.Mode().IsRegular() {
		return cache, nil, fmt.Errorf("--db 不是普通文件 %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return cache, nil, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	invalid := fmt.Errorf("拒绝覆盖无法识别或损坏的文件 %s，请用 --db 指定新的 JSON 统计缓存", path)
	if decoder.Decode(&cache) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		cache.Format != cacheFormat || cache.Root == "" || cache.Files == nil || cache.CheckedAt.IsZero() {
		return cache, nil, invalid
	}
	for _, session := range cache.Files {
		if session == nil || session.Offset < 0 || session.Offset > session.Size || session.Lines < 0 {
			return cache, nil, invalid
		}
	}
	return cache, info, nil
}

func writeCache(path string, original os.FileInfo, cache usageCache) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".pi-usage-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = json.NewEncoder(temp).Encode(cache)
	if err == nil {
		err = temp.Sync()
	}
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	// Install a complete, private file only if the destination is still the
	// cache we read. Never replace a file that appeared during the first scan.
	if original == nil {
		if err := os.Link(temp.Name(), path); !errors.Is(err, os.ErrExist) {
			return err
		}
		return fmt.Errorf("%w %s，请重试", errCacheChanged, path)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
		return fmt.Errorf("%w %s，请重试", errCacheChanged, path)
	}
	return os.Rename(temp.Name(), path)
}
