package devflow

import (
	"context"
	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"slices"
	"strings"
	"testing"
)

func TestReadToolsNeverExpandsParentAccess(t *testing.T) {
	readTools := func(active []string) []string {
		return policy.Defaults().Resolve(roles.Architect, active, "", "", "").Tools
	}
	if got := readTools([]string{"mcp__docs__read", "write", "read", "read", "bash", "codemode", "find"}); !slices.Equal(got, []string{"find", "read"}) {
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
	c.flow = roles.New(trace.New("", "test"))
	c.scope = key
	for _, field := range []*string{&key.parent, &key.cwd, &key.model, &key.provider, &key.thinking, &key.tools, &key.config} {
		original := *field
		*field = "changed"
		if c.matches(key) {
			t.Fatal("scope change reused child sessions")
		}
		*field = original
	}
	if !c.matches(key) {
		t.Fatal("lost scope")
	}
	c.reset()
	if c.matches(key) {
		t.Fatal("reset reused workflow")
	}
}

func TestQueueReservesSummarySpaceBeforeDispatch(t *testing.T) {
	w := work{flow: roles.New(trace.New("", "test"))}
	defer w.flow.Close()
	if err := w.flow.Share(strings.Repeat("x", roles.MaxSharedBytes-handoffBudget)); err != nil {
		t.Fatal(err)
	}
	input := `[{"role":"developer-test","task":"a","check":"ok"},{"role":"docs-commit","task":"b","check":"ok"}]`
	if err := w.handle(context.Background(), sdk.Context{}, "queue", input, nil); err == nil || w.record.Plan.Current() != nil {
		t.Fatal("accepted oversized queue")
	}
	plan, err := queue.Decode("", `[{"role":"developer-test","task":"a","check":"ok"}]`)
	if err != nil {
		t.Fatal(err)
	}
	w.record.Plan = plan
	if err = w.handle(context.Background(), sdk.Context{}, "share", "x", nil); err == nil {
		t.Fatal("manual share used reserved handoff space")
	}
	if err = w.flow.CheckSpace(handoffBudget); err != nil {
		t.Fatal(err)
	}
}
