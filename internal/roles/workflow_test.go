package roles

import (
	"context"
	"errors"
	"strings"
	"testing"

	"devflow/internal/trace"
)

type fakeSession struct {
	prompts  []string
	run      func(context.Context) error
	disposed int
}

func (s *fakeSession) Prompt(ctx context.Context, task string, _ func(trace.Event)) (string, error) {
	s.prompts = append(s.prompts, task)
	if s.run != nil {
		return "", s.run(ctx)
	}
	return "answer", nil
}

func (s *fakeSession) Dispose() { s.disposed++ }

func fixture(t *testing.T) *Workflow {
	w := New(trace.New("", "test"))
	t.Cleanup(w.Close)
	return w
}

func TestRoleHistoryAndDelta(t *testing.T) {
	w := fixture(t)
	sessions := map[Role]*fakeSession{}
	open := func(role Role, _ *trace.Log) (Session, error) {
		if sessions[role] != nil {
			t.Fatal("role session recreated")
		}
		sessions[role] = &fakeSession{}
		return sessions[role], nil
	}
	run := func(r Role, task string) {
		t.Helper()
		if _, err := w.Run(t.Context(), r, task, open); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Share("one"); err != nil {
		t.Fatal(err)
	}
	run(Developer, "A")
	if got := w.LastHandoff(); got != (Handoff{To: Developer}) {
		t.Fatal(got)
	}
	run(Docs, "B")
	if got := w.LastHandoff(); got != (Handoff{From: Developer, To: Docs}) {
		t.Fatal(got)
	}
	if err := w.Share("two"); err != nil {
		t.Fatal(err)
	}
	run(Developer, "C")
	run(Architect, "D")
	run(Developer, "E")
	dev := sessions[Developer].prompts
	if !strings.Contains(dev[0], "one") || strings.Contains(dev[1], "one") || !strings.Contains(dev[1], "two") || dev[2] != "E" {
		t.Fatal(dev)
	}
	if p := sessions[Architect].prompts[0]; !strings.Contains(p, "one\ntwo") || strings.Contains(p, "A") {
		t.Fatal(p)
	}
	w.Close()
	w.Close()
	for _, s := range sessions {
		if s.disposed != 1 {
			t.Fatal(s.disposed)
		}
	}
	if err := w.Share("after"); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestUncertainDeliveryNeverReplayed(t *testing.T) {
	w := fixture(t)
	failure := errors.New("lost response")
	s := &fakeSession{run: func(context.Context) error { return failure }}
	open := func(Role, *trace.Log) (Session, error) { return s, nil }
	if err := w.Share("delta"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Run(t.Context(), Developer, "A", open); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := w.Run(t.Context(), Developer, "B", open); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	if len(s.prompts) != 1 || w.sessions[Developer].cursor != 0 {
		t.Fatal("replayed or acknowledged uncertain delivery")
	}
}

func TestOpenFailurePreservesUnsentDeltas(t *testing.T) {
	w := fixture(t)
	if err := w.Share("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Run(t.Context(), Architect, "A", func(Role, *trace.Log) (Session, error) { return nil, errors.New("open") }); err == nil {
		t.Fatal("missing failure")
	}
	if got := w.LastHandoff(); got != (Handoff{}) {
		t.Fatal("failed open changed route", got)
	}
	s := &fakeSession{}
	if _, err := w.Run(t.Context(), Architect, "B", func(Role, *trace.Log) (Session, error) { return s, nil }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.prompts[0], "one") {
		t.Fatal("lost delta")
	}
}

func TestCloseCancelsRunAndBlocksConcurrentDispatch(t *testing.T) {
	w := fixture(t)
	ready := make(chan struct{})
	s := &fakeSession{run: func(ctx context.Context) error { close(ready); <-ctx.Done(); return ctx.Err() }}
	open := func(Role, *trace.Log) (Session, error) { return s, nil }
	done := make(chan error, 1)
	go func() { _, err := w.Run(t.Context(), Developer, "A", open); done <- err }()
	<-ready
	if _, err := w.Run(t.Context(), Docs, "B", open); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if err := w.Share("busy"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	w.Close()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s.disposed != 1 {
		t.Fatal(s.disposed)
	}
}
