package sol

import (
	"crypto/sha256"
	"strings"
)

// A batch is private to one tool execution. Successful nested calls stage
// their originals there, never in the index consulted by the running script.
type pendingBatch struct {
	name   string
	digest [32]byte
	items  []Item
	stats  PreviewUsage
}
type PreviewUsage struct {
	Original, Shown, Nested int
}

// Stage reserves space before publishing a handle. No earlier handle can be
// evicted by later output. The SDK tool-end event is the commit point.
func (a *Archive) Stage(id, name, body string, batch *Batch) string {
	if a == nil || id == "" || strings.Contains(id, "/") {
		return body
	}
	if batch == nil {
		batch = &Batch{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	batch.mu.Lock()
	items, size := batch.items[:len(batch.items):len(batch.items)], batch.bytes
	batch.mu.Unlock()
	if _, ok := a.pending[id]; ok || a.bytes+size > maxArchiveBytes || a.count+len(items) > maxItems {
		return body
	}
	stats := PreviewUsage{Nested: len(items)}
	shown := body
	if !batch.Queried.Load() && a.count+len(items) < maxItems && a.bytes+size+len(body) <= maxArchiveBytes {
		if item, ok := a.newItem(name, body); ok {
			items = append(items, item)
			size += item.Bytes
			shown = preview(body, item.ID, name, a.Direct)
			stats.Original, stats.Shown = len(body), len(shown)
		}
	}
	if len(items) == 0 {
		return body
	}
	if a.pending == nil {
		a.pending = make(map[string]pendingBatch)
	}
	a.pending[id] = pendingBatch{name, sha256.Sum256([]byte(shown)), items, stats}
	a.count += len(items)
	a.bytes += size
	return shown
}

func (a *Archive) Settle(id, name, body string, success bool) PreviewUsage {
	a.mu.Lock()
	defer a.mu.Unlock()
	batch, ok := a.pending[id]
	if !ok {
		return PreviewUsage{}
	}
	delete(a.pending, id)
	if !success || name != batch.name || sha256.Sum256([]byte(body)) != batch.digest {
		for _, item := range batch.items {
			a.bytes -= item.Bytes
		}
		a.count -= len(batch.items)
		return PreviewUsage{}
	}
	a.items = append(a.items, batch.items...)
	return batch.stats
}
