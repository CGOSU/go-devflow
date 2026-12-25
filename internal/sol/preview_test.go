package sol

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFirstPassThresholds(t *testing.T) {
	for _, tc := range []struct {
		tool      string
		architect bool
		limit     int
	}{
		{"read", false, 10 << 10}, {"read", true, 10 << 10},
		{"grep", false, 6 << 10}, {"grep", true, 8 << 10},
		{"bash", false, 6 << 10}, {"bash", true, 8 << 10},
	} {
		var a Archive
		body := strings.Repeat("x", tc.limit)
		if _, _, _, ok := a.Store(tc.tool, body, tc.architect); ok {
			t.Errorf("%+v: shortened at threshold", tc)
		}
		if _, _, _, ok := a.Store(tc.tool, body+"x", tc.architect); !ok {
			t.Errorf("%+v: missing preview above threshold", tc)
		}
	}
}

func TestRecallPagesPreserveUTF8(t *testing.T) {
	var a Archive
	const page = 16 << 10
	body := strings.Repeat("a", page-1) + "界" + strings.Repeat("b", page)
	_, item, _, ok := a.Store("read", body, false)
	if !ok {
		t.Fatal("missing archive")
	}
	offset := 0
	for _, end := range []int{page - 1, 2*page - 1, len(body)} {
		got, err := a.Lookup(Query{Action: "recall", ID: item.ID, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		part := got.(map[string]any)
		text := part["text"].(string)
		if !utf8.ValidString(text) || text != body[offset:end] || part["nextOffset"] != end || part["eof"] != (end == len(body)) {
			t.Fatalf("bad page at %d: got %d bytes, next %v, eof %v", offset, len(text), part["nextOffset"], part["eof"])
		}
		offset = part["nextOffset"].(int)
	}
	if _, err := a.Lookup(Query{Action: "recall", ID: item.ID, Offset: page}); err == nil {
		t.Fatal("accepted offset inside UTF-8 character")
	}
}

func TestArchiveStoreAndLookup(t *testing.T) {
	var a Archive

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
