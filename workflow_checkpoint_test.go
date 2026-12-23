package devflow

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"devflow/internal/handoff"
	"devflow/internal/roles"
	"devflow/internal/workflow"
)

func checkpointController(t *testing.T) *controller {
	t.Helper()
	wf := readyWorkflow(t)
	if _, ok := wf.StartNext(); !ok {
		t.Fatal("no current task")
	}
	return &controller{wf: wf, canAutoHandoff: true, canCheckpoint: true, agentActive: true,
		activeRole: roles.Developer, lastAssistantStop: "toolUse"}
}

func TestCheckpointNeedsLiveToolBoundary(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*controller)
	}{
		{"stopped", func(c *controller) { c.userStopRequested = true }},
		{"unpatched", func(c *controller) { c.canCheckpoint = false }},
		{"outside run", func(c *controller) { c.agentActive = false }},
		{"wrong session", func(c *controller) { c.wf.SessionID = "new" }},
		{"unfinished tool", func(c *controller) { c.activeTools = map[string]bool{"writing": true} }},
		{"interrupted", func(c *controller) { c.lastAssistantStop = "aborted" }},
		{"error", func(c *controller) { c.lastAssistantStop = "error" }},
		{"unknown", func(c *controller) { c.wf.Tasks[0].OutcomeUnknown = true }},
		{"recovery", func(c *controller) { c.roleRecoveryPending = true }},
		{"wrong role", func(c *controller) { c.activeRole = roles.Architect }},
		{"blocked", func(c *controller) { c.wf.Status = workflow.StatusPaused }},
		{"oversize", func(c *controller) { c.wf.Tasks[0].Task = strings.Repeat("x", handoff.MaxWorkflowBytes) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := checkpointController(t)
			tt.change(c)
			if c.armCheckpointLocked("session", true) || c.autoHandoff != nil {
				t.Fatal("unexpected handoff")
			}
		})
	}
	c := checkpointController(t)
	c.lastAssistantStop = "stop"
	if c.armCheckpointLocked("session", false) {
		t.Fatal("text-only reply cannot authorize continuing an unfinished task")
	}
}

func TestCheckpointCarriesTaskTimeOnlyForSameAttempt(t *testing.T) {
	c := checkpointController(t)
	if !c.armCheckpointLocked("session", true) {
		t.Fatal("failed to checkpoint")
	}
	c.saveTaskTime(65 * time.Second)
	data, err := json.Marshal(c.autoHandoff.checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	var restored taskCheckpoint
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	wf := c.wf.Clone()
	wf.SessionID = "new"
	start := time.Unix(1000, 0)
	b := &statusBar{taskTime: restored.elapsed(wf), active: &activity{started: start, changed: start, phase: "准备中"}}
	b.finishLocked(start.Add(5*time.Second), nil)
	if b.taskTime != 70*time.Second || b.total != 5*time.Second {
		t.Fatalf("task=%v, new session=%v", b.taskTime, b.total)
	}
	wf.CurrentTask().Attempt++
	if restored.elapsed(wf) != 0 || restored.elapsed(nil) != 0 {
		t.Fatal("timer leaked into another attempt or unrelated request")
	}
}

func TestCheckpointBoundToOneTaskAttempt(t *testing.T) {
	c := checkpointController(t)
	c.observeProgressLocked(map[string]any{"role": "assistant", "content": []any{
		map[string]any{"type": "text", "text": "开始验证"},
		map[string]any{"type": "thinking", "thinking": "private"},
	}})
	c.recordToolProgress("bash", "op1", map[string]any{"command": "printf private >> result.txt"}, false)
	if !c.armCheckpointLocked("session", true) {
		t.Fatal("failed to checkpoint")
	}
	h := c.autoHandoff
	if c.readyToTransferLocked(h) {
		t.Fatal("must settle before switching")
	}
	c.agentActive = false
	if !c.readyToTransferLocked(h) {
		t.Fatal("settled checkpoint did not authorize a transfer")
	}
	seed := h.checkpoint.render()
	if !strings.Contains(seed, "开始验证") || !strings.Contains(seed, "result.txt") ||
		!strings.Contains(seed, "op1") || strings.Contains(seed, "private") {
		t.Fatalf("unexpected receipt: %s", seed)
	}
	c.wf.CurrentTask().Attempt++
	if c.readyToTransferLocked(h) {
		t.Fatal("stale checkpoint applied to a different attempt")
	}
	for i := 0; i < 30; i++ {
		c.checkpoint.add(strings.Repeat("中文", 1000))
	}
	if len(c.checkpoint.Recent) > 6<<10 || !utf8.ValidString(c.checkpoint.Recent) {
		t.Fatal("progress must be bounded and valid UTF-8")
	}
}

func TestDispatchCompactionThreshold(t *testing.T) {
	cfg := map[string]any{"reserveTokens": 4096, "modelOverrides": map[string]any{
		"mock/test": map[string]any{"reserveTokens": 16384},
	}}
	if thresholdDue(20000, 32768, cfg, "mock/other") || !thresholdDue(20000, 32768, cfg, "mock/test") ||
		thresholdDue(16384, 32768, nil, "") || !thresholdDue(16385, 32768, nil, "") {
		t.Fatal("reserve must match PiG defaults and per-model overrides")
	}
	cfg["enabled"] = false
	if thresholdDue(20000, 32768, cfg, "mock/test") {
		t.Fatal("disabled compaction should not apply the reserve")
	}
}
