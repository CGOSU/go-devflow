package sol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func (a *Archive) Add(tool, raw string) string {
	shown := a.Stage("call", tool, raw, nil)
	a.Settle("call", tool, shown, true)
	return shown
}

func TestPreviewRoundTrip(t *testing.T) {
	var a Archive
	raw := "开始" + strings.Repeat("字", 2100) + "\n" + strings.Repeat("错误：❌\n", 10) + strings.Repeat("很长的行", 190) + "exit code 2\n" + strings.Repeat("😀", 1240) + "结束"
	shown := a.Add("read", raw)
	if !utf8.ValidString(shown) || len(shown) > PreviewLimit || !strings.HasSuffix(shown, "结束") {
		t.Fatal("preview budget or tail")
	}
	for _, token := range []string{"开始", "错误：❌", "exit code 2", "devflow_obs_recall", "devflow_obs_search"} {
		if !strings.Contains(shown, token) {
			t.Fatal(token)
		}
	}
	id := a.items[0].ID
	var original strings.Builder
	for offset := 0; ; {
		v, err := a.Lookup(Recall, fmt.Appendf(nil, `{"id":%q,"offset":%d}`, id, offset))
		if err != nil {
			t.Fatal(err)
		}
		page := v.(map[string]any)
		part := page["text"].(string)
		if len(part) > 4096 || !utf8.ValidString(part) {
			t.Fatal("page")
		}
		original.WriteString(part)
		offset = page["nextOffset"].(int)
		if page["eof"].(bool) {
			break
		}
	}
	if original.String() != raw {
		t.Fatal("lossy recall")
	}
	var hits int
	for offset := 0; ; {
		v, err := a.Lookup(Search, fmt.Appendf(nil, `{"id":%q,"offset":%d,"query":"错误"}`, id, offset))
		if err != nil {
			t.Fatal(err)
		}
		page := v.(map[string]any)
		for _, m := range page["matches"].([]map[string]any) {
			hits++
			if m["line"] != hits+1 || !strings.HasPrefix(raw[m["offset"].(int):], "错误") {
				t.Fatal(m)
			}
		}
		offset = page["nextOffset"].(int)
		if page["eof"].(bool) {
			break
		}
	}
	if hits != 10 {
		t.Fatal(hits)
	}
	for _, q := range []string{`"offset":1`, `"offset":-1`, `"offset":1.2`, `"offset":90000`, `"query":""`, `"query":"\n"`} {
		if _, err := a.Lookup(Search, json.RawMessage(fmt.Sprintf(`{"id":%q,%s}`, id, q))); err == nil {
			t.Fatal(q)
		}
	}
	if _, err := new(Archive).Lookup(Recall, fmt.Appendf(nil, `{"id":%q}`, id)); err == nil {
		t.Fatal("escaped scope")
	}
}

func TestStageRequiresUniqueSuccess(t *testing.T) {
	var a Archive
	var b Batch
	raw := strings.Repeat("x", 10000)
	a.Capture(&b, "read", raw)
	shown := a.Stage("a", "codemode", raw, &b)
	if len(a.items) != 0 || shown == raw {
		t.Fatal("staged item visible or missing preview")
	}
	if a.Stage("a", "read", raw, nil) != raw {
		t.Fatal("ambiguous receipt")
	}
	a.Settle("a", "codemode", shown+"changed", true)
	a.Settle("a", "codemode", shown, true)
	shown = a.Stage("b", "read", raw, nil)
	a.Settle("b", "read", shown, false)
	if a.bytes != 0 || len(a.items) != 0 {
		t.Fatal("accepted unconfirmed text")
	}
	shown = a.Stage("c", "codemode", raw, &b)
	stats := a.Settle("c", "codemode", shown, true)
	if stats.Nested != 1 || stats.Shown != len(shown) || len(a.items) != 2 {
		t.Fatal(stats)
	}
	if a.Settle("c", "codemode", shown, true) != (PreviewUsage{}) {
		t.Fatal("replay")
	}
}

func TestArchitectPreviewBoundary(t *testing.T) {
	a := Archive{Architect: true}
	for _, n := range []int{6<<10 + 1, 8 << 10, 8<<10 + 1} {
		s := strings.Repeat("字", n/3) + strings.Repeat("a", n%3)
		shown := a.Add("read", s)
		var batch Batch
		a.Capture(&batch, "read", s)
		want := n > 8<<10
		if !utf8.ValidString(shown) || (shown != s) != want || (len(batch.items) > 0) != want {
			t.Fatal(n)
		}
	}
}

func TestPreviewBounds(t *testing.T) {
	var a Archive
	for _, size := range []int{6 << 10, 6<<10 + 1, PreviewLimit, PreviewLimit + 1, ArchiveLimit, ArchiveLimit + 1} {
		s := strings.Repeat("a", size)
		if (a.Add("read", s) != s) != (size > 6<<10 && size <= ArchiveLimit) {
			t.Fatal(size)
		}
	}
	a.bytes = 16 << 20
	raw := strings.Repeat("z", PreviewLimit+1)
	if a.Add("read", raw) != raw {
		t.Fatal("dead link")
	}
}
