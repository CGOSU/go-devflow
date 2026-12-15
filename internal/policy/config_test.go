package policy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"devflow/internal/roles"
	"devflow/internal/sol"
)

func TestEfficiencyDefaults(t *testing.T) {
	c := Defaults()
	if c.Efficiency().ObservationPack {
		t.Fatal("implicit memory mode changed")
	}
	c.Persist = true
	fp := c.Fingerprint()
	eff := c.Efficiency()
	if !eff.ObservationPack || !eff.Compact || !eff.Reducer || !eff.ActionFusion || eff.ReducerModel != "" || c.Fingerprint() != fp {
		t.Fatal("legacy defaults")
	}
	c.Sol = &sol.Config{}
	eff = c.Efficiency()
	if eff.ObservationPack || eff.Compact || eff.Reducer || eff.ActionFusion || c.Fingerprint() == fp {
		t.Fatal("opt-out ignored")
	}
}

func TestInitAndNarrow(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	if Init(dir) == nil {
		t.Fatal("overwrote project config")
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	active := []string{"read", "edit", "bash", "codemode", "unexpected"}
	p := cfg.Resolve(roles.Architect, active, "x", "y", "low")
	if !slices.Equal(p.Tools, []string{"codemode", "read"}) || Effort(roles.Architect, p.Thinking, "") != "high" {
		t.Fatal(p)
	}
	dev := cfg.Resolve(roles.Developer, active, "x", "y", "low")
	if slices.Contains(dev.Tools, "write") || !slices.Contains(dev.Tools, "edit") {
		t.Fatal(dev)
	}
	cfg.Model = "p/default"
	if cfg.Resolve(roles.Docs, nil, "a", "b", "").Model != "p/default" {
		t.Fatal("global model selection")
	}
	if Allowed(roles.Architect, "mcp__a__read") || Allowed(roles.Docs, "mcp__a__read") || Allowed(roles.Developer, "mcp__a__*") {
		t.Fatal("unbounded MCP")
	}
}

func TestWriteScope(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "code.go")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, filepath.Join(dir, "alias.md")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias.md", "../escape.md", "src/code.go", "other/README.md", ".git/hooks/foo.md", "AGENTS.md", ".devflow.json", "./other/README.md", "folder/../guide.md"} {
		if _, err := Target(dir, roles.Docs, name); err == nil {
			t.Error(name)
		}
	}
	for _, r := range []roles.Role{roles.Docs, roles.Developer} {
		if _, err := Target(dir, r, "docs/guide.md"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Target(dir, roles.Architect, "docs/guide.md"); err == nil {
		t.Fatal("architect write")
	}
}
