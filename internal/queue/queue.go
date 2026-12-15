// Package queue keeps a flat, ordered task list. No task can launch another agent.
package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"devflow/internal/roles"
)

type Phase string

const (
	Ready   Phase = "ready"
	Running Phase = "running"
	Paused  Phase = "paused"
	Blocked Phase = "blocked"
	Unknown Phase = "unknown"
	Done    Phase = "done"
	Review  Phase = "review" // A single answer with tool errors or open questions.
)

func (phase Phase) Label() string {
	switch phase {
	case Ready:
		return "待执行"
	case Running:
		return "执行中"
	case Paused:
		return "已暂停"
	case Blocked:
		return "受阻"
	case Unknown:
		return "结果未知"
	case Review:
		return "需核对"
	case Done:
		return "已完成"
	case "":
		return "空闲"
	default:
		return "状态异常"
	}
}

type Step struct {
	Require []string   `json:"require,omitempty"`
	Role    roles.Role `json:"role"`
	Task    string     `json:"task"`
	Check   string     `json:"check,omitempty"`
}

type Task struct {
	Step
	Attempt  int
	Summary  string
	Evidence []string
}

type Plan struct {
	Goal  string
	Phase Phase
	Index int
	Tasks []Task
}

func New(goal string, steps []Step) (Plan, error) {
	if len(steps) == 0 || len(steps) > 32 {
		return Plan{}, errors.New("任务数量必须为 1 至 32")
	}
	p := Plan{Goal: goal, Phase: Ready}
	for _, s := range steps {
		if s.Role.Instruction() == "" || strings.TrimSpace(s.Task) == "" || len(s.Task) > 32768 || len(s.Check) > 2048 {
			return Plan{}, errors.New("任务角色、描述或验收条件无效")
		}
		for _, need := range s.Require {
			switch need {
			case "read", "change", "shell", "verify", "commit":
			default:
				return Plan{}, fmt.Errorf("未知回执类型 %q", need)
			}
			if (need == "shell" || need == "verify") && s.Role != roles.Developer || need == "commit" && s.Role != roles.Docs {
				return Plan{}, errors.New("角色无法提供指定回执")
			}
		}
		p.Tasks = append(p.Tasks, Task{Step: s})
	}
	return p, nil
}

// Only architect proposals can ask a question. A hand-written queue must
// still be an array, and a clarification must never become executable.
func Clarification(answer string) string {
	var q struct {
		Clarify string `json:"clarify"`
	}
	dec := json.NewDecoder(strings.NewReader(unfence(answer)))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return ""
	}
	return Bound(strings.TrimSpace(q.Clarify))
}

func Decode(goal, answer string) (Plan, error) {
	var steps []Step
	dec := json.NewDecoder(strings.NewReader(unfence(answer)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&steps); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		return Plan{}, errors.New("架构师未返回有效任务列表，未派发")
	}
	for _, s := range steps {
		if s.Role == roles.Architect || strings.TrimSpace(s.Check) == "" || len(s.Task) > 1536 {
			return Plan{}, errors.New("计划只接受有验收条件的开发或文档任务，每项描述最多 1536 字节")
		}
	}
	return New(goal, steps)
}

func unfence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		_, s, _ = strings.Cut(s, "\n")
		s = strings.TrimSuffix(s, "```")
	}
	return strings.TrimSpace(s)
}

func (p *Plan) Current() *Task {
	if p.Index < 0 || p.Index >= len(p.Tasks) {
		return nil
	}
	return &p.Tasks[p.Index]
}

func (p *Plan) Begin() error {
	if p.Phase != Ready || p.Current() == nil {
		return errors.New("当前任务不可执行")
	}
	t := p.Current()
	t.Attempt++
	t.Summary = ""
	t.Evidence = nil
	p.Phase = Running
	return nil
}

func (p *Plan) Continue(retryUnknown bool) error {
	if p.Current() == nil {
		return errors.New("没有待办任务")
	}
	switch p.Phase {
	case Unknown:
		if !retryUnknown {
			return errors.New("先核对副作用，再用 retry --confirm-unknown 确认重试")
		}
	case Blocked, Paused:
	default:
		return errors.New("当前状态不允许恢复")
	}
	p.Phase = Ready
	return nil
}

func (p *Plan) Finish(answer string, evidence []string) error {
	if p.Phase != Running || p.Current() == nil {
		return errors.New("没有已绑定的执行任务")
	}
	task := p.Current()
	task.Evidence = evidence
	if task.Check != "" {
		var response struct {
			Status string
			Handoff
		}
		if json.Unmarshal([]byte(unfence(answer)), &response) != nil || strings.TrimSpace(response.Summary) == "" {
			p.Phase = Blocked
			return errors.New("未收到有效交付摘要")
		}
		task.Summary = response.Text()
		if len(response.Pending) > 0 || response.Status != "complete" || len(evidence) == 0 {
			p.Phase = Blocked
			return errors.New("执行者报告阻塞或缺少成功工具回执")
		}
	}
	for _, need := range task.Require {
		if !hasReceipt(need, evidence) {
			p.Phase = Blocked
			return fmt.Errorf("缺少 %s 回执", need)
		}
	}
	p.Index++
	p.Phase = Ready
	if p.Current() == nil {
		p.Phase = Done
	}
	return nil
}

func hasReceipt(kind string, evidence []string) bool {
	for _, item := range evidence {
		_, name, ok := strings.Cut(item, ":")
		if !ok {
			continue
		}
		switch kind {
		case "read":
			if name == "read" || name == "grep" || name == "find" || name == "ls" || name == "flow_git" || name == "flow_lookup" {
				return true
			}
		case "change":
			if name == "flow_edit" || name == "flow_write" {
				return true
			}
		case "verify":
			if name == "flow_verify" {
				return true
			}
		case "shell":
			if name == "flow_bash" {
				return true
			}
		case "commit":
			if name == "flow_commit_docs" || name == "flow_commit_verified" {
				return true
			}
		}
	}
	return false
}

func Bound(s string) string {
	if len(s) <= 1536 {
		return s
	}
	n := 1533
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func (p *Plan) Display() string {
	if len(p.Tasks) == 0 {
		return ""
	}
	lines := []string{fmt.Sprintf("%s · %d/%d", p.Phase, p.Index, len(p.Tasks))}
	for i, t := range p.Tasks {
		mark := "·"
		if p.Phase == Review {
			mark = "!"
		} else if i < p.Index {
			mark = "✓"
		} else if i == p.Index {
			mark = "→"
		}
		lines = append(lines, fmt.Sprintf("%s %d %s %s [%s] %s", mark, i+1, t.Role, Bound(t.Task), t.Check+" "+strings.Join(t.Require, ","), t.Summary))
	}
	return strings.Join(lines, "\n")
}
