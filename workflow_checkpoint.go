package devflow

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"devflow/internal/handoff"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const entryCheckpoint = "devflow.workflow.checkpoint.v2"

// Checkpoints carry visible progress only. Never copy reasoning, shell arguments,
// raw tool outputs, file contents or the entire transcript into the new prompt.
type taskCheckpoint struct {
	WorkflowID string `json:"workflowId"`
	TaskID     string `json:"taskId"`
	Attempt    int    `json:"attempt"`
	ElapsedMS  int64  `json:"elapsedMs,omitempty"`
	Guidance   string `json:"guidance,omitempty"`
	Recent     string `json:"recent,omitempty"`
}

func (p taskCheckpoint) matches(wf *workflow.State) bool {
	task := wf.CurrentTask()
	return task != nil && wf.Status == workflow.StatusRunning && task.Status == workflow.TaskInProgress &&
		task.Role.Valid() && p.WorkflowID == wf.WorkflowID && p.TaskID == task.ID && p.Attempt == task.Attempt && p.Attempt > 0
}

func (p taskCheckpoint) elapsed(wf *workflow.State) time.Duration {
	if !p.matches(wf) || p.ElapsedMS <= 0 {
		return 0
	}
	return time.Duration(p.ElapsedMS) * time.Millisecond
}

func (c *controller) saveTaskTime(d time.Duration) {
	if d <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := c.autoHandoff; h != nil && h.ordinary != nil && h.ordinary.Continue {
		h.ordinary.ElapsedMS = d.Milliseconds()
	}
	if p := c.progressLocked(); p != nil {
		p.ElapsedMS = d.Milliseconds()
		// beforeContinue copied the checkpoint before agent_end froze the timer.
		if h := c.autoHandoff; h != nil && h.checkpoint.matches(c.wf) {
			h.checkpoint.ElapsedMS = p.ElapsedMS
		}
	}
}

func (c *controller) progressLocked() *taskCheckpoint {
	task := c.wf.CurrentTask()
	if !c.canCheckpoint || task == nil || task.Status != workflow.TaskInProgress {
		return nil
	}
	if !c.checkpoint.matches(c.wf) {
		c.checkpoint = taskCheckpoint{WorkflowID: c.wf.WorkflowID, TaskID: task.ID, Attempt: task.Attempt}
	}
	return &c.checkpoint
}

func progressText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

func (p *taskCheckpoint) add(line string) {
	line = strings.Join(strings.Fields(progressText(line, 1024)), " ")
	p.Recent += "- " + line + "\n"
	for len(p.Recent) > 6<<10 {
		_, p.Recent, _ = strings.Cut(p.Recent, "\n")
	}
}

func (c *controller) observeProgressLocked(message map[string]any) {
	if message["role"] != "assistant" && message["role"] != "user" {
		return
	}
	if c.canCheckpoint && !c.wf.Active() {
		c.ordinary.observe(message)
		return
	}
	p := c.progressLocked()
	if p == nil {
		return
	}
	blocks, _ := message["content"].([]any)
	for _, block := range blocks {
		m, _ := block.(map[string]any)
		text, _ := m["text"].(string)
		if m["type"] != "text" || strings.TrimSpace(text) == "" {
			continue
		}
		if message["role"] == "user" {
			p.Guidance = progressText(text, 2048)
		} else {
			p.add("进度说明 " + text)
		}
	}
}

// Keep only a possible output path for simple redirects. The command itself
// may contain credentials and must never become a replay instruction.
var outputFileHint = regexp.MustCompile(`[>]{1,2}[ \t]*([[:alnum:]_./-]+)[ \t]*$`)

func (c *controller) recordToolProgress(name, callID string, input map[string]any, failed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ordinary.active && !c.wf.Active() {
		c.ordinary.progress.tool(name, callID, input, failed)
		return
	}
	p := c.progressLocked()
	if p == nil || name == "" {
		return
	}
	p.add(toolProgressLine(name, callID, input, failed))
}

func toolProgressLine(name, callID string, input map[string]any, failed bool) string {
	status := "已返回"
	if failed {
		status = "报错，需核对副作用"
	}
	if file, _ := input["path"].(string); file != "" {
		name += " " + progressText(file, 384)
	} else if name == "bash" {
		command, _ := input["command"].(string)
		if m := outputFileHint.FindStringSubmatch(command); m != nil {
			name += " · 可能的输出文件 " + progressText(m[1], 384)
		}
	}
	if callID != "" {
		status += " · " + progressText(callID, 128)
	}
	return name + " · " + status
}

func (p taskCheckpoint) render() string {
	text := fmt.Sprintf("\n\n## 执行中检查点 · %s · 第 %d 次尝试\n", p.TaskID, p.Attempt)
	if p.Guidance != "" {
		text += "最近的用户补充：" + p.Guidance + "\n"
	}
	return text + "近期进度与操作（仅供核对，工具返回不代表验收通过）：\n" + p.Recent
}

// The patched host invokes this synchronously after persisting the whole tool
// batch. Request a clean settlement only if the live queue can actually move.
func (c *controller) beforeContinue(ctx sdk.Context, ev map[string]any) (any, error) {
	threshold, _ := ev["threshold"].(bool)
	percent, _ := ev["percent"].(float64)
	count := number(ev["toolResults"])
	toolsFinished := count != nil && *count > 0
	c.mu.Lock()
	wf := c.wf
	due := handoffDue(wf, percent, threshold)
	if !wf.Active() {
		due = c.ordinaryDueLocked(percent, threshold, toolsFinished)
	}
	c.mu.Unlock()
	if !due {
		return nil, nil
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return nil, nil
	}
	if pending, err := ctx.HasPendingMessages(); err != nil || pending {
		return nil, nil
	}
	sid, err := ctx.GetSessionID()
	if err != nil || sid == "" {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// The workflow may have changed while checking trust and pending input.
	if c.wf != wf || !c.armCheckpointLocked(sid, toolsFinished) {
		return nil, nil
	}
	return map[string]any{"cancel": true}, nil
}

func (c *controller) armCheckpointLocked(sid string, toolsFinished bool) bool {
	wf := c.wf
	if !c.canCheckpoint || !c.agentActive || sid == "" ||
		c.userStopRequested || c.roleRecoveryPending || len(c.activeTools) > 0 || wf.HasUnknownOutcome() ||
		(c.lastAssistantStop != "stop" && c.lastAssistantStop != "toolUse") {
		return false
	}
	if !wf.Active() {
		return c.armOrdinaryLocked(sid, toolsFinished)
	}
	if wf.SessionID != sid || wf.Status != workflow.StatusRunning {
		return false
	}
	h := &workflowHandoff{wf: wf, yielded: true}
	if task := wf.CurrentTask(); task != nil {
		// A normal text-only stop can be a question for the user. Never
		// treat it as authority to resume an unfinished task.
		if !toolsFinished || task.Role != c.activeRole || task.Status != workflow.TaskInProgress {
			return false
		}
		h.checkpoint = *c.progressLocked()
		if !h.checkpoint.matches(wf) {
			return false
		}
	} else if wf.NextReadyTask() == nil {
		return false
	} else if prior := c.autoHandoff; prior != nil && prior.wf == wf {
		h.packet = prior.packet
	}
	if h.packet == nil {
		h.packet = handoff.NewWorkflowPacket(wf)
		if h.packet.Validate() != nil {
			return false
		}
	}
	c.autoHandoff = h
	return true
}
