package integration

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devflow/internal/workflow"
)

func singleTaskPlan(step int) sseReply {
	switch step {
	case 1:
		return tc("role", "switch_role", `{"role":"architect"}`)
	case 2:
		return tc("plan", "task_workflow", `{"action":"plan","summary":"完成导出","orchestration":"required","tasks":[{"id":"T1","role":"developer-test","task":"生成报表并校验"}]}`)
	default:
		return sseReply{Text: "OLD_PLAN_MARKER"}
	}
}

// A tool response is the last exchange in the old session. The mock never
// requests a session switch or reports task completion before that point.
func startCheckpointLLM(t *testing.T, promptTokens int) *httptest.Server {
	t.Helper()
	return startMockLLM(t, func(step int, req mockReq) sseReply {
		switch step {
		case 1, 2, 3:
			return singleTaskPlan(step)
		case 4:
			if !strings.Contains(fmt.Sprint(req.Messages), "任务派发 · T1") {
				t.Error("expected automatic dispatch of T1")
			}
			write := tc("progress", "bash", `{"command":"printf x >> report.txt"}`)
			write.PromptTokens = promptTokens
			return write
		case 5:
			messages := fmt.Sprint(req.Messages)
			for _, want := range []string{"DevFlow 跨会话交接背景", "执行中检查点", "bash", "report.txt", "继续执行", "T1", "生成报表并校验"} {
				if !strings.Contains(messages, want) {
					t.Errorf("missing %q in resumed task", want)
				}
			}
			if strings.Contains(messages, "OLD_PLAN_MARKER") || strings.Contains(messages, "# Conversation") || strings.Contains(messages, "printf x") {
				t.Error("expected a fresh session immediately after the tool, without compaction")
			}
			return tc("done", "task_workflow", `{"action":"complete","taskId":"T1","completionSummary":"报表已生成并校验"}`)
		case 6:
			if !strings.Contains(lastToolResultText(req), "工作流全部任务已完成") {
				t.Errorf("resumed T1 did not complete: %s", lastToolResultText(req))
			}
		default:
			t.Errorf("unexpected request after checkpoint: %d", step)
		}
		return sseReply{Text: "HANDOFF_FINISHED"}
	})
}

func TestCheckpointBeforeCompaction(t *testing.T) {
	if !autoHandoffHost() {
		t.Skip("requires a host supporting automatic session replacement")
	}
	// The mock has a 32,768 token window. Exercise each trigger independently
	// and a jump across both limits in one tool call.
	for _, tt := range []struct {
		name            string
		tokens, reserve int
	}{
		{"usage", 28000, 4096}, // 85.4%, below the host's 87.5% threshold.
		{"host-threshold", 20000, 16384},
		{"both", 31000, 4096},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			setAgentSettings(t, dir, fmt.Sprintf(`{"compaction":{"enabled":true,"keepRecentTokens":512,"reserveTokens":%d}}`, tt.reserve))
			srv := startCheckpointLLM(t, tt.tokens)
			h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
			before := h.sessionStats()
			h.promptAndWaitRuns("work", "开始工作", 3)
			incoming, done := checkHandoffSession(t, before, h.sessionStats())
			if task := incoming.CurrentTask(); task == nil || task.ID != "T1" || task.Status != workflow.TaskInProgress || task.Attempt != 1 {
				t.Fatalf("expected an in-progress T1, got %+v", task)
			}
			if len(done.Tasks) != 1 || done.Tasks[0].Attempt != 1 {
				t.Errorf("checkpoint repeated a task: %+v", done.Tasks)
			}
			if data, err := os.ReadFile(filepath.Join(dir, "report.txt")); err != nil || string(data) != "x" {
				t.Fatalf("expected one write before switching: %q, %v", data, err)
			}
			h.runCommand(map[string]string{"id": "old", "type": "switch_session", "sessionPath": before.SessionFile}, "")
			h.sendCommand("retired", "/devflow status", "已转出")
		})
	}
}

func TestHandoffBeforeRedispatch(t *testing.T) {
	if !autoHandoffHost() {
		t.Skip("requires a host supporting automatic session replacement")
	}
	for _, command := range []string{"retry", "resume"} {
		t.Run(command, func(t *testing.T) {
			dir := t.TempDir()
			setAgentSettings(t, dir, `{"compaction":{"enabled":false}}`)
			srv := startMockLLM(t, func(step int, req mockReq) sseReply {
				switch step {
				case 1, 2, 3:
					return singleTaskPlan(step)
				case 4:
					return tc("block", "task_workflow", `{"action":"block","taskId":"T1","reason":"等待输入"}`)
				case 5:
					return sseReply{Text: "任务暂停", PromptTokens: 27000}
				case 6:
					messages := fmt.Sprint(req.Messages)
					if !strings.Contains(messages, "任务派发 · T1") || !strings.Contains(messages, "DevFlow 跨会话交接背景") || strings.Contains(messages, "OLD_PLAN_MARKER") {
						t.Error("expected the command to dispatch T1 in a fresh session")
					}
					return tc("done", "task_workflow", `{"action":"complete","taskId":"T1","completionSummary":"报表已完成"}`)
				case 7:
					return sseReply{Text: "完成"}
				default:
					t.Errorf("unexpected request after %s: %d", command, step)
					return sseReply{Text: "结束"}
				}
			})
			h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
			before := h.sessionStats()
			h.promptAndWaitRuns("work", "开始工作", 2)
			h.expectIdleWarning("任务已阻塞")
			if h.sessionStats().SessionID != before.SessionID {
				t.Fatal("unexpected handoff while blocked")
			}
			h.promptAndWaitRuns("continue", "/devflow "+command, 1)
			_, done := checkHandoffSession(t, before, h.sessionStats())
			if len(done.Tasks) != 1 || done.Tasks[0].Attempt != 2 {
				t.Errorf("expected exactly one retry: %+v", done.Tasks)
			}
		})
	}
}
