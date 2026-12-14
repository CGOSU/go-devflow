package devflow

import (
	"slices"
	"testing"
)

func TestReadToolsNeverExpandsParentAccess(t *testing.T) {
	if got := readTools([]string{"mcp__docs__read", "write", "read", "read", "bash", "codemode", "find"}); !slices.Equal(got, []string{"read", "find"}) {
		t.Fatal(got)
	}
	if got := readTools(nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestScopeChangeRequiresReset(t *testing.T) {
	c := controller{runtime: "test"}
	t.Setenv("DEVFLOW_TRACE_DIR", "")
	key := scope{parent: "parent", cwd: "/tmp", provider: "provider", model: "model", thinking: "low", tools: "read"}
	first, err := c.workflow(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []*string{&key.parent, &key.cwd, &key.model, &key.provider, &key.thinking, &key.tools} {
		original := *field
		*field = "changed"
		if f, err := c.workflow(key); f != nil || err == nil {
			t.Fatal("scope change reused child sessions")
		}
		*field = original
	}
	if existing, err := c.workflow(key); err != nil || existing != first {
		t.Fatal("lost existing workflow")
	}
	c.reset()
	next, err := c.workflow(key)
	if err != nil || next == first {
		t.Fatal("reset did not replace workflow")
	}
	c.reset()
}
