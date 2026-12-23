package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type scanStats struct {
	CheckedAt, LatestUpdatedAt                                         time.Time
	Refreshed                                                          bool
	FilesSeen, FilesSkipped, FilesAppended, FilesRebuilt, FilesRemoved int
	BytesRead                                                          int64
}

type cachedSession struct {
	Size        int64
	ModifiedNS  int64
	Fingerprint string
	Offset      int64 // End of the last line terminated by LF.
	Lines       int
	Events      []usageEvent
	Tail        *usageEvent `json:",omitempty"`
}

// SessionManager stores sessions directly under the root or a project. Deeper
// directories can contain plugin archives with copies of those same messages.
func sessionFiles(root string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if path == root && !entry.IsDir() {
			return fmt.Errorf("会话路径不是目录 %s", root)
		}
		if entry.IsDir() {
			if path != root && filepath.Dir(path) != root {
				return filepath.SkipDir
			}
		} else if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".jsonl") {
			paths = append(paths, path)
		}
		return nil
	})
	return paths, err
}

func scanSessions(root string, previous map[string]*cachedSession, verify bool, stats *scanStats) (map[string]*cachedSession, error) {
	paths, err := sessionFiles(root)
	if err != nil {
		return nil, err
	}
	files := make(map[string]*cachedSession, len(paths))
	stats.FilesRemoved = len(previous)
	for _, path := range paths {
		session, err := scanSession(path, previous[path], verify, stats)
		if errors.Is(err, os.ErrNotExist) {
			continue // Rotated between directory listing and open.
		}
		if err != nil {
			return nil, fmt.Errorf("扫描会话 %s 失败 %w", path, err)
		}
		if previous[path] != nil {
			stats.FilesRemoved--
		}
		files[path] = session
	}
	return files, nil
}

func scanSession(path string, prev *cachedSession, verify bool, stats *scanStats) (*cachedSession, error) {
	// Between fingerprint checks, avoid opening unchanged historical logs.
	// A growing file still needs the prefix check below before importing its tail.
	if prev != nil && !verify {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("会话文件不是普通文件")
		}
		if info.Size() == prev.Size && info.ModTime().UnixNano() == prev.ModifiedNS {
			stats.FilesSkipped++
			return prev, nil
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	size, modified := info.Size(), info.ModTime().UnixNano()
	session := &cachedSession{}
	if prev != nil && (size > prev.Size || (size == prev.Size && modified == prev.ModifiedNS)) {
		fingerprint, err := prefixFingerprint(file, prev.Size)
		if err != nil {
			return nil, err
		}
		if fingerprint == prev.Fingerprint {
			if size == prev.Size {
				stats.FilesSkipped++
				return prev, nil
			}
			session = prev
		}
	}
	if session == prev {
		stats.FilesAppended++
	} else {
		stats.FilesRebuilt++
	}
	stats.BytesRead += size - session.Offset
	session.Size, session.ModifiedNS = size, modified
	session.Fingerprint, err = prefixFingerprint(file, size)
	if err != nil {
		return nil, err
	}
	// Snapshot just the original size. A writer may already be adding the next
	// record. ReadBytes also supports tool responses larger than Scanner's limit.
	reader := bufio.NewReader(io.NewSectionReader(file, session.Offset, size-session.Offset))
	session.Tail = nil
	for session.Offset < size {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		// Keep legacy event IDs independent of LF, CRLF and a missing final LF.
		event, ok := parseEntry(bytes.TrimSpace(line), path, session.Lines+1)
		if err == io.EOF {
			if session.Offset+int64(len(line)) != size {
				return nil, io.ErrUnexpectedEOF
			}
			// A valid final record counts immediately. Reparse it on append
			// from Offset, just like a partial line, to avoid counting it twice.
			if ok {
				session.Tail = &event
			}
			break
		}
		session.Offset += int64(len(line))
		session.Lines++
		if ok {
			session.Events = append(session.Events, event)
		}
	}
	return session, nil
}

// Check both ends of the imported prefix before trusting an append. A file
// can be replaced in place even when its size and timestamp have not changed.
func prefixFingerprint(file *os.File, size int64) (string, error) {
	const window = 4096
	h := sha256.New()
	for _, offset := range []int64{0, max(window, size-window)} {
		if offset >= size {
			break
		}
		length := min(window, size-offset)
		if _, err := io.CopyN(h, io.NewSectionReader(file, offset, length), length); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
