package devflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/project"
	"devflow/internal/roles"
	"devflow/internal/state"
)

func TestEngineeringPolicy(t *testing.T) {
	if policy.Effort(roles.Developer, "auto", "修改错别字") != "low" || policy.Effort(roles.Developer, "high", "修改错别字") != "high" {
		t.Fatal("fast path")
	}
	for _, task := range []string{"修复布局文案", "更新测试里的拼写", "修改文案并调整接口", "文案\n和业务逻辑"} {
		if policy.FastPath(task) {
			t.Fatal(task)
		}
	}
	for _, cmd := range []string{"go test --help", "go test -n", "pytest --collect-only", "go test ./... && true", "go test -list=Test"} {
		if directCheck(cmd) {
			t.Fatal(cmd)
		}
	}
	if !directCheck("go test ./...") {
		t.Fatal("go test not recognized")
	}
}

func TestEngineeringLookup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEVFLOW_KNOWLEDGE_DIR", dir)
	if knowledgeRoot() != "" {
		t.Fatal("unverified root")
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git/config"), []byte("[remote \"origin\"]\nurl = https://github.com/fake/knowledge.git"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := memorySearch(dir, "knowledge", "query"); err == nil {
		t.Fatal("wrong origin")
	}
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, ".git/config"), filepath.Join(dir, "docs/pitfalls.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs/decisions.md"), []byte(strings.Repeat("origin\n", 20)), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := memorySearch(dir, "memory", "origin")
	if err != nil || strings.Count(out, "docs/decisions.md:") != 6 || strings.Contains(out, "pitfalls") {
		t.Fatal(out, err)
	}
}

func TestProjectPanel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEVFLOW_STATE_DIR", filepath.Join(dir, "state"))
	inv := project.Inventory{Project: project.Inspect(dir), Skills: []project.Skill{{Name: "test-doc", Source: "PiG"}}}
	p := controlPanel{height: func() int { return 30 }}
	p.resources(dir, inv, true)
	if _, err := os.Stat(filepath.Join(dir, "state")); !os.IsNotExist(err) {
		t.Fatal("opening panel wrote baseline")
	}
	for _, tab := range []int{projectTab, skillsTab} {
		p.tab = tab
		for _, width := range []int{26, 32, 40, 46, 72, 106} {
			frame := strings.Join(p.Render(width), "\n")
			if !strings.Contains(frame, []string{"工程", "技能"}[tab-projectTab]) {
				t.Error(frame)
			}
		}
	}
	if err := state.SaveSkills(dir, inv.Entries()); err != nil {
		t.Fatal(err)
	}
	rows, err := state.RecentFor(dir)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestKnowledgeWriteGuard(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEVFLOW_KNOWLEDGE_DIR", root)
	const file = "skills/example/SKILL.md"
	const url = "git@github.com:CGOSU/knowledge.git"
	put := func(name, value string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(".git/config", "[remote \"origin\"]\nurl = "+url)
	put("AGENTS.md", "rules")
	for _, mode := range []string{"dirty", "different", "failed", "changed", "ok"} {
		put(file, "original")
		pulled := false
		git := func(args ...string) (string, error) {
			switch strings.Join(args, " ") {
			case "remote get-url origin":
				if mode == "different" {
					return "https://example.invalid/other", nil
				}
				return url, nil
			case "status --porcelain":
				if mode == "dirty" {
					return " M file", nil
				}
				return "", nil
			case "pull --ff-only origin":
				pulled = true
				if mode == "changed" {
					put(file, "new")
				}
				if mode == "failed" {
					return "", os.ErrPermission
				}
				return "", nil
			}
			t.Fatalf("unexpected Git command %v", args)
			return "", nil
		}
		err := appendChecked(root, file, "example", []byte("original"), []byte("rules"), git)
		b, _ := os.ReadFile(filepath.Join(root, file))
		if (mode == "ok") != (err == nil) || strings.Contains(string(b), "- example") != (mode == "ok") || pulled != (mode != "dirty" && mode != "different") {
			t.Fatal(mode, err, string(b))
		}
	}
}
