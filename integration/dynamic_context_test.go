package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var archivedID = regexp.MustCompile(`df_[a-f0-9]{24}`)

// Each reply in these scenarios calls one tool. Both its call and its receipt
// must remain adjacent in the messages actually submitted to the provider.
func checkToolPairs(t *testing.T, req mockReq) {
	t.Helper()
	pending := ""
	for _, msg := range req.Messages {
		if pending != "" || msg.Role == "tool" {
			if pending == "" || msg.Role != "tool" || msg.ToolCallID != pending {
				t.Errorf("tool call %q followed by %s %q", pending, msg.Role, msg.ToolCallID)
			}
			pending = ""
		}
		if len(msg.ToolCalls) == 1 {
			pending = msg.ToolCalls[0].ID
		}
	}
	if pending != "" {
		t.Errorf("missing receipt for %q", pending)
	}
}

func receipt(req mockReq, id string) string {
	for _, msg := range req.Messages {
		if msg.Role == "tool" && msg.ToolCallID == id {
			return fmt.Sprint(msg.Content)
		}
	}
	return ""
}

func checkCachePrefix(t *testing.T, prev, next mockReq) {
	t.Helper()
	n := len(prev.Messages)
	if n == 0 || len(prev.Tools) == 0 || !bytes.Equal(prev.Tools, next.Tools) || n >= len(next.Messages) || !reflect.DeepEqual(prev.Messages, next.Messages[:n]) {
		t.Error("expected append-only message and tool declaration prefix")
	}
}

func TestPreviewAgesAndRemainsRecallable(t *testing.T) {
	dir := t.TempDir()
	half := strings.Repeat("stable log line\n", 512)
	const marker = "OBS_MIDDLE_7321"
	if err := os.WriteFile(filepath.Join(dir, "big.log"), []byte(half+marker+"\n"+half), 0600); err != nil {
		t.Fatal(err)
	}
	var first, packed mockReq
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkToolPairs(t, req)
		read := receipt(req, "big")
		switch step {
		case 1, 8:
			return tc(fmt.Sprint("role", step), "switch_role", `{"role":"developer-test"}`)
		case 2:
			return tc("big", "read", `{"path":"big.log"}`)
		case 3:
			if !strings.Contains(read, "DevFlow 已精简") || strings.Contains(read, marker) {
				t.Error("first request should contain the preview without the archived middle")
			}
			first = req
			return tc("one", "bash", `{"command":"printf one"}`)
		case 4:
			checkCachePrefix(t, first, req)
			return tc("two", "bash", `{"command":"printf two"}`)
		case 5:
			preview := receipt(first, "big")
			id := archivedID.FindString(preview)
			t.Logf("read bytes: original %d, L1 %d, L2 %d", len(half)*2+len(marker)+1, len(preview), len(read))
			if len(first.Messages) > 0 {
				prefix := first
				prefix.Messages = first.Messages[:len(first.Messages)-1] // Only the read body may change.
				checkCachePrefix(t, prefix, req)
			}
			if id == "" || !strings.Contains(read, id) || !strings.Contains(read, "devflow_obs") || len(read) >= len(preview) {
				t.Errorf("third send should replace %d-byte preview with recallable placeholder, got %d bytes", len(preview), len(read))
			}
			packed = req
			return tc("three", "bash", `{"command":"printf three"}`)
		case 6, 9:
			if step == 6 {
				checkCachePrefix(t, packed, req)
			}
			return tc(fmt.Sprint("lookup", step), "devflow_obs", fmt.Sprintf(`{"action":"search","id":%q,"query":%q}`, archivedID.FindString(read), marker))
		case 7, 10:
			if !strings.Contains(lastToolResultText(req), marker) {
				t.Errorf("missing archived evidence at step %d: %s", step, lastToolResultText(req))
			}
		default:
			t.Errorf("unexpected request %d", step)
		}
		return sseReply{Text: "done"}
	})
	opts := hostOptions{persistSession: true}
	h := startHost(t, dir, srv.URL, opts)
	h.promptAndWaitRuns("age", "检查日志", 1)
	h.sendCommand("history", "/devflow status", "历史预览 1 条 · 工作流只读结果 0 条")
	path := h.sessionStats().SessionFile
	h.closeHost()
	log, err := os.ReadFile(path)
	preview, _ := json.Marshal(receipt(first, "big"))
	if err != nil || !bytes.Contains(log, preview) {
		t.Fatalf("projecting tool history should preserve the stored preview: %v", err)
	}
	usage := readRunUsage(t, log)
	if len(usage) != 1 || usage[0]["l1Saved"] <= 0 || usage[0]["l2Saved"] != int64(3*(len(receipt(first, "big"))-len(receipt(packed, "big")))/4) || usage[0]["l3Saved"] != 0 {
		t.Fatalf("expected one L1 and three projected L2 sends: %v", usage)
	}
	resumed := startHost(t, dir, srv.URL, opts)
	resumed.runCommand(map[string]string{"id": "resume", "type": "switch_session", "sessionPath": path}, "")
	resumed.promptAndWaitRuns("recall", "再次核对日志", 1)
}

