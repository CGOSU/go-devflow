package policy

import (
	"os"
	"path/filepath"
	"testing"

	"devflow/internal/roles"
)

func TestInitLoadAndBackwardCompat(t *testing.T) {
	dir := t.TempDir()
	// Without .devflow.json, defaults are ready for immediate use.
	def, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if def.Version != SchemaV2 || def.Mode() != WorkflowAuto || !def.PreviewEnabled() {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	if err := Init(dir); err == nil {
		t.Fatal("expected second Init to refuse overwriting")
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Version != SchemaV2 || loaded.Roles[roles.Architect].Thinking != "auto" {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}

	// Backward compatibility with version 1 .devflow.json
	v1Dir := t.TempDir()
	v1 := `{"version":1,"persist":true,"sol":{"observationPack":false},"roles":{"architect":{"model":"openai/gpt-5","thinking":"high","tools":["read"]},"developer-test":{"thinking":"medium","tools":["read","edit"]},"docs-commit":{"thinking":"low","tools":["read"]}}}`
	if err := os.WriteFile(filepath.Join(v1Dir, Filename), []byte(v1), 0600); err != nil {
		t.Fatal(err)
	}
	c1, err := Load(v1Dir)
	if err != nil {
		t.Fatalf("load v1 failed: %v", err)
	}
	if c1.PreviewEnabled() {
		t.Fatal("expected v1 sol.observationPack=false to be preserved")
	}
	if c1.Roles[roles.Architect].Model != "openai/gpt-5" || c1.Roles[roles.Architect].Thinking != "high" {
		t.Fatalf("unexpected v1 role mapping: %+v", c1.Roles[roles.Architect])
	}
}

func TestGuardToolCallBoundaries(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "main.go"), filepath.Join(dir, "doc.md")); err != nil {
		t.Fatal(err)
	}

	// Architect is strictly read-only + planning
	if blocked, _ := GuardToolCall(dir, roles.Architect, "read", map[string]any{"path": "main.go"}); blocked {
		t.Fatal("architect should be allowed to read")
	}
	if blocked, _ := GuardToolCall(dir, roles.Architect, ToolResearch, map[string]any{"task": "check"}); blocked {
		t.Fatal("architect should be allowed to use devflow_research")
	}
	if blocked, _ := GuardToolCall(dir, roles.Architect, "edit", map[string]any{"path": "README.md"}); !blocked {
		t.Fatal("architect must not edit files")
	}
	if blocked, _ := GuardToolCall(dir, roles.Architect, "bash", map[string]any{"command": "ls"}); !blocked {
		t.Fatal("architect must not run bash")
	}
	if blocked, _ := GuardToolCall(dir, roles.Architect, ToolTaskWorkflow, map[string]any{"action": "plan"}); blocked {
		t.Fatal("architect should be allowed to plan")
	}
	if blocked, _ := GuardToolCall(dir, roles.Architect, ToolTaskWorkflow, map[string]any{"action": "complete"}); !blocked {
		t.Fatal("architect must not call complete")
	}

	// Developer-test can edit/write/run tests, but cannot git push or plan
	if blocked, _ := GuardToolCall(dir, roles.Developer, "bash", map[string]any{"command": "go test ./..."}); blocked {
		t.Fatal("developer-test should run tests without barrier")
	}
	if blocked, _ := GuardToolCall(dir, roles.Developer, "bash", map[string]any{"command": "git push origin main"}); !blocked {
		t.Fatal("developer-test must not git push")
	}
	if blocked, _ := GuardToolCall(dir, roles.Developer, "bash", map[string]any{"command": "pig --mode rpc"}); !blocked {
		t.Fatal("developer-test must not launch nested RPC")
	}
	if blocked, _ := GuardToolCall(dir, roles.Developer, ToolTaskWorkflow, map[string]any{"action": "plan"}); !blocked {
		t.Fatal("developer-test must not call plan")
	}

	// Docs-commit can edit docs, .gitignore, .github workflows, but not source files or symlinks to source
	for _, allowed := range []string{"README.md", ".gitignore", ".github/workflows/ci.yml", "docs/notes.md"} {
		if blocked, reason := GuardToolCall(dir, roles.Docs, "edit", map[string]any{"path": allowed}); blocked {
			t.Fatalf("docs-commit should be allowed to edit %s: %s", allowed, reason)
		}
	}
	for _, forbidden := range []string{"main.go", "src/app.ts", "Makefile", "doc.md"} {
		if blocked, _ := GuardToolCall(dir, roles.Docs, "edit", map[string]any{"path": forbidden}); !blocked {
			t.Fatalf("docs-commit must be blocked from editing %s", forbidden)
		}
	}
}
