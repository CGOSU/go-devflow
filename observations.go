package devflow

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A small index for stale observations, never a second cache of file contents.
// Only revisit metadata for this child's own reads on the next task.
type observation struct {
	Size     int64
	Modified int64
}

type reads map[string]observation

func metadata(path string) (observation, bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return observation{}, false
	}
	return observation{st.Size(), st.ModTime().UnixNano()}, true
}

func (r reads) remember(cwd, path string) {
	if path == "" {
		return
	}
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(cwd, path)
		if err != nil {
			return
		}
		path = rel
	}
	if !filepath.IsLocal(path) || len(path) > 512 {
		return
	}
	path = filepath.Clean(path)
	if _, found := r[path]; !found && len(r) >= 64 {
		return
	}
	if obs, ok := metadata(filepath.Join(cwd, path)); ok {
		r[path] = obs
	}
}

func (r reads) changes(cwd string) string {
	var names []string
	for path, prev := range r {
		if now, ok := metadata(filepath.Join(cwd, path)); !ok || now != prev {
			names = append(names, path)
			delete(r, path)
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	var out strings.Builder
	out.WriteString("以下已读路径的元数据改变或不可用，旧结果可能已失效。仅按需补查：")
	for i, name := range names {
		if i >= 12 || out.Len() > 1536 {
			fmt.Fprintf(&out, " 另有 %d 项。", len(names)-i)
			break
		}
		fmt.Fprintf(&out, " %q", name)
	}
	return out.String()
}
