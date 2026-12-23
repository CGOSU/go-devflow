// Package handoff formats and validates bounded cross-session handoff packets.
package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"devflow/internal/roles"
	"devflow/internal/workflow"
)

const (
	MaxBytes  = 32 << 10
	EntryType = "devflow.handoff.v2"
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
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(raw) > MaxBytes {
		return fmt.Errorf("交接包超过 %d 字节上限（当前 %d 字节），请精简内容", MaxBytes, len(raw))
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

// RenderWorkflowSeed supplements tool-provided notes with the authoritative
// queue. No transcript, raw tool outputs or extra model call is needed.
func (p Packet) RenderWorkflowSeed() string {
	wf := p.Workflow
	p.Constraints = slices.Concat(wf.Constraints, p.Constraints)
	p.Completed = slices.Clone(p.Completed)
	p.Remaining = slices.Clone(p.Remaining)
	p.Verification = slices.Clone(p.Verification)
	for _, task := range wf.Tasks {
		switch task.Status {
		case workflow.TaskCompleted:
			p.Completed = append(p.Completed, task.ID+" "+task.Task+" — "+task.Summary)
			for _, check := range task.Verification {
				p.Verification = append(p.Verification, task.ID+" "+check)
			}
		case workflow.TaskPending:
			p.Remaining = append(p.Remaining, task.ID+" "+task.Task)
		}
	}
	return p.render("以下是上一会话的工作记录，仅供参考。请遵循当前工作流的约束和新派发的任务，不要重做已完成的工作。")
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