func readRunUsage(t *testing.T, log []byte) []map[string]int64 {
	t.Helper()
	var runs []map[string]int64
	for line := range bytes.Lines(log) {
		var entry struct {
			CustomType string
			Data       json.RawMessage
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.CustomType == "devflow.usage.v1" {
			var run map[string]int64
			if err := json.Unmarshal(entry.Data, &run); err != nil || run["durationMs"] <= 0 || run["startedAt"] <= 0 {
				t.Fatalf("invalid run %s: %v", entry.Data, err)
			}
			runs = append(runs, run)
		}
	}
	return runs
}

func TestCompletedTaskProjectsReadOnDispatch(t *testing.T) {
	for _, persist := range []bool{false, true} {
		t.Run(fmt.Sprintf("persist=%t", persist), func(t *testing.T) {
			testCompletedTaskProjectsRead(t, persist)
		})
	}
}

func testCompletedTaskProjectsRead(t *testing.T, persist bool) {
	dir := t.TempDir()
	const marker = "READ_MIDDLE_1987"
	half := strings.Repeat("task evidence\n", 160)
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(half+marker+"\n"+half), 0600); err != nil {
		t.Fatal(err)
	}
	var dispatch mockReq
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkToolPairs(t, req)
		switch step {
		case 1:
			return tc("role", "switch_role", `{"role":"architect"}`)
		case 2:
			return tc("plan", "task_workflow", `{"action":"plan","summary":"核验并记录","orchestration":"required","tasks":[{"id":"T1","role":"developer-test","task":"核验"},{"id":"T2","role":"docs-commit","task":"记录","dependsOn":["T1"]}]}`)
		case 3:
			return sseReply{Text: "ready"}
		case 4:
			return tc("note", "read", `{"path":"note.txt"}`)
		case 5:
			if !strings.Contains(receipt(req, "note"), marker) {
				t.Error("active task lost its read result")
			}
			return tc("finish1", "task_workflow", `{"action":"complete","taskId":"T1","completionSummary":"NOTE_CONFIRMED","verification":["NOTE_TEST_PASS"]}`)
		case 6:
			if !strings.Contains(receipt(req, "note"), marker) {
				t.Error("T1 completion invalidated the cached read before T2 dispatch")
			}
			return sseReply{Text: "ready"}
		case 7:
			text := fmt.Sprint(req.Messages)
			for _, want := range []string{"任务派发 · T2", "NOTE_CONFIRMED", "NOTE_TEST_PASS"} {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q on T2 dispatch", want)
				}
			}
			note := receipt(req, "note")
			t.Logf("read bytes: original %d, L3 %d", len(half)*2+len(marker)+1, len(note))
			if !strings.Contains(note, "devflow_obs") || !archivedID.MatchString(note) || strings.Contains(note, marker) || len(note) >= len(half)*2 {
				t.Errorf("expected short receipt after T1, got %d bytes", len(note))
			}
			dispatch = req
			return tc("verify", "devflow_obs", fmt.Sprintf(`{"action":"search","id":%q,"query":%q}`, archivedID.FindString(note), marker))
		case 8:
			checkCachePrefix(t, dispatch, req)
			if !strings.Contains(lastToolResultText(req), marker) {
				t.Error("T2 could not recall the evidence from T1")
			}
			return tc("finish2", "task_workflow", `{"action":"complete","taskId":"T2","completionSummary":"已记录"}`)
		case 9:
			if !strings.Contains(lastToolResultText(req), "工作流全部任务已完成") {
				t.Error("T2 failed to finish")
			}
		default:
			t.Errorf("unexpected request %d", step)
		}
		return sseReply{Text: "done"}
	})
	h := startHost(t, dir, srv.URL, hostOptions{persistSession: persist})
	h.promptAndWaitRuns("project", "开始核验", 3)
	h.sendCommand("done", "/devflow status", "历史预览 0 条 · 工作流只读结果 1 条")
	if persist {
		log, err := os.ReadFile(h.sessionStats().SessionFile)
		if err != nil {
			t.Fatal(err)
		}
		usage := readRunUsage(t, log)
		if len(usage) != 3 || usage[0]["l3Saved"] != 0 || usage[1]["l3Saved"] != 0 || usage[2]["l3Saved"] <= 0 {
			t.Fatalf("expected L3 after dispatch only: %v", usage)
		}
		return
	}
	files, err := filepath.Glob(filepath.Join(dir, "state", "*", "observations-*"))
	if err != nil || len(files) != 0 {
		t.Fatalf("unexpected persistent observation in --no-session: %v, %v", files, err)
	}
}
