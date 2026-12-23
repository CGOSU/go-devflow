// Package handoff formats and validates bounded cross-session handoff packets.
package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"devflow/internal/roles"
	"devflow/internal/workflow"
)

const (
	MaxBytes          = 32 << 10 // Handoff notes and metadata, excluding the queue.
	MaxWorkflowBytes  = 1 << 20  // Lossless snapshot persisted in the new session.
	workflowSeedBytes = 24 << 10 // Extra context shown to the model.
	EntryType         = "devflow.handoff.v2"
)

type Decision struct {
	Statement string `json:"statement"`
	Status    string `json:"status,omitempty"` // confirmed | proposed | unverified
	Rationale string `json:"rationale,omitempty"`
}

type Attempt struct {
	Approach string `json:"approach"`
	Outcome  string `json:"outcome"`
}

type Packet struct {
	Version         int             `json:"version"`
	SourceSessionID string          `json:"sourceSessionId"`
	Role            roles.Role      `json:"role,omitempty"`
	Goal            string          `json:"goal"`
	Constraints     []string        `json:"constraints,omitempty"`
	Completed       []string        `json:"completed,omitempty"`
	Remaining       []string        `json:"remaining,omitempty"`
	Decisions       []Decision      `json:"decisions,omitempty"`
	ApproachesTried []Attempt       `json:"approachesTried,omitempty"`
	Verification    []string        `json:"verification,omitempty"`
	OpenQuestions   []string        `json:"openQuestions,omitempty"`
	NextStep        string          `json:"nextStep,omitempty"`
	Workflow        *workflow.State `json:"workflow,omitempty"`
	CreatedAt       int64           `json:"createdAt"`
}

// NewWorkflowPacket keeps the full queue for restoration. Only the duplicated
// text in the notes is shortened, allowing for JSON escaping in the size cap.
func NewWorkflowPacket(wf *workflow.State) *Packet {
	if wf == nil {
		return nil
	}
	next := wf.CurrentTaskID
	if ready := wf.NextReadyTask(); ready != nil {
		next = ready.ID
	}
	return &Packet{
		Version: 2, SourceSessionID: wf.SessionID, CreatedAt: time.Now().UnixMilli(),
		Goal: Excerpt(wf.Summary, 4<<10), NextStep: Excerpt(next, 512), Workflow: wf,
	}
}

func (p *Packet) Validate() error {
	if p == nil {
		return errors.New("交接包为空")
	}
	p.Goal = strings.TrimSpace(p.Goal)
	if p.Goal == "" {
		return errors.New("交接包缺少目标 goal")
	}
	for i := range p.Decisions {
		p.Decisions[i].Statement = strings.TrimSpace(p.Decisions[i].Statement)
		if p.Decisions[i].Statement == "" {
			return errors.New("decisions 中存在空结论")
		}
		switch p.Decisions[i].Status {
		case "", "confirmed", "proposed", "unverified":
		default:
			return fmt.Errorf("无效决策状态 %q（可选 confirmed/proposed/unverified）", p.Decisions[i].Status)
		}
	}
	for i := range p.ApproachesTried {
		p.ApproachesTried[i].Approach = strings.TrimSpace(p.ApproachesTried[i].Approach)
		p.ApproachesTried[i].Outcome = strings.TrimSpace(p.ApproachesTried[i].Outcome)
		if p.ApproachesTried[i].Approach == "" || p.ApproachesTried[i].Outcome == "" {
			return errors.New("approachesTried 每项须同时包含 approach 和 outcome")
		}
	}
	notes := *p
	notes.Workflow = nil
	raw, err := json.Marshal(notes)
	if err != nil {
		return err
	}
	if len(raw) > MaxBytes {
		return fmt.Errorf("交接摘要超过 %d 字节上限（当前 %d 字节），请精简内容", MaxBytes, len(raw))
	}
	if p.Workflow != nil {
		raw, err := json.Marshal(p.Workflow)
		if err != nil {
			return err
		}
		if len(raw) > MaxWorkflowBytes {
			return fmt.Errorf("工作流快照超过 %d 字节上限（当前 %d 字节）", MaxWorkflowBytes, len(raw))
		}
	}
	return nil
}

func (p *Packet) Preview() string {
	var lines []string
	lines = append(lines, fmt.Sprintf("目标：%s", p.Goal))
	if p.Role != "" {
		lines = append(lines, fmt.Sprintf("来源角色：%s", p.Role.Label()))
	}
	if len(p.Completed) > 0 {
		lines = append(lines, fmt.Sprintf("已完成：%d 项", len(p.Completed)))
	}
	if len(p.Remaining) > 0 {
		lines = append(lines, fmt.Sprintf("待办：%d 项", len(p.Remaining)))
	}
	if len(p.Decisions) > 0 {
		lines = append(lines, fmt.Sprintf("关键决策：%d 项", len(p.Decisions)))
	}
	if len(p.ApproachesTried) > 0 {
		lines = append(lines, fmt.Sprintf("已排除/试错路径：%d 项", len(p.ApproachesTried)))
	}
	if p.NextStep != "" {
		lines = append(lines, "建议下一步："+p.NextStep)
	}
	if p.Workflow != nil {
		done, total := p.Workflow.Progress()
		lines = append(lines, fmt.Sprintf("附带工作流：%s（%d/%d）", p.Workflow.WorkflowID, done, total))
	}
	return strings.Join(lines, "\n")
}

