// Package roles owns role selection and public deltas. PiG owns the transcripts.
package roles

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"devflow/internal/trace"
)

type Role string

const (
	Architect Role = "architect"
	Developer Role = "developer-test"
	Docs      Role = "docs-commit"
)

func (r Role) Instruction() string {
	switch r {
	case Architect:
		return "你是架构师，负责调查、规划和审阅。"
	case Developer:
		return "你是开发测试角色，负责实现分析、补丁建议和验证设计。"
	case Docs:
		return "你是文档提交角色，负责整理文档和拟定提交说明。"
	}
	return ""
}

// A child is bound to one parent, one role and one unchanged host configuration.
type Session interface {
	Prompt(context.Context, string, func(trace.Event)) (string, error)
	Dispose()
}
type Open func(Role, *trace.Log) (Session, error)
type slot struct {
	session Session
	key     string
	cursor  int
}

const MaxSharedBytes = 64 << 10

var (
	ErrBusy    = errors.New("已有任务执行中")
	ErrClosed  = errors.New("工作流已结束")
	ErrUnknown = errors.New("上次执行未确认，先用 /devflow reset 清理会话，避免自动重放")
)

type Workflow struct {
	mu                 sync.Mutex
	log                *trace.Log
	sessions           map[Role]*slot
	shared             []string
	sharedBytes, tasks int
	active             context.CancelFunc
	closed, unknown    bool
}

func New(log *trace.Log) *Workflow {
	return &Workflow{log: log, sessions: make(map[Role]*slot)}
}

func (w *Workflow) Status() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var parts []string
	for _, r := range []Role{Architect, Developer, Docs} {
		if s := w.sessions[r]; s != nil {
			parts = append(parts, fmt.Sprintf("%s %s (%d/%d)", r, s.key, s.cursor, len(w.shared)))
		}
	}
	state := "空闲"
	switch {
	case w.closed:
		state = "已结束"
	case w.active != nil:
		state = "执行中"
	case w.unknown:
		state = "结果未确认，需 reset"
	}
	return fmt.Sprintf("DevFlow · %s · 已派发 %d 次 · 共享 %d 条\n%s\n日志 %s", state, w.tasks, len(w.shared), strings.Join(parts, "\n"), w.log.Status())
}

func (w *Workflow) ready() error {
	switch {
	case w.closed:
		return ErrClosed
	case w.active != nil:
		return ErrBusy
	case w.unknown:
		return ErrUnknown
	}
	return nil
}

func (w *Workflow) Share(text string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ready(); err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > MaxSharedBytes-w.sharedBytes {
		return errors.New("共享内容为空或累计超过 64 KiB")
	}
	before := len(w.shared)
	w.shared = append(w.shared, text)
	w.sharedBytes += len(text)
	after := len(w.shared)
	w.log.Write(trace.Event{Event: "handoff.shared", From: &before, To: &after})
	return nil
}

func (w *Workflow) Run(ctx context.Context, role Role, task string, open Open) (string, error) {
	if role.Instruction() == "" || strings.TrimSpace(task) == "" {
		return "", errors.New("请指定角色和任务")
	}
	w.mu.Lock()
	if err := w.ready(); err != nil {
		w.mu.Unlock()
		return "", err
	}
	if err := ctx.Err(); err != nil {
		w.mu.Unlock()
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	w.active = cancel
	w.tasks++
	taskID := fmt.Sprintf("t%d", w.tasks)
	handoffID := fmt.Sprintf("h%d", w.tasks)
	current, reused := w.sessions[role]
	if !reused {
		current = &slot{key: fmt.Sprintf("s%d", w.tasks)}
	}
	from, to := current.cursor, len(w.shared)
	if from < to {
		task = "以下为本次新增的公共上下文：\n" + strings.Join(w.shared[from:to], "\n") + "\n\n当前任务：\n" + task
	}
	w.mu.Unlock()
	defer func() {
		cancel()
		w.mu.Lock()
		w.active = nil
		closed := w.closed
		w.mu.Unlock()
		if closed {
			w.dispose()
		}
	}()
	start := time.Now()
	emit := func(e trace.Event) {
		e.Role = string(role)
		e.TaskID = taskID
		e.HandoffID = handoffID
		e.SessionKey = current.key
		w.log.Write(e)
	}
	emit(trace.Event{Event: "role.handoff_dispatched", Reused: &reused, From: &from, To: &to})
	if !reused {
		s, err := open(role, w.log)
		if err != nil {
			emit(trace.Event{Event: "role.handoff_rejected", Status: "open_failed"})
			return "", err
		}
		current.session = s
		w.mu.Lock()
		w.sessions[role] = current
		w.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		emit(trace.Event{Event: "role.handoff_rejected", Status: "cancelled"})
		return "", err
	}
	emit(trace.Event{Event: "role.handoff_accepted"})
	result, err := current.session.Prompt(ctx, task, emit)
	w.mu.Lock()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	state := "answered"
	if err == nil {
		current.cursor = to
	} else {
		// A failed prompt may already be in the child history. Don't resend deltas.
		w.unknown = true
		state = "unknown"
	}
	w.mu.Unlock()
	ms := time.Since(start).Milliseconds()
	emit(trace.Event{Event: "task.prompt_end", Status: state, ElapsedMS: &ms})
	if err != nil {
		return "", err
	}
	return result, nil
}

// Avoid holding a mutex across host calls. An in-flight run owns disposal until it settles.
func (w *Workflow) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	cancel := w.active
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		return
	}
	w.dispose()
}

func (w *Workflow) dispose() {
	for _, s := range w.sessions {
		s.session.Dispose()
	}
	w.log.Write(trace.Event{Event: "workflow.closed"})
}
