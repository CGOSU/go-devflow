package sol

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"
)

// Each private file contains the id, key and tool on separate lines followed
// by the exact UTF-8 output. The id covers all three inputs, so a partial
// write cannot be mistaken for the original result on resume.
func observationID(key, tool, text string) string {
	hash := sha256.New()
	io.WriteString(hash, key+"\n"+tool+"\n")
	io.WriteString(hash, text)
	return fmt.Sprintf("df_%x", hash.Sum(nil)[:12])
}

func private(info os.FileInfo) bool {
	return runtime.GOOS == "windows" || info.Mode().Perm()&0077 == 0
}

func slotName(index int) string {
	return fmt.Sprintf("%03d.obs", index)
}

func (a *Archive) openDir() *os.Root {
	info, err := os.Lstat(a.dir)
	if err != nil || !info.IsDir() || !private(info) {
		return nil
	}
	root, err := os.OpenRoot(a.dir)
	if err != nil {
		return nil
	}
	if actual, err := root.Stat("."); err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil
	}
	return root
}

// Open changes sessions. The empty directory selects volatile storage.
// Fixed slots bound both scanning and writes, including damaged records.
func (a *Archive) Open(dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.models = nil
	a.items, a.bytes, a.nextSlot, a.dir = nil, 0, 0, dir
	if dir == "" {
		return
	}
	root := a.openDir()
	if root == nil {
		return
	}
	defer root.Close()
	for i := 0; i < maxItems; i++ {
		name := slotName(i)
		entry, err := root.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		a.nextSlot = i + 1
		if err != nil || !entry.Mode().IsRegular() || !private(entry) {
			continue
		}
		item, ok := loadItem(root, name, entry, min(ArchiveLimit, maxArchiveBytes-a.bytes))
		if ok {
			a.items = append(a.items, item)
			a.bytes += item.Bytes
		}
	}
}

func loadItem(root *os.Root, name string, entry os.FileInfo, limit int) (Item, bool) {
	const overhead = 128
	if entry.Size() > int64(limit+overhead) || entry.Size() < HistoryThreshold {
		return Item{}, false
	}
	f, err := root.Open(name)
	if err != nil {
		return Item{}, false
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !os.SameFile(entry, actual) {
		return Item{}, false
	}
	b, err := io.ReadAll(io.LimitReader(f, entry.Size()+1))
	if err != nil || int64(len(b)) != entry.Size() || !utf8.Valid(b) {
		return Item{}, false
	}
	parts := strings.SplitN(string(b), "\n", 4)
	if len(parts) != 4 {
		return Item{}, false
	}
	id, key, tool, text := parts[0], parts[1], parts[2], parts[3]
	if len(text) < HistoryThreshold || len(text) > limit || len(key) > 72 || !PreviewTool(tool) || id != observationID(key, tool, text) {
		return Item{}, false
	}
	item := Item{ID: id, Tool: tool, Bytes: len(text), text: text}
	// Earlier sessions also archived read results just above 6 KiB.
	if strings.HasPrefix(key, "preview-") && len(text) > PreviewThreshold {
		item.preview = PreviewText(text, id, tool)
	} else if tool == "bash" || !strings.HasPrefix(key, "history-") {
		return Item{}, false
	}
	return item, true
}

func (a *Archive) addLocked(key string, item Item) bool {
	if a.nextSlot >= maxItems || a.bytes+item.Bytes > maxArchiveBytes {
		return false
	}
	if a.dir != "" {
		if err := os.MkdirAll(a.dir, 0700); err != nil {
			return false
		}
		root := a.openDir()
		if root == nil {
			return false
		}
		defer root.Close()
		// No overwrite on concurrent opens, symlinks or stale slots.
		f, err := root.OpenFile(slotName(a.nextSlot), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return false
		}
		_, err = f.WriteString(item.ID + "\n" + key + "\n" + item.Tool + "\n")
		if err == nil {
			_, err = f.WriteString(item.text)
		}
		if closeErr := f.Close(); err != nil || closeErr != nil {
			a.nextSlot++
			return false
		}
	}
	a.nextSlot++
	a.items = append(a.items, item)
	a.bytes += item.Bytes
	return true
}
