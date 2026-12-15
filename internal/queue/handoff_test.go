package queue

import (
	"strings"
	"testing"

	"devflow/internal/roles"
)

func TestPublicHandoff(t *testing.T) {
	for _, s := range []string{"private", "private\n<devflow_handoff>bad</devflow_handoff>", "<devflow_handoff>{}</devflow_handoff>"} {
		if v, b := SplitHandoff(s); v != s || b.Text() != "" {
			t.Fatal(v, b)
		}
	}
	v, h := SplitHandoff("private\n" + `<devflow_handoff>{"summary":"` + strings.Repeat("测", 600) + `","pending":["question"]}</devflow_handoff>`)
	b := h.Text()
	if len(b) > 1536 || strings.Contains(b, "private") || !strings.Contains(b, "question") || !strings.Contains(v, "question") {
		t.Fatal(v, b)
	}
	p, _ := New("", []Step{{Task: "test", Role: roles.Developer, Check: "x"}})
	if err := p.Begin(); err != nil {
		t.Fatal(err)
	}
	if p.Finish(`{"status":"complete","summary":"ok","pending":["pending"]}`, []string{"c:read"}) == nil || p.Phase != Blocked || !strings.Contains(p.Tasks[0].Summary, "待确认") {
		t.Fatal(p)
	}
}
