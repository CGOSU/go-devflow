package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, dir, file, value string) {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestMise(t *testing.T) {
	root := t.TempDir()
	put(t, root, "mise.toml", "[task_config]\nincludes=['scripts/tasks.toml']\n[tasks.dev]\nrun='echo secret'")
	put(t, root, "scripts/tasks.toml", "[check]\nhide=true\ndepends=['check:api']\n['check:changed']\nrun='node check'\n['test:api']\ndir='api'\nrun='go test'\n[fix]\nrun='fix'")
	put(t, root, "api/go.mod", "module api\nrequire github.com/test/pkg v1.2.3")
	put(t, root, "package.json", `{"scripts":{"build":"tsc"}}`)
	p := Inspect(root)
	if len(p.Languages) != 2 || !p.Tasks["check"].Hide || !p.Dependencies["github.com/test/pkg"] || strings.Contains(p.Summary(), "secret") {
		t.Fatal(p)
	}
	for _, cmd := range []string{"mise run check", "mise run check:changed", "mise run test:api ./pkg"} {
		covers, ok := MiseCheck(root, cmd)
		if !ok || !covers("api/pkg/a.go") || strings.Contains(cmd, "test:api") && covers("admin/a.ts") {
			t.Fatal(cmd, p)
		}
	}
	for _, cmd := range []string{"mise run check:changed --preview", "mise run check -n", "mise run check :: dev", "mise run test:api && echo ok", "mise run fix", "mise run test:unknown", "mise run check\necho ok"} {
		if _, ok := MiseCheck(root, cmd); ok {
			t.Fatal(cmd)
		}
	}
}

func TestSkillFiltering(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PIG_EXT_HOST_INFO", "")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "pi"))
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(root, "pig"))
	t.Setenv("DEVFLOW_PROJECT_SKILLS", "1")
	t.Setenv("DEVFLOW_SKILL_CONFIG", filepath.Join(root, "guide"))
	put(t, root, "guide/SKILL.md", "---\nname: skill-config\ndescription: test\n---\n")
	put(t, root, "guide/references/catalog.json", `{"version":1,"resources":[{"id":"x","kind":"skill","source":"git:github.com/org/example","language":"go","dependency":"example.com/db","names":["golang-*"]}]}`)
	put(t, root, "package.json", `{"pi":{"skills":["SKILL.md"]}}`)
	put(t, root, ".agents/skills/postgres-local/SKILL.md", "---\nname: postgres-local\n---\n")
	put(t, root, ".agents/skills/secret/SKILL.md", "---\nname: secret\ndisable-model-invocation: true\n---\n")
	inv := Discover(root, nil, true)
	if len(inv.Skills) != 2 || inv.Skills[0].Name != "postgres-local" || inv.Skills[1].Name != "skill-config" || len(inv.Languages) != 0 || inv.Catalog.Resources[0].Matches(inv.Project) {
		t.Fatal(inv)
	}
	if len(Discover(root, nil, false).Skills) != 0 {
		t.Fatal("no-skills bypassed")
	}
	put(t, root, "api/go.mod", "module example\nrequire example.com/db v1.0.3")
	inv = Discover(root, nil, true)
	if !inv.Catalog.Resources[0].Matches(inv.Project) {
		t.Fatal(inv)
	}
	put(t, root, ".pig/settings.json", `{"skills":["!**/postgres-local/**"]}`)
	if skills := Discover(root, nil, true).Skills; len(skills) != 1 || skills[0].Name != "skill-config" {
		t.Fatal("filter should only remove postgres-local", skills)
	}
	put(t, root, "guide/references/catalog.json", `{"version":1,"resources":[]}`)
	if _, err := LoadCatalog(filepath.Join(root, "guide")); err == nil {
		t.Fatal("empty catalog accepted")
	}
}
