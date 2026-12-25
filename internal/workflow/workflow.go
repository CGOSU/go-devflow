// Package workflow implements a lightweight single-session flat task queue.
package workflow

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"devflow/internal/policy"
	"devflow/internal/roles"
)

const (
	SchemaVersion = 2
	MaxTasks      = 32

	StatusRunning    = "running"
	StatusPaused     = "paused"
	StatusReplanning = "replanning"
	StatusCompleted  = "completed"
	StatusCancelled  = "cancelled"

	TaskPending    = "pending"
	TaskInProgress = "in_progress"
	TaskCompleted  = "completed"
	TaskBlocked    = "blocked"
	TaskSuperseded = "superseded"

	PauseReview         = "architecture-review"
	PauseTaskBlocked    = "task-blocked"
	PauseOutcomeUnknown = "outcome-unknown"
	PauseReplan         = "workflow-replan"
)

type StepInput struct {
	ID         string   `json:"id"`
	Role       string   `json:"role"`
	Task       string   `json:"task"`
	Files      []string `json:"files,omitempty"`
	Acceptance []string `json:"acceptanceCriteria,omitempty"`
	DependsOn  []string `json:"dependsOn,omitempty"`
}

type Task struct {
	ID             string     `json:"id"`
	Role           roles.Role `json:"role"`
	Task           string     `json:"task"`
	Files          []string   `json:"files,omitempty"`
	Acceptance     []string   `json:"acceptanceCriteria,omitempty"`
	DependsOn      []string   `json:"dependsOn,omitempty"`
	Status         string     `json:"status"`
	Attempt        int        `json:"attempt,omitempty"`
	Summary        string     `json:"completionSummary,omitempty"`
	Verification   []string   `json:"verification,omitempty"`
	BlockReason    string     `json:"blockReason,omitempty"`
	OutcomeUnknown bool       `json:"outcomeUnknown,omitempty"`
}

type State struct {
	Version         int      `json:"version"`
	WorkflowID      string   `json:"workflowId"`
	SessionID       string   `json:"sessionId"`
	PlanVersion     int      `json:"planVersion"`
	Summary         string   `json:"summary"`
	Constraints     []string `json:"constraints,omitempty"`
	Status          string   `json:"status"`
	PauseReason     string   `json:"pauseReason,omitempty"`
	PendingRevision string   `json:"pendingRevision,omitempty"`
	CurrentTaskID   string   `json:"currentTaskId,omitempty"`
	Tasks           []Task   `json:"tasks"`
	CreatedAt       int64    `json:"createdAt"`
	UpdatedAt       int64    `json:"updatedAt"`
	CompletedAt     int64    `json:"completedAt,omitempty"`
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "wf_" + hex.EncodeToString(b[:])
}

func ShouldOrchestrate(mode string, taskCount int, orchestration string) (bool, error) {
	switch mode {
	case policy.WorkflowOff:
		return false, errors.New("当前工作流策略为 off；可在 /devflow 中改为 auto 或 on")
	case policy.WorkflowOn:
		return true, nil
	default:
		return taskCount > 2 || strings.TrimSpace(orchestration) == "required", nil
	}
}

func normalizeSteps(steps []StepInput, existing map[string]Task) ([]Task, error) {
	if len(steps) == 0 || len(steps) > MaxTasks {
		return nil, fmt.Errorf("任务数量须在 1 至 %d 之间", MaxTasks)
	}
	seen := make(map[string]bool, len(steps))
	out := make([]Task, 0, len(steps))
	for i, s := range steps {
		id := strings.TrimSpace(s.ID)
		if id == "" {
			id = fmt.Sprintf("T%d", i+1)
		}
		if seen[id] {
			return nil, fmt.Errorf("任务 ID 重复：%s", id)
		}
		if _, dup := existing[id]; dup {
			return nil, fmt.Errorf("不能复用已有任务 ID：%s", id)
		}
		seen[id] = true
		role, ok := roles.Parse(s.Role)
		if !ok || role == roles.Architect {
			return nil, fmt.Errorf("任务 %s 角色无效：%q（执行任务只能分配给 developer-test 或 docs-commit）", id, s.Role)
		}
		desc := strings.TrimSpace(s.Task)
		if desc == "" {
			return nil, fmt.Errorf("任务 %s 缺少描述", id)
		}
		out = append(out, Task{
			ID:         id,
			Role:       role,
			Task:       desc,
			Files:      compactStrings(s.Files),
			Acceptance: compactStrings(s.Acceptance),
			DependsOn:  compactStrings(s.DependsOn),
			Status:     TaskPending,
		})
	}
	return out, nil
}

