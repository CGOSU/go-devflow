package guard

import "testing"

func TestEditGuard(t *testing.T) {
	if blocked, _ := CheckEditArgs(map[string]any{"path": "a.go", "offset": 1, "limit": 20}); !blocked {
		t.Fatal("offset/limit on edit must be blocked")
	}
	if blocked, _ := CheckEditArgs(map[string]any{"path": "a.go", "edits": []any{}}); blocked {
		t.Fatal("valid path without read args should pass")
	}
	if got := ClassifyEditError("Found 3 occurrences of foo in a.go. Each oldText must be unique."); got == "" {
		t.Fatal("expected duplicate match classification")
	}
	if got := ClassifyEditError("edits[0] and edits[1] overlap in a.go. Merge them into one edit"); got == "" {
		t.Fatal("expected overlap classification")
	}
}

func TestLoopTracker(t *testing.T) {
	var l LoopTracker
	for i := 1; i <= 6; i++ {
		hint, stop := l.ObserveRead("read", "in1", "out1")
		if i == 3 && (hint == "" || stop) {
			t.Fatalf("step 3 should hint without stopping: hint=%q stop=%v", hint, stop)
		}
		if i == 6 && !stop {
			t.Fatal("step 6 should request stop")
		}
	}

	l.Reset()
	for i := 1; i <= 3; i++ {
		hint := l.ObserveToolError("edit", "foo.go", Digest(i), Digest(i))
		if i < 3 && hint != "" {
			t.Fatalf("unexpected early hint at %d", i)
		}
		if i == 3 && hint != HintRepeatedEdit {
			t.Fatalf("expected edit hint on 3rd failure, got %q", hint)
		}
	}
	l.ObserveNonReadSuccess()
	if hint := l.ObserveToolError("edit", "foo.go", "x", "y"); hint != "" {
		t.Fatal("success should reset error streak")
	}

	for i := 1; i <= 6; i++ {
		hint, stop := l.ObserveStatusPoll("same-state")
		if i == 3 && (hint == "" || stop) {
			t.Fatalf("status poll 3 should hint only")
		}
		if i == 6 && !stop {
			t.Fatal("status poll 6 should stop")
		}
	}
}
