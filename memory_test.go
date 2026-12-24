package devflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const knowledgeGitConfig = "[remote \"origin\"]\n\turl = git@github.com:CGOSU/knowledge.git\n"

func putKnowledgeFile(t *testing.T, root, file, data string) {
	t.Helper()
	path := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeRoot(t *testing.T) {
	home := t.TempDir()
	pi := filepath.Join(home, ".pi", "agent")
	pig := filepath.Join(home, ".pig", "agent")
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", pi)
	t.Setenv("PIG_CODING_AGENT_DIR", pig)
	t.Setenv("DEVFLOW_KNOWLEDGE_DIR", "")
	if err := os.Unsetenv("DEVFLOW_KNOWLEDGE_DIR"); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(pi, "git/github.com/CGOSU/knowledge")
	putKnowledgeFile(t, root, ".git/config", knowledgeGitConfig)
	putKnowledgeFile(t, root, "package.json", `{"pi":{"extensions":["./extensions/knowledge-index.ts"],"skills":[]}}`)
	putKnowledgeFile(t, root, "extensions/knowledge-index.ts", "")
	putKnowledgeFile(t, root, "skills/a/b/SKILL.md", "body")
	if knowledgeRoot() != "" {
		t.Fatal("package cache alone must not enable the knowledge index")
	}
	const registered = `{"packages":["git:git@github.com:CGOSU/knowledge.git"]}`
	other := filepath.Join(pig, "git/github.com/CGOSU/knowledge")
	putKnowledgeFile(t, other, ".git/config", strings.Replace(knowledgeGitConfig, "CGOSU", "other", 1))
	putKnowledgeFile(t, other, "skills/a/b/SKILL.md", "other body")
	putKnowledgeFile(t, pig, "settings.json", registered)
	putKnowledgeFile(t, pi, "settings.json", registered)
	if got := knowledgeRoot(); got != root {
		t.Fatalf("registered Pi package: got %q, want %q", got, root)
	}
	var c controller
	if c.knowledgeIndex(false) == "" {
		t.Fatal("missing index for registered package")
	}
	putKnowledgeFile(t, pi, "settings.json", "{}")
	if c.knowledgeIndex(false) != "" {
		t.Fatal("index survived package removal")
	}
	putKnowledgeFile(t, pi, "settings.json", registered)

	override := t.TempDir()
	for _, invalid := range []string{"", "relative", override} {
		t.Setenv("DEVFLOW_KNOWLEDGE_DIR", invalid)
		if knowledgeRoot() != "" {
			t.Fatal("invalid explicit path must not fall back to Pi")
		}
	}
	putKnowledgeFile(t, override, ".git/config", knowledgeGitConfig)
	if knowledgeRoot() != "" {
		t.Fatal("missing skills directory")
	}
	putKnowledgeFile(t, override, "skills/a/b/SKILL.md", "body")
	if got := knowledgeRoot(); got != override {
		t.Fatalf("got %q, want override %q", got, override)
	}
	putKnowledgeFile(t, override, ".git/config", knowledgeGitConfig+knowledgeGitConfig)
	if knowledgeRoot() != "" {
		t.Fatal("ambiguous origin accepted")
	}
}

func TestKnowledgeIndexAndSearch(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEVFLOW_KNOWLEDGE_DIR", root)
	putKnowledgeFile(t, root, ".git/config", knowledgeGitConfig)
	for _, path := range []string{"z/last", "a/tool-1", "a/too/deep", "a/UPPER", ".hidden/x", "a/with space", "single"} {
		putKnowledgeFile(t, root, "skills/"+path+"/SKILL.md", "private body")
	}
	putKnowledgeFile(t, root, "skills/README.md", "navigation")
	putKnowledgeFile(t, root, "skills/a/tool-1/references/example.md", "A\nQuery text")

	var c controller
	index := c.knowledgeIndex(false)
	want := "a/tool-1/SKILL.md\nz/last/SKILL.md"
	if !strings.Contains(index, "共 2 项") || !strings.HasSuffix(index, want) || strings.Contains(index, "private body") || strings.Contains(index, "navigation") {
		t.Fatal(index)
	}
	hit, err := memorySearch("", "knowledge", "query")
	if err != nil || !strings.Contains(hit, "example.md:2  Query text") {
		t.Fatal(hit, err)
	}

	putKnowledgeFile(t, root, "skills/b/second/SKILL.md", "body")
	if c.knowledgeIndex(false) != index || !strings.Contains(c.knowledgeIndex(true), "b/second/SKILL.md") {
		t.Fatal("index refresh failed")
	}
	putKnowledgeFile(t, root, "skills/b/third/SKILL.md", "body")
	c.resetKnowledge()
	if !strings.Contains(c.knowledgeIndex(false), "b/third/SKILL.md") {
		t.Fatal("next session kept an old index")
	}

	putKnowledgeFile(t, root, ".git/config", strings.Replace(knowledgeGitConfig, "CGOSU", "other", 1))
	if c.knowledgeIndex(false) != "" {
		t.Fatal("index survived an origin change")
	}
	if _, err := memorySearch("", "knowledge", "query"); !errors.Is(err, errKnowledgeUnavailable) {
		t.Fatal("query accepted an unverified origin")
	}
}

func TestKnowledgeSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	t.Setenv("DEVFLOW_KNOWLEDGE_DIR", root)
	putKnowledgeFile(t, outside, ".git/config", knowledgeGitConfig)
	putKnowledgeFile(t, outside, "skills/a/b/SKILL.md", "outside body")
	link := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("cannot create symlinks: %v", err)
		}
	}
	link(outside, filepath.Join(root, "checkout"))
	if verifiedKnowledgeRoot(filepath.Join(root, "checkout")) != "" {
		t.Fatal("followed checkout symlink")
	}
	putKnowledgeFile(t, root, ".git/config", knowledgeGitConfig)
	link(filepath.Join(outside, "skills"), filepath.Join(root, "skills"))
	if knowledgeRoot() != "" {
		t.Fatal("followed skills symlink")
	}
	if err := os.Remove(filepath.Join(root, "skills")); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(outside, "skills/a"), filepath.Join(root, "skills/category"))
	link(filepath.Join(outside, "skills/a/b"), filepath.Join(root, "skills/a/topic"))
	link(filepath.Join(outside, "skills/a/b/SKILL.md"), filepath.Join(root, "skills/a/b/SKILL.md"))
	var c controller
	if index := c.knowledgeIndex(false); !strings.Contains(index, "共 0 项") {
		t.Fatal(index)
	}
	if hit, err := memorySearch("", "knowledge", "outside"); err != nil || strings.Contains(hit, "outside") {
		t.Fatal(hit, err)
	}
}

func TestKnowledgeIndexLimit(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i <= knowledgeEntryLimit; i++ {
		putKnowledgeFile(t, dir, fmt.Sprintf("category/topic-%04d/SKILL.md", i), "")
	}
	index := buildKnowledgeIndex(dir)
	if strings.Count(index, "/SKILL.md") != knowledgeEntryLimit || !strings.Contains(index, "上限") {
		t.Fatal("index was not bounded or omitted its truncation notice")
	}
}
