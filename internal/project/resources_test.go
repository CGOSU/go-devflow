package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"devflow/internal/roles"
)

func agentHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PIG_EXT_HOST_INFO", "")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "pi"))
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(home, "pig"))
	t.Setenv("DEVFLOW_SKILL_CONFIG", "")
	if err := os.Unsetenv("DEVFLOW_SKILL_CONFIG"); err != nil {
		t.Fatal(err)
	}
	return home
}

func namesOf(skills []Skill) []string {
	var names []string
	for _, s := range skills {
		names = append(names, s.Name)
	}
	return names
}

func TestUserSkills(t *testing.T) {
	root, home := t.TempDir(), agentHome(t)
	const guide = "pig/git/github.com/CGOSU/pi-skill-config/"
	const adapter = "pi/git/github.com/example/adapter/"
	put(t, home, "pig/settings.json", `{"packages":[{"source":"git:https://github.com/CGOSU/pi-skill-config.git","skills":["./SKILL.md"]}]}`)
	put(t, home, guide+"SKILL.md", "---\nname: skill-config\ndescription: guide\n---\n")
	put(t, home, guide+"references/catalog.json", `{"version":1,"resources":[{"id":"adapter","kind":"extension","source":"git:github.com/example/adapter","names":["mcp-*"]}]}`)
	put(t, home, "pi/settings.json", `{"packages":[{"source":"git:git@github.com:example/adapter.git","skills":["skills/**","!**/mcp-ignore/**"]}]}`)
	put(t, home, adapter+"package.json", `{"pi":{"skills":["./skills"]}}`)
	for _, name := range []string{"mcp-scripting", "mcp-ignore", "unlisted"} {
		put(t, home, adapter+"skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: test\n---\n")
	}
	put(t, home, ".agents/skills/shared/SKILL.md", "---\nname: shared\ndescription: shared\n---\n")
	put(t, home, "pi/skills/personal/SKILL.md", "---\nname: personal\ndescription: enabled\n---\n")
	put(t, home, "pig/skills/manual/SKILL.md", "---\nname: manual\ndescription: test\ndisable-model-invocation: true\n---\n")
	put(t, home, "pi/skills/pi-init-role-routing/SKILL.md", "---\nname: pi-init-role-routing\ndescription: test\n---\n")
	host := []Skill{{Name: "shared", Path: "/host/SKILL.md", Source: "PiG"}}
	inv := Discover(root, host, true)
	if got := namesOf(inv.Skills); !slices.Equal(got, []string{"mcp-scripting", "personal", "shared", "skill-config"}) || inv.Skills[2].Path != host[0].Path {
		t.Fatalf("unexpected skills %v, problem %q", inv.Skills, inv.Problem)
	}
	put(t, home, "pi/settings.json", `{"packages":[{"source":"git:github.com/example/adapter","skills":[]}],"skills":["!**/personal/**"]}`)
	if got := namesOf(Discover(root, nil, true).Skills); !slices.Equal(got, []string{"shared", "skill-config"}) {
		t.Fatalf("disabled skill restored: %v", got)
	}
	put(t, home, "pi/settings.json", `{"packages":[]}`)
	if got := namesOf(Discover(root, nil, true).Skills); slices.Contains(got, "mcp-scripting") {
		t.Fatal("unregistered package enabled")
	}
}

func TestSkillRecommendation(t *testing.T) {
	inv := Inventory{Project: Project{Languages: []string{"go"}}, Skills: []Skill{{Name: "golang-code-style"}, {Name: "golang-testing"}, {Name: "ts-lint"}}}
	if got := namesOf(inv.Select(roles.Developer, "修复测试")); !slices.Equal(got, []string{"golang-code-style", "golang-testing"}) {
		t.Fatal(got)
	}
	if got := namesOf(inv.Select(roles.Docs, "修复测试")); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestKnowledgeCandidates(t *testing.T) {
	home := agentHome(t)
	root := filepath.Join(home, "pi/git/github.com/CGOSU/knowledge")
	put(t, root, "package.json", `{"pi":{"extensions":["./extensions/knowledge-index.ts"],"skills":[]}}`)
	put(t, root, "extensions/knowledge-index.ts", "")
	const source = "git:git@github.com:CGOSU/knowledge.git"
	for _, cfg := range []string{
		`{"packages":[{"source":"` + source + `","extensions":[]}]}`,
		`{"packages":[{"source":"` + source + `","autoload":false}]}`,
		`{"packages":[{"source":"` + source + `","extensions":["!**/knowledge-index.ts"]}]}`,
		`{"packages":["` + source + `"],"extensions":["!**/knowledge-index.ts"]}`,
		`{"packages":["git:github.com/other/knowledge"]}`,
	} {
		put(t, home, "pi/settings.json", cfg)
		if got := KnowledgeCandidates(); len(got) != 0 {
			t.Fatalf("unexpected candidate for %s: %v", cfg, got)
		}
	}
	put(t, home, "pi/settings.json", `{"packages":[{"source":"`+source+`","autoload":false,"extensions":["./extensions/knowledge-index.ts"]}]}`)
	if !slices.Equal(KnowledgeCandidates(), []string{root}) {
		t.Fatal("explicitly enabled index missing")
	}
	b, _ := json.Marshal(map[string][]string{"packages": {root}})
	put(t, home, "pi/settings.json", string(b))
	if !slices.Equal(KnowledgeCandidates(), []string{root}) {
		t.Fatal("local registration missing")
	}
}

func TestUserSkillPaths(t *testing.T) {
	home, root := agentHome(t), t.TempDir()
	t.Setenv("DEVFLOW_PROJECT_SKILLS", "1")
	put(t, home, "pi/settings.json", `{"skills":["./selected"]}`)
	put(t, home, "pi/selected/SKILL.md", "---\nname: selected\ndescription: local\n---\n")
	put(t, home, "pi/skills/ignored/SKILL.md", "---\nname: ignored\ndescription: ignored\n---\n")
	put(t, home, "pi/skills/.ignore", "ignored/\n")
	for _, pair := range []struct{ dir, name string }{
		{home, "shared"}, {root, "project"},
	} {
		put(t, home, "external/"+pair.name+"/SKILL.md", "---\nname: "+pair.name+"\ndescription: linked\n---\n")
		parent := filepath.Join(pair.dir, ".agents/skills")
		if err := os.MkdirAll(parent, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "external", pair.name), filepath.Join(parent, pair.name)); err != nil {
			t.Skip(err)
		}
	}
	if got := namesOf(Discover(root, nil, true).Skills); !slices.Equal(got, []string{"selected", "shared"}) {
		t.Fatal(got)
	}
}
