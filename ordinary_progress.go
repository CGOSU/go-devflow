package devflow

import (
	"regexp"
	"strings"
	"time"

	"devflow/internal/handoff"
	"devflow/internal/roles"
)

// Keep the last real user request separate from historical context. Fixed
// arrays make a snapshot safe to take by value under the controller lock.
type ordinaryProgress struct {
	goal     string
	previous [4]string
	changes  [12]string
	checks   [4]string
	recent   taskCheckpoint
}

// Retain the newest distinct entries, ordered from oldest to newest.
func rememberOrdinary(entries []string, text string) {
	for i, entry := range entries {
		if entry == text {
			entries = entries[i:]
			break
		}
	}
	copy(entries, entries[1:])
	entries[len(entries)-1] = text
}

func ordinaryItems(entries []string) []string {
	for len(entries) > 0 && entries[0] == "" {
		entries = entries[1:]
	}
	return entries
}

func (p *ordinaryProgress) observe(message map[string]any) {
	role, _ := message["role"].(string)
	if role != "user" && role != "assistant" {
		return
	}
	text, _ := message["content"].(string)
	if blocks, ok := message["content"].([]any); ok {
		var b strings.Builder
		for _, block := range blocks {
			part, _ := block.(map[string]any)
			s, _ := part["text"].(string)
			if part["type"] == "text" && strings.TrimSpace(s) != "" {
				b.WriteString(handoff.Excerpt(strings.TrimSpace(s), 4096))
				b.WriteByte('\n')
				if b.Len() > 8192 {
					old := handoff.Excerpt(b.String(), 4096)
					b.Reset()
					b.WriteString(old)
				}
			}
		}
		text = b.String()
	}
	text = handoff.Excerpt(strings.TrimSpace(text), 4096)
	if role == "assistant" {
		if text != "" {
			p.recent.add("助手可见回复 " + text)
		}
		return
	}
	// A new image-only request cannot safely resume from an older goal.
	if text == "" {
		*p = ordinaryProgress{}
		return
	}
	if p.goal != "" && p.goal != text {
		rememberOrdinary(p.previous[:], "先前用户要求（仅供理解后续补充） "+handoff.Excerpt(p.goal, 768))
	}
	p.goal = strings.Clone(text)
}

// Only classify known command prefixes. Never retain arguments or infer
// success from a shell exit status (a compound command may contain retries).
var ordinaryChecks = []struct {
	prefix *regexp.Regexp
	label  string
}{
	{regexp.MustCompile(`^(?:(?:go|cargo|npm|pnpm|yarn|bun|make|mise run|npm run|pnpm run) test|pytest|python3? -m (?:pytest|unittest))([ \t]|$)`), "测试"},
	{regexp.MustCompile(`^(?:go vet|(?:cargo|make|mise run|npm run|pnpm|pnpm run|yarn) (?:check|lint))([ \t]|$)`), "检查"},
	{regexp.MustCompile(`^(?:go|cargo|make|mise run|npm run|pnpm|pnpm run|yarn) build([ \t]|$)`), "构建"},
}

func (p *ordinaryProgress) tool(name, callID string, input map[string]any, failed bool) {
	if name == "" {
		return
	}
	line := toolProgressLine(name, callID, input, failed)
	// Keep writes and shell receipts even if later reads fill the recent log.
	// A successful shell return alone is not proof that tests were run.
	switch {
	case (name == "edit" || name == "write") && !failed:
		rememberOrdinary(p.changes[:], line)
	case name == "bash":
		command, _ := input["command"].(string)
		for _, check := range ordinaryChecks {
			if check.prefix.MatchString(strings.TrimSpace(command)) {
				line = check.label + " · " + line
				break
			}
		}
		rememberOrdinary(p.checks[:], line)
	default:
		p.recent.add(line)
	}
}

const recentNote = "最近回复与工具回执（需核对结果，工具返回不代表验收通过）\n"

func (p ordinaryProgress) packet(sid string, role roles.Role, continuing bool) *handoff.Packet {
	if p.goal == "" || sid == "" || (role != "" && !role.Valid()) {
		return nil
	}
	pkg := &handoff.Packet{
		Version: 2, SourceSessionID: sid, Role: role, CreatedAt: time.Now().UnixMilli(),
		Goal: p.goal, Constraints: ordinaryItems(p.previous[:]),
		Completed: ordinaryItems(p.changes[:]), Verification: ordinaryItems(p.checks[:]),
		NextStep: "上轮已回复，等待用户提供下一条指令。",
	}
	if p.recent.Recent != "" {
		pkg.OpenQuestions = []string{recentNote + p.recent.Recent}
	}
	if continuing {
		pkg.Remaining = []string{"完成最新用户要求中尚未处理或验证的部分。"}
		pkg.NextStep = "先检查已产生的改动和工具结果，避免重复执行有副作用的操作。"
	}
	if pkg.Validate() != nil {
		// JSON escaping can expand a character up to sixfold. Prefer the
		// current goal and latest receipts over older context in that case.
		pkg.Goal = handoff.Excerpt(pkg.Goal, 2048)
		pkg.Constraints = ordinaryItems(p.previous[3:])
		pkg.Completed = ordinaryItems(p.changes[10:])
		pkg.Verification = ordinaryItems(p.checks[3:])
		pkg.OpenQuestions = nil
		if pkg.Validate() != nil {
			return nil
		}
	}
	return pkg
}

// Restore structured data only. The rendered seed and the automatic follow-up
// must never become the next user goal or accumulate on repeated handoffs.
func (p *ordinaryProgress) restore(pkg *handoff.Packet) {
	*p = ordinaryProgress{}
	if pkg == nil || pkg.Workflow != nil {
		return
	}
	p.goal = progressText(pkg.Goal, 4096)
	for _, s := range pkg.Constraints {
		rememberOrdinary(p.previous[:], progressText(s, 1024))
	}
	for _, s := range pkg.Completed {
		rememberOrdinary(p.changes[:], progressText(s, 1024))
	}
	for _, s := range pkg.Verification {
		rememberOrdinary(p.checks[:], progressText(s, 1024))
	}
	if len(pkg.OpenQuestions) == 1 {
		if s, ok := strings.CutPrefix(pkg.OpenQuestions[0], recentNote); ok && len(s) <= 6<<10 {
			p.recent.Recent = s
		}
	}
}
