package sol

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"devflow/internal/state"
)

func TestArchiveResumeAndIsolation(t *testing.T) {
	base := t.TempDir()
	t.Setenv("DEVFLOW_STATE_DIR", filepath.Join(base, "state"))
	dir := func(project, sid, file string) string {
		t.Helper()
		path, err := state.ObservationDir(filepath.Join(base, project), sid, file)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := dir("repo", "s", "active.jsonl")
	var a Archive
	a.Open(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("opening an empty session must not create files")
	}
	body := strings.Repeat("第一行\r\n", 1024)
	preview, item, _, ok := a.Store("read", body, false)
	if !ok {
		t.Fatal("expected a private archive")
	}
	history := strings.Repeat("a", HistoryThreshold)
	old, ok := a.StoreHistory("call", "grep", history)
	if !ok {
		t.Fatal("expected an archive of a historical observation")
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{path, filepath.Join(path, slotName(0))} {
			if info, err := os.Stat(name); err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatalf("missing or public archive: %s", name)
			}
		}
	}
	for _, other := range []string{"", dir("repo", "s", "copy.jsonl"), dir("repo", "other", "active.jsonl"), dir("other", "s", "active.jsonl")} {
		a.Open(other)
		if _, found := a.MatchPreview("read", preview); found {
			t.Fatal("different session matched an archive")
		}
		if _, err := a.Lookup(Query{Action: "recall", ID: old.ID}); err == nil {
			t.Fatal("different session recalled an archive")
		}
	}
	a.Open(path)
	if restored, ok := a.MatchPreview("read", preview); !ok || restored.ID != item.ID || restored.text != body {
		t.Fatalf("lost preview %q after restart", item.ID)
	}
	if _, ok := a.MatchPreview("bash", preview); ok {
		t.Fatal("preview attributed to another tool")
	}
	if _, ok := a.MatchPreview("read", preview+"forged"); ok {
		t.Fatal("changed preview matched")
	}
	if restored, ok := a.StoreHistory("call", "grep", history); !ok || restored.ID != old.ID || len(a.items) != 2 {
		t.Fatal("replay changed the id or duplicated an observation")
	}
	result, err := a.Lookup(Query{Action: "recall", ID: old.ID})
	if err != nil || result.(map[string]any)["text"] != history {
		t.Fatal("lost archived historical result")
	}
}

func TestResumeReadBelowNewThreshold(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "observations")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const key = "preview-legacy"
	body := strings.Repeat("x", 8<<10)
	id := observationID(key, "read", body)
	if err := os.WriteFile(filepath.Join(dir, slotName(0)), []byte(id+"\n"+key+"\nread\n"+body), 0600); err != nil {
		t.Fatal(err)
	}
	var a Archive
	a.Open(dir)
	if _, ok := a.MatchPreview("read", PreviewText(body, id, "read")); !ok {
		t.Fatal("lost historical preview after threshold change")
	}
	got, err := a.Lookup(Query{Action: "recall", ID: id})
	if err != nil || got.(map[string]any)["text"] != body {
		t.Fatal("old preview no longer recallable")
	}
}

func TestArchiveDamageAndUnavailableStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "observations")
	var a Archive
	a.Open(dir)
	body := strings.Repeat("a", 12<<10)
	preview, bad, _, ok := a.Store("read", body, false)
	if !ok {
		t.Fatal("missing preview")
	}
	_, good, _, ok := a.Store("bash", body, false)
	if !ok {
		t.Fatal("missing second preview")
	}
	name := filepath.Join(dir, slotName(0))
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(name, info.Size()-1); err != nil {
		t.Fatal(err)
	}
	a.Open(dir)
	if _, ok := a.MatchPreview("read", preview); ok {
		t.Fatal("accepted damaged preview")
	}
	if _, err := a.Lookup(Query{Action: "recall", ID: bad.ID}); err == nil {
		t.Fatal("accepted damaged record")
	}
	if _, err := a.Lookup(Query{Action: "recall", ID: good.ID}); err != nil {
		t.Fatal(err)
	}
	a.Open(name) // Not a directory.
	if _, _, _, ok := a.Store("read", body, false); ok {
		t.Fatal("published a preview despite persistence failure")
	}
	if _, ok := a.StoreHistory("call", "read", body); ok {
		t.Fatal("published a history reference despite persistence failure")
	}
}

func TestArchiveRefusesSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may require a privileged Windows token")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "session")
	var a Archive
	a.Open(dir)
	body := strings.Repeat("a", 12<<10)
	preview, _, _, ok := a.Store("read", body, false)
	if !ok {
		t.Fatal("missing preview")
	}
	link := filepath.Join(base, "other")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	a.Open(link)
	if _, ok := a.MatchPreview("read", preview); ok {
		t.Fatal("read through a linked session directory")
	}
	if _, ok := a.StoreHistory("call", "read", body); ok {
		t.Fatal("wrote through a linked session directory")
	}
}

func TestStoreHistoryValidationAndCapacity(t *testing.T) {
	var a Archive
	text := strings.Repeat("x", HistoryThreshold)
	for _, tool := range []string{"", "bash", "write", "devflow_obs"} {
		if _, ok := a.StoreHistory("call", tool, text); ok {
			t.Fatalf("archived %q", tool)
		}
	}
	if _, ok := a.StoreHistory("call", "read", text[1:]); ok {
		t.Fatal("archived a short result")
	}
	first, ok := a.StoreHistory("call", "read", text)
	if !ok {
		t.Fatal("missing history")
	}
	for _, tc := range []struct{ call, tool, text string }{
		{"different", "read", text}, {"call", "grep", text}, {"call", "read", text + "x"},
	} {
		if item, ok := a.StoreHistory(tc.call, tc.tool, tc.text); !ok || item.ID == first.ID {
			t.Fatal("different result has same reference")
		}
	}
	a.bytes = maxArchiveBytes * 3 / 4
	if _, ok := a.StoreHistory("new", "find", text); ok {
		t.Fatal("historical reads used the space reserved for new previews")
	}
	if _, _, _, ok := a.Store("read", strings.Repeat("x", 12<<10), false); !ok {
		t.Fatal("new preview could not use reserved space")
	}
	a.bytes = maxArchiveBytes
	if item, ok := a.StoreHistory("call", "read", text); !ok || item.ID != first.ID {
		t.Fatal("existing reference cannot be reused when full")
	}
}