func assertAcyclic(tasks []Task) error {
	byID := make(map[string]Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	// 0=unvisited, 1=visiting, 2=visited
	color := make(map[string]int, len(tasks))
	var visit func(id string) error
	visit = func(id string) error {
		switch color[id] {
		case 1:
			return fmt.Errorf("任务依赖存在环：%s", id)
		case 2:
			return nil
		}
		color[id] = 1
		t := byID[id]
		for _, dep := range t.DependsOn {
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("任务 %s 依赖不存在的任务 %s", id, dep)
			}
			if err := visit(dep); err != nil {
				return err
			}
		}
		color[id] = 2
		return nil
	}
	for _, t := range tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

func compactStrings(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func NewPlan(sessionID, summary string, constraints []string, steps []StepInput, reviewRequired bool) (*State, error) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil, errors.New("缺少工作流目标摘要 summary")
	}
	tasks, err := normalizeSteps(steps, nil)
	if err != nil {
		return nil, err
	}
	if err := assertAcyclic(tasks); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	st := &State{
		Version:     SchemaVersion,
		WorkflowID:  newID(),
		SessionID:   sessionID,
		PlanVersion: 1,
		Summary:     summary,
		Constraints: compactStrings(constraints),
		Status:      StatusRunning,
		Tasks:       tasks,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if reviewRequired {
		st.Status = StatusPaused
		st.PauseReason = PauseReview
	}
	return st, nil
}

func (s *State) Clone() *State {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Constraints = slices.Clone(s.Constraints)
	cp.Tasks = make([]Task, len(s.Tasks))
	for i, t := range s.Tasks {
		t.Files = slices.Clone(t.Files)
		t.Acceptance = slices.Clone(t.Acceptance)
		t.DependsOn = slices.Clone(t.DependsOn)
		t.Verification = slices.Clone(t.Verification)
		cp.Tasks[i] = t
	}
	return &cp
}

func (s *State) Active() bool {
	return s != nil && s.Status != StatusCompleted && s.Status != StatusCancelled
}

func (s *State) CurrentTask() *Task {
	if s == nil || s.CurrentTaskID == "" {
		return nil
	}
	for i := range s.Tasks {
		if s.Tasks[i].ID == s.CurrentTaskID {
			return &s.Tasks[i]
		}
	}
	return nil
}

func (s *State) HasUnknownOutcome() bool {
	if s == nil {
		return false
	}
	for _, t := range s.Tasks {
		if t.OutcomeUnknown {
			return true
		}
	}
	return false
}

func (s *State) Progress() (done, total int) {
	if s == nil {
		return 0, 0
	}
	for _, t := range s.Tasks {
		if t.Status == TaskSuperseded {
			continue
		}
		total++
		if t.Status == TaskCompleted {
			done++
		}
	}
	return done, total
}

func (s *State) NextReadyTask() *Task {
	if s == nil || s.Status != StatusRunning || s.CurrentTaskID != "" {
		return nil
	}
	completed := make(map[string]bool, len(s.Tasks))
	for _, t := range s.Tasks {
		if t.Status == TaskCompleted {
			completed[t.ID] = true
		}
	}
	for i := range s.Tasks {
		t := &s.Tasks[i]
		if t.Status != TaskPending {
			continue
		}
		ready := true
		for _, dep := range t.DependsOn {
			if !completed[dep] {
				ready = false
				break
			}
		}
		if ready {
			return t
		}
	}
	return nil
}

func (s *State) StartNext() (*Task, bool) {
	t := s.NextReadyTask()
	if t == nil {
		return nil, false
	}
	t.Status = TaskInProgress
	t.Attempt++
	t.BlockReason = ""
	t.OutcomeUnknown = false
	s.CurrentTaskID = t.ID
	s.UpdatedAt = time.Now().UnixMilli()
	return t, true
}

func (s *State) CompleteCurrent(taskID, summary string, verification []string) (allDone bool, err error) {
	if s == nil || s.Status != StatusRunning {
		return false, errors.New("当前没有运行中的工作流")
	}
	t := s.CurrentTask()
	if t == nil || t.Status != TaskInProgress {
		return false, errors.New("当前没有执行中的任务")
	}
	if taskID != "" && taskID != t.ID {
		return false, fmt.Errorf("当前执行任务为 %s，而非 %s", t.ID, taskID)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false, errors.New("complete 必须提供非空的 completionSummary")
	}
	t.Status = TaskCompleted
	t.Summary = summary
	t.Verification = compactStrings(verification)
	t.BlockReason = ""
	t.OutcomeUnknown = false
	s.CurrentTaskID = ""
	now := time.Now().UnixMilli()
	s.UpdatedAt = now
	if s.PendingRevision != "" {
		s.Status = StatusReplanning
		s.PauseReason = PauseReplan
		return false, nil
	}
	done, total := s.Progress()
	if done == total && total > 0 {
		s.Status = StatusCompleted
		s.CompletedAt = now
		s.PauseReason = ""
		return true, nil
	}
	if s.NextReadyTask() == nil {
		s.Status = StatusPaused
		s.PauseReason = PauseTaskBlocked
	}
	return false, nil
}

func (s *State) BlockCurrent(taskID, reason string, outcomeUnknown bool) error {
	if s == nil || s.Status != StatusRunning {
		return errors.New("当前没有运行中的工作流")
	}
	t := s.CurrentTask()
	if t == nil || t.Status != TaskInProgress {
		return errors.New("当前没有执行中的任务")
	}
	if taskID != "" && taskID != t.ID {
		return fmt.Errorf("当前执行任务为 %s，而非 %s", t.ID, taskID)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "执行者报告阻塞"
	}
	t.Status = TaskBlocked
	t.BlockReason = reason
	t.OutcomeUnknown = outcomeUnknown
	s.CurrentTaskID = ""
	s.Status = StatusPaused
	if outcomeUnknown {
		s.PauseReason = PauseOutcomeUnknown
	} else {
		s.PauseReason = PauseTaskBlocked
	}
	s.UpdatedAt = time.Now().UnixMilli()
	return nil
}

func (s *State) MarkCurrentUnknown(reason string) bool {
	if s == nil || s.CurrentTaskID == "" {
		return false
	}
	t := s.CurrentTask()
	if t == nil || t.Status != TaskInProgress {
		return false
	}
	t.Status = TaskBlocked
	t.OutcomeUnknown = true
	if strings.TrimSpace(reason) != "" {
		t.BlockReason = strings.TrimSpace(reason)
	}
	s.CurrentTaskID = ""
	s.Status = StatusPaused
	s.PauseReason = PauseOutcomeUnknown
	s.UpdatedAt = time.Now().UnixMilli()
	return true
}

func (s *State) RequestReplan(direction string) error {
	if s == nil || !s.Active() {
		return errors.New("当前没有未结束的工作流")
	}
	direction = strings.TrimSpace(direction)
	if direction == "" {
		return errors.New("重规划方向不能为空")
	}
	if s.PendingRevision == "" {
		s.PendingRevision = direction
	} else {
		s.PendingRevision += "\n" + direction
	}
	if s.CurrentTaskID == "" {
		s.Status = StatusReplanning
		s.PauseReason = PauseReplan
	}
	s.UpdatedAt = time.Now().UnixMilli()
	return nil
}

func (s *State) ApplyReplan(summary string, constraints []string, replaceConstraints bool, retainIDs []string, steps []StepInput, reviewRequired bool) error {
	if s == nil || s.Status != StatusReplanning {
		return errors.New("当前不在重规划状态")
	}
	if s.CurrentTaskID != "" {
		return errors.New("当前任务尚未结束，无法应用重规划")
	}
	if s.HasUnknownOutcome() && len(steps) > 0 {
		return errors.New("存在结果未知的任务，请先核对副作用并用 retry 确认或取消工作流")
	}
	existing := make(map[string]Task, len(s.Tasks))
	for _, t := range s.Tasks {
		existing[t.ID] = t
	}
	retainSet := make(map[string]bool, len(retainIDs))
	for _, id := range retainIDs {
		t, ok := existing[id]
		if !ok || t.Status != TaskPending {
			return fmt.Errorf("retainTaskIds 只能保留 pending 任务：%s", id)
		}
		retainSet[id] = true
	}
	var added []Task
	if len(steps) > 0 {
		var err error
		added, err = normalizeSteps(steps, existing)
		if err != nil {
			return err
		}
	}
	var next []Task
	for _, t := range s.Tasks {
		switch {
		case t.Status == TaskCompleted || retainSet[t.ID]:
			next = append(next, t)
		case t.Status != TaskSuperseded:
			t.Status = TaskSuperseded
			next = append(next, t)
		default:
			next = append(next, t)
		}
	}
	next = append(next, added...)
	activeTasks := make([]Task, 0, len(next))
	for _, t := range next {
		if t.Status != TaskSuperseded {
			activeTasks = append(activeTasks, t)
		}
	}
	if len(activeTasks) == 0 {
		return errors.New("重规划后至少保留一项任务或已完成记录")
	}
	if err := assertAcyclic(activeTasks); err != nil {
		return err
	}
	if strings.TrimSpace(summary) != "" {
		s.Summary = strings.TrimSpace(summary)
	}
	if replaceConstraints {
		s.Constraints = compactStrings(constraints)
	}
	s.Tasks = next
	s.PlanVersion++
	s.PendingRevision = ""
	s.PauseReason = ""
	now := time.Now().UnixMilli()
	s.UpdatedAt = now
	done, total := s.Progress()
	switch {
	case done == total && total > 0:
		s.Status = StatusCompleted
		s.CompletedAt = now
	case reviewRequired:
		s.Status = StatusPaused
		s.PauseReason = PauseReview
	default:
		s.Status = StatusRunning
	}
	return nil
}

func (s *State) Resume() error {
	if s == nil || s.Status != StatusPaused {
		return errors.New("当前工作流不在暂停状态")
	}
	if s.HasUnknownOutcome() {
		return errors.New("存在结果未知的任务，请先核对副作用后使用 retry 确认重试")
	}
	for i := range s.Tasks {
		if s.Tasks[i].Status == TaskBlocked {
			s.Tasks[i].Status = TaskPending
			s.Tasks[i].BlockReason = ""
		}
	}
	s.Status = StatusRunning
	s.PauseReason = ""
	s.UpdatedAt = time.Now().UnixMilli()
	return nil
}

func (s *State) Retry(taskID string, confirmUnknown bool) error {
	if s == nil || !s.Active() {
		return errors.New("当前没有未结束的工作流")
	}
	if s.CurrentTaskID != "" {
		return errors.New("已有执行中任务，不能重试")
	}
	var target *Task
	for i := range s.Tasks {
		if taskID != "" && s.Tasks[i].ID == taskID {
			target = &s.Tasks[i]
			break
		}
		if taskID == "" && s.Tasks[i].Status == TaskBlocked {
			target = &s.Tasks[i]
			break
		}
	}
	if target == nil || target.Status != TaskBlocked {
		return errors.New("没有可重试的受阻任务")
	}
	if target.OutcomeUnknown && !confirmUnknown {
		return errors.New("该任务结果未知，请核对副作用后显式确认重试（confirmUnknown=true 或 /devflow retry --confirm-unknown）")
	}
	target.Status = TaskPending
	target.BlockReason = ""
	target.OutcomeUnknown = false
	s.Status = StatusRunning
	s.PauseReason = ""
	s.UpdatedAt = time.Now().UnixMilli()
	return nil
}

func (s *State) Cancel() error {
	if s == nil || !s.Active() {
		return errors.New("当前没有未结束的工作流")
	}
	s.Status = StatusCancelled
	s.CurrentTaskID = ""
	s.PendingRevision = ""
	s.PauseReason = ""
	s.UpdatedAt = time.Now().UnixMilli()
	return nil
}

func (s *State) PhaseLabel() string {
	if s == nil {
		return "空闲"
	}
	switch s.Status {
	case StatusRunning:
		if s.CurrentTaskID == "" {
			return "待派发"
		}
		return "执行中"
	case StatusPaused:
		switch s.PauseReason {
		case PauseReview:
			return "待审阅"
		case PauseOutcomeUnknown:
			return "结果未知"
		default:
			return "已暂停"
		}
	case StatusReplanning:
		return "重规划中"
	case StatusCompleted:
		return "已完成"
	case StatusCancelled:
		return "已取消"
	default:
		return s.Status
	}
}

// ProgressLabel shows the current step in execution order. Progress itself
// counts only completed tasks, including when the last step is running.
func (s *State) ProgressLabel(separator string) string {
	position, total := s.Progress()
	if total == 0 {
		return s.PhaseLabel()
	}
	if t := s.CurrentTask(); s.Status == StatusRunning && t != nil && t.Status == TaskInProgress {
		position++
	}
	return fmt.Sprintf("%s%s%d/%d", s.PhaseLabel(), separator, position, total)
}

func (s *State) Headline() string {
	return fmt.Sprintf("工作流 %s · %s", s.WorkflowID, s.ProgressLabel(" · "))
}

func (s *State) Display() string {
	if s == nil {
		return "暂无活动工作流"
	}
	lines := []string{s.Headline()}
	if s.Summary != "" {
		lines = append(lines, "目标："+s.Summary)
	}
	if len(s.Constraints) > 0 {
		lines = append(lines, "约束："+strings.Join(s.Constraints, "；"))
	}
	if s.PendingRevision != "" {
		lines = append(lines, "待重规划方向："+s.PendingRevision)
	}
	for _, t := range s.Tasks {
		if t.Status == TaskSuperseded {
			continue
		}
		mark := "·"
		switch t.Status {
		case TaskCompleted:
			mark = "✓"
		case TaskInProgress:
			mark = "→"
		case TaskBlocked:
			mark = "!"
		}
		line := fmt.Sprintf("%s %s [%s] %s", mark, t.ID, t.Role.Label(), t.Task)
		if t.Summary != "" {
			line += " — " + t.Summary
		} else if t.BlockReason != "" {
			line += " — 阻塞：" + t.BlockReason
		}
		if t.OutcomeUnknown {
			line += "（结果未知）"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
