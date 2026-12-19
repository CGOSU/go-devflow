package sol

import (
	"strings"
	"testing"
)

func TestArchiveStoreAndLookup(t *testing.T) {
	var a Archive

	// Below 6 KiB should not archive for developer
	small := strings.Repeat("a", PreviewThreshold)
	if _, _, _, ok := a.Store("read", small, false); ok {
		t.Fatal("exact threshold should not archive")
	}

	// Between 6 KiB and 8 KiB: archives for developer, not for architect
	mid := strings.Repeat("x", PreviewThreshold+128)
	if _, _, _, ok := a.Store("read", mid, true); ok {
		t.Fatal("architect threshold is 8 KiB")
	}

	body := strings.Repeat("header line\n", 400) +
		"fatal: boom at module.go:42\n" +
		"exit code 1\n" +
		strings.Repeat("trailer line\n", 400)
	preview, item, usage, ok := a.Store("bash", body, false)
	if !ok {
		t.Fatal("expected large bash output to archive")
	}
	if !strings.Contains(preview, item.ID) || !strings.Contains(preview, "fatal: boom at module.go:42") || !strings.Contains(preview, "exit code 1") {
		t.Fatalf("preview missing expected excerpts:\n%s", preview)
	}
	if !strings.Contains(preview, "省≈") || !strings.Contains(preview, "tok (-") || !strings.Contains(preview, "KiB →") {
		t.Fatalf("preview header missing token savings summary:\n%s", preview)
	}
	if usage.Original != len(body) || usage.Shown != len(preview) || usage.Shown >= usage.Original {
		t.Fatalf("unexpected usage: %+v", usage)
	}

	// List
	listed, err := a.Lookup(Query{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	items := listed.(map[string]any)["items"].([]Item)
	if len(items) != 1 || items[0].ID != item.ID {
		t.Fatalf("unexpected list result: %+v", listed)
	}

	// Search
	found, err := a.Lookup(Query{Action: "search", ID: item.ID, Query: "module.go:42"})
	if err != nil {
		t.Fatal(err)
	}
	matches := found.(map[string]any)["matches"].([]map[string]any)
	if len(matches) != 1 {
		t.Fatalf("expected 1 match, got %+v", found)
	}
	off := matches[0]["offset"].(int)

	// Recall at matched offset
	recalled, err := a.Lookup(Query{Action: "recall", ID: item.ID, Offset: off})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(recalled.(map[string]any)["text"].(string), "module.go:42") {
		t.Fatalf("unexpected recall text: %+v", recalled)
	}

	// Reset clears archive
	a.Reset()
	if _, err := a.Lookup(Query{Action: "recall", ID: item.ID}); err == nil {
		t.Fatal("expected lookup after Reset to fail")
	}
}
