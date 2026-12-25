package sol

import (
	"strconv"
	"strings"
)

// Reconstruct the queue from verified receipts on this branch. Reading the
// current workflow state instead would leak later completions into replay.
type workflowHorizon struct {
	remaining map[string]bool // includes the active task
	replies   int
	samples   int
}

// Only count a task once the matching workflow receipt has closed its scope.
// A blocked or retried task starts a fresh scope without adding a sample.
func (h *workflowHorizon) close(args map[string]any, taskID string, elapsed int) {
	switch args["action"] {
	case "plan":
		*h = workflowHorizon{remaining: plannedTasks(args, nil)}
	case "replan":
		h.remaining = plannedTasks(args, h.remaining)
	case "complete":
		if !h.remaining[taskID] || elapsed <= 0 {
			*h = workflowHorizon{}
			return
		}
		h.replies += elapsed
		h.samples++
		delete(h.remaining, taskID)
	}
}

func plannedTasks(args map[string]any, prior map[string]bool) map[string]bool {
	next := make(map[string]bool)
	if args["action"] == "replan" {
		retained, _ := args["retainTaskIds"].([]any)
		for _, raw := range retained {
			id, _ := raw.(string)
			if !prior[id] {
				return nil
			}
			next[id] = true
		}
	}
	tasks, _ := args["tasks"].([]any)
	for i, raw := range tasks {
		task, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		id, _ := task["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			// Match workflow.normalizeSteps for omitted task IDs.
			id = "T" + strconv.Itoa(i+1)
		}
		if next[id] {
			return nil
		}
		next[id] = true
	}
	return next
}

func (h *workflowHorizon) estimate(taskID string, elapsed int) (float64, bool) {
	if !h.remaining[taskID] || elapsed < 0 {
		return 0, false
	}
	// Give one short chat's worth of weight to the prior. This also lets the
	// first dispatch use the queue without observing its own completion.
	mean := (float64(h.replies) + minFutureReads) / float64(h.samples+1)
	// Overruns in the current task do not consume the next task's budget.
	current := max(0, mean-float64(elapsed))
	return current + float64(len(h.remaining)-1)*mean, true
}
