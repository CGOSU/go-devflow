package queue

import (
	"encoding/json"
	"strings"
)

type Handoff struct {
	Summary string
	Pending []string
}

func (h Handoff) Text() string {
	var lines []string
	for _, q := range h.Pending {
		if s := strings.TrimSpace(q); s != "" {
			lines = append(lines, "待确认 · "+s)
		}
	}
	lines = append(lines, strings.TrimSpace(h.Summary))
	return Bound(strings.TrimSpace(strings.Join(lines, "\n")))
}

// Never infer a public summary from an unmarked private answer.
func SplitHandoff(answer string) (string, Handoff) {
	const start = "<devflow_handoff>"
	const end = "</devflow_handoff>"
	body, ok := strings.CutSuffix(strings.TrimSpace(answer), end)
	i := strings.LastIndex(body, start)
	if !ok || i < 0 || i > 0 && body[i-1] != '\n' {
		return answer, Handoff{}
	}
	var h Handoff
	if json.Unmarshal([]byte(body[i+len(start):]), &h) != nil || h.Text() == "" {
		return answer, Handoff{}
	}
	visible := strings.TrimSpace(body[:i])
	if visible == "" {
		visible = h.Text()
	} else {
		for _, question := range h.Pending {
			if q := strings.TrimSpace(question); q != "" && !strings.Contains(visible, q) {
				visible += "\n待确认 · " + Bound(q)
			}
		}
	}
	return visible, h
}
