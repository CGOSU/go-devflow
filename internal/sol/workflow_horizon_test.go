package sol

import (
	"math"
	"testing"
)

func TestWorkflowHorizonUsesOnlyCompletedTasks(t *testing.T) {
	var h workflowHorizon
	h.close(message{"action": "plan", "tasks": []any{message{"id": "A"}, message{}, message{"id": "C"}}}, "", 0)
	if got, ok := h.estimate("A", 6); !ok || got != 42 {
		t.Fatal("first task should use the prior for three tasks less six replies")
	}
	done := message{"action": "complete"}
	h.close(done, "A", 10)
	for _, id := range []string{"", "A", "unknown"} {
		if _, ok := h.estimate(id, 0); ok {
			t.Fatalf("planning without an active task in the queue: %q", id)
		}
	}
	// The next two tasks average 13 replies each, including the prior.
	// An overrun of the first task must not eat into the final task.
	for _, tc := range []struct {
		elapsed int
		want    float64
	}{{0, 26}, {6, 20}, {13, 13}, {30, 13}} {
		if got, ok := h.estimate("T2", tc.elapsed); !ok || got != tc.want {
			t.Errorf("after %d replies expected %g reads, got %g, known=%t", tc.elapsed, tc.want, got, ok)
		}
	}
	h.close(done, "T2", 15)
	if got, ok := h.estimate("C", 3); !ok || math.Abs(got-32.0/3) > 1e-9 {
		t.Fatalf("expected the running mean less elapsed replies, got %g, known=%t", got, ok)
	}
	h.close(done, "C", 4)
	if _, ok := h.estimate("C", 0); ok {
		t.Fatal("a finished workflow influenced a subsequent request")
	}
}

func TestWorkflowHorizonReplan(t *testing.T) {
	var h workflowHorizon
	h.close(message{"action": "plan", "tasks": []any{message{"id": "A"}, message{"id": "B"}, message{"id": "C"}}}, "", 0)
	h.close(message{"action": "complete"}, "A", 6)
	h.close(message{"action": "replan", "tasks": []any{message{"id": "D"}}, "retainTaskIds": []any{"C"}}, "", 0)
	if got, ok := h.estimate("D", 1); !ok || got != 21 {
		t.Fatalf("replan must count D and retained C only, got %g, known=%t", got, ok)
	}
	if _, ok := h.estimate("B", 0); ok {
		t.Fatal("superseded task was retained")
	}
	h.close(message{"action": "plan", "tasks": []any{message{"id": "C"}}}, "", 0)
	if got, ok := h.estimate("C", 1); !ok || got != 15 {
		t.Fatal("new plan inherited samples from a previous workflow")
	}
}
