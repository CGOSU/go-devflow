package devflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadInvalidation(t *testing.T) {
	dir := t.TempDir()
	seen := make(reads)
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.md", "first")
	write("b.md", "second")
	write("c.md", "stable")
	seen.remember(dir, filepath.Join(dir, "a.md"))
	seen.remember(dir, "b.md")
	seen.remember(dir, "c.md")
	seen.remember(dir, "../outside")
	if len(seen) != 3 || seen.changes(dir) != "" {
		t.Fatal("unchanged files produced a hint")
	}
	write("a.md", "private new contents")
	if err := os.Remove(filepath.Join(dir, "b.md")); err != nil {
		t.Fatal(err)
	}
	hint := seen.changes(dir)
	if !strings.Contains(hint, "a.md") || !strings.Contains(hint, "b.md") || strings.Contains(hint, "c.md") || strings.Contains(hint, "private") || seen.changes(dir) != "" {
		t.Fatalf("incorrect or repeated hint %s", hint)
	}
}
