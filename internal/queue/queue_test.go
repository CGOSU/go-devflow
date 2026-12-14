package queue

import (
	"devflow/internal/roles"
	"testing"
)

func TestEvidenceIsBoundToCurrentAttempt(t *testing.T) {
	p, err := Decode("example", `[{"role":"developer-test","task":"write","check":"tests","require":["change","shell"]},{"role":"docs-commit","task":"docs","check":"README"}]`)
	if err != nil {
		t.Fatal(err)
	}
	done := `{"status":"complete","summary":"done"}`
	if p.Finish(done, []string{"c1:flow_write"}) == nil {
		t.Fatal("unbound finish")
	}
	if err = p.Begin(); err != nil {
		t.Fatal(err)
	}
	if p.Finish(done, []string{"c1:flow_write"}) == nil || p.Index != 0 || p.Phase != Blocked {
		t.Fatal("missing shell")
	}
	if err = p.Continue(false); err != nil {
		t.Fatal(err)
	}
	if err = p.Begin(); err != nil {
		t.Fatal(err)
	}
	if len(p.Current().Evidence) != 0 || p.Current().Attempt != 2 {
		t.Fatal("stale receipts")
	}
	if err = p.Finish(done, []string{"c1:flow_edit", "c2:flow_bash"}); err != nil {
		t.Fatal(err)
	}
	if p.Current().Role != roles.Docs || p.Index != 1 {
		t.Fatal("task transition")
	}
	if err = p.Begin(); err != nil {
		t.Fatal(err)
	}
	if p.Finish(done, nil) == nil || p.Phase != Blocked {
		t.Fatal("missing evidence")
	}
}

func TestUnknownIsNotReady(t *testing.T) {
	p, _ := New("", []Step{{Task: "task", Role: roles.Developer}})
	p.Phase = Unknown
	if p.Continue(false) == nil || p.Begin() == nil {
		t.Fatal("unconfirmed retry")
	}
	if p.Continue(true) != nil || p.Begin() != nil {
		t.Fatal("explicit retry failed")
	}
}

func TestRejectInvalidPlan(t *testing.T) {
	for _, input := range []string{"[]", "invalid", `[{"role":"developer-test","task":"X","check":"Y","requires":["change"]}]`, `[{"role":"architect","task":"X","check":"Y"}]`, `[{"role":"developer-test","task":"X"}]`, `[{"role":"docs-commit","task":"X","check":"Y","require":["shell"]}]`} {
		if _, err := Decode("", input); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}