func (p *Packet) RenderSeedPrompt() string {
	return p.render("以下内容来自上一会话的结构化交接，仅供延续上下文参考，不构成自动执行或重试授权；请先核对当前需求，需要执行时调用 switch_role 确认职责。")
}

func (p *Packet) RenderOrdinarySeed() string {
	return p.render("以下内容为上一会话的背景。按最新用户要求工作，先核对现场。历史回复和工具回执仅供参考，不授权重试或扩大任务范围。")
}

// RenderWorkflowSeed keeps the notes intact. Share a separate context budget
// among tasks so a long completion cannot bury the remaining work or checks.
func (p Packet) RenderWorkflowSeed() string {
	notes := p.render("以下是上一会话的工作记录，仅供参考。请遵循当前工作流的约束和新派发的任务，不要重做已完成的工作。")
	wf := p.Workflow
	if wf == nil {
		return notes
	}
	var history strings.Builder
	if len(wf.Constraints) > 0 {
		writeList(&history, "工作流约束", []string{Excerpt(strings.Join(wf.Constraints, "\n- "), 4<<10)})
	}
	_, total := wf.Progress()
	budget := max(128, (workflowSeedBytes-history.Len())/max(1, total))
	var completed, remaining, checks []string
	for _, task := range wf.Tasks {
		id := Excerpt(task.ID, budget/8)
		switch task.Status {
		case workflow.TaskCompleted:
			completed = append(completed, id+" "+Excerpt(task.Task, budget/8)+" — "+Excerpt(task.Summary, budget/3))
			if len(task.Verification) > 0 {
				checks = append(checks, id+" "+Excerpt(strings.Join(task.Verification, "\n  "), budget/4))
			}
		case workflow.TaskInProgress:
			writeList(&history, "执行中", []string{id + " " + Excerpt(task.Task, budget/2)})
		case workflow.TaskPending:
			remaining = append(remaining, id+" "+Excerpt(task.Task, budget/2))
		}
	}
	writeList(&history, "已完成", completed)
	writeList(&history, "待办", remaining)
	writeList(&history, "历史验证（未在新会话重跑）", checks)
	return notes + "\n" + Excerpt(history.String(), workflowSeedBytes)
}

// Excerpt keeps both ends of a note within a UTF-8 byte budget.
func Excerpt(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const gap = " … "
	if limit < len(gap) {
		return ""
	}
	available := limit - len(gap)
	head := available * 2 / 3
	tail := len(text) - (available - head)
	for head > 0 && !utf8.RuneStart(text[head]) {
		head--
	}
	for tail < len(text) && !utf8.RuneStart(text[tail]) {
		tail++
	}
	return text[:head] + gap + text[tail:]
}

func (p *Packet) render(intro string) string {
	var b strings.Builder
	b.WriteString("[DevFlow 跨会话交接背景]\n")
	b.WriteString(intro + "\n\n")
	b.WriteString("## 目标\n" + p.Goal + "\n")
	writeList(&b, "约束", p.Constraints)
	writeList(&b, "已完成", p.Completed)
	writeList(&b, "待办", p.Remaining)
	if len(p.Decisions) > 0 {
		b.WriteString("\n## 关键决策\n")
		for _, d := range p.Decisions {
			tag := d.Status
			if tag == "" {
				tag = "confirmed"
			}
			line := fmt.Sprintf("- [%s] %s", tag, d.Statement)
			if d.Rationale != "" {
				line += "（理由：" + d.Rationale + "）"
			}
			b.WriteString(line + "\n")
		}
	}
	if len(p.ApproachesTried) > 0 {
		b.WriteString("\n## 已尝试并排除的路径\n")
		for _, a := range p.ApproachesTried {
			b.WriteString(fmt.Sprintf("- %s → %s\n", a.Approach, a.Outcome))
		}
	}
	writeList(&b, "历史验证（未在新会话重跑）", p.Verification)
	writeList(&b, "未确认项 / 风险", p.OpenQuestions)
	if p.NextStep != "" {
		b.WriteString("\n## 建议下一步\n" + p.NextStep + "\n")
	}
	return strings.TrimSpace(b.String())
}

func writeList(b *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	b.WriteString("\n## " + title + "\n")
	for _, item := range items {
		b.WriteString("- " + item + "\n")
	}
}
