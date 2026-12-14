package trace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTraceRotationAndFailure(t *testing.T) {
	dir := t.TempDir()
	l := New(dir, "test")
	l.Write(Event{Event: "first"})
	if err := os.Truncate(l.file, maxSize); err != nil {
		t.Fatal(err)
	}
	l.Write(Event{Event: "second"})
	if _, err := os.Stat(l.file + ".1"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(l.file)
	var r record
	if err != nil || json.Unmarshal(data, &r) != nil || r.Seq != 2 || r.Event.Event != "second" {
		t.Fatal(err, string(data))
	}
	if err = os.Remove(l.file); err != nil {
		t.Fatal(err)
	}
	l.Write(Event{Event: "third"})
	if !l.failed {
		t.Fatal("missing file should disable the log")
	}
}

func TestReadObservationDoesNotPersistInput(t *testing.T) {
	log := New(t.TempDir(), "test")
	input := map[string]any{"path": "sensitive-path"}
	content := []any{map[string]any{"type": "text", "text": "sensitive-body"}}
	var a, b, c Event
	log.ReadInput(&a, input)
	log.ReadResult(&a, content)
	log.ReadInput(&b, input)
	New(t.TempDir(), "test").ReadInput(&c, input)
	if a.FileKey == "" || a.TextKey == "" || a.FileKey != b.FileKey || a.FileKey == c.FileKey {
		t.Fatal("unexpected fingerprint scope")
	}
	log.Write(a)
	raw, err := os.ReadFile(log.file)
	if err != nil || strings.Contains(string(raw), "sensitive") {
		t.Fatal("unexpected log contents", err)
	}
}

func TestLogUnavailable(t *testing.T) {
	disabled := New("", "test")
	disabled.Write(Event{})
	if disabled.seq != 0 {
		t.Fatal("disabled log recorded data")
	}
	dir := filepath.Join(t.TempDir(), "regular")
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	log := New(dir, "test")
	log.Write(Event{})
	if !log.failed {
		t.Fatal("expected a write failure")
	}
}
