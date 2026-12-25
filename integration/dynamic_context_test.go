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

// Private entries must never reach the provider or separate a tool call
// from its receipt, including when the session has been resumed.
func checkModelContext(t *testing.T, req mockReq) {
	t.Helper()
	pending := ""
	for _, msg := range req.Messages {
		text := fmt.Sprint(msg.Content)
		if strings.Contains(text, "devflow.usage.") || strings.Contains(text, "l2Saved") || strings.Contains(text, "l3Saved") {
			t.Error("private usage record leaked into the model context")
		}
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
	t.Run("L1 preview", func(t *testing.T) { testReadHistory(t, 512, true) })
	t.Run("ordinary full text", func(t *testing.T) { testReadHistory(t, 256, false) })
}

func testReadHistory(t *testing.T, lines int, previewed bool) {
	dir := t.TempDir()
	half := strings.Repeat("stable log line\n", lines)
	const marker = "OBS_MIDDLE_7321"
	if err := os.WriteFile(filepath.Join(dir, "big.log"), []byte(half+marker+"\n"+half), 0600); err != nil {
		t.Fatal(err)
	}
	var first, packed mockReq
	var savings projectionCheck
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkModelContext(t, req)
		read := receipt(req, "big")
		if step == 6 || step == 7 {
			savings.checkLive(t, dir, step-5)
			checkCachePrefix(t, packed, req)
			packed = req
		}
		if step >= 8 && read != receipt(packed, "big") {
			t.Error("resumed session changed the projected read")
		}
		switch step {
		case 1, 8:
			return tc(fmt.Sprint("role", step), "switch_role", `{"role":"developer-test"}`)
		case 2:
			return tc("big", "read", `{"path":"big.log"}`)
		case 3:
			if strings.Contains(read, "DevFlow 已精简") != previewed || strings.Contains(read, marker) == previewed {
				t.Errorf("unexpected initial read, want L1 preview = %t", previewed)
			}
			first = req
			return tc("one", "bash", `{"command":"printf one"}`)
		case 4:
			checkCachePrefix(t, first, req)
			return tc("two", "bash", `{"command":"printf two"}`)
		case 5:
			initial := receipt(first, "big")
			id := archivedID.FindString(read)
			t.Logf("read bytes: original %d, initial %d, L2 %d", len(half)*2+len(marker)+1, len(initial), len(read))
			if len(first.Messages) > 0 {
				prefix := first
				prefix.Messages = first.Messages[:len(first.Messages)-1] // Only the read body may change.
				checkCachePrefix(t, prefix, req)
			}
			if id == "" || strings.Contains(initial, id) != previewed || !strings.Contains(read, "devflow_obs") || strings.Contains(read, marker) || len(read) >= len(initial) {
				t.Errorf("third send should replace %d-byte read with recallable placeholder, got %d bytes", len(initial), len(read))
			}
			packed = req
			savings = projectionCheck{l2Bytes: len(initial) - len(read)}
			return tc("three", "bash", `{"command":"printf three"}`)
		case 6, 9:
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
	initial, _ := json.Marshal(receipt(first, "big"))
	if err != nil || !bytes.Contains(log, initial) {
		t.Fatalf("projecting tool history should preserve the stored read: %v", err)
	}
	usage := savings.check(t, log, 3, true)
	if len(usage) != 1 || (usage[0].L1Saved > 0) != previewed {
		t.Fatalf("expected L1 = %t and three projected L2 sends: %v", previewed, usage)
	}
	resumed := startHost(t, dir, srv.URL, opts)
	resumed.runCommand(map[string]string{"id": "resume", "type": "switch_session", "sessionPath": path}, "")
	resumed.promptAndWaitRuns("recall", "再次核对日志", 1)
}

// A session resumed on another provider can fold a pending read into the
// first request. Waiting for its reply would invalidate the fresh prefix.
func TestColdProviderResume(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "paused.jsonl")
	original := strings.Repeat("read evidence\n", 300)
	gap := strings.Repeat("more context ", 800)
	log := fmt.Sprintf(`{"type":"session","version":3,"id":"paused","timestamp":"2026-01-01T00:00:00Z","cwd":%q}
{"type":"message","id":"aaaa0001","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"检查日志","timestamp":1767225601000}}
{"type":"message","id":"aaaa0002","parentId":"aaaa0001","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","provider":"prior","model":"local","stopReason":"toolUse","content":[{"type":"toolCall","id":"file","name":"read","arguments":{"path":"log"}}],"timestamp":1767225602000}}
{"type":"message","id":"aaaa0003","parentId":"aaaa0002","timestamp":"2026-01-01T00:00:03Z","message":{"role":"toolResult","toolCallId":"file","toolName":"read","isError":false,"content":[{"type":"text","text":%q}],"timestamp":1767225603000}}
{"type":"message","id":"aaaa0004","parentId":"aaaa0003","timestamp":"2026-01-01T00:00:04Z","message":{"role":"assistant","provider":"prior","model":"local","stopReason":"stop","content":[{"type":"text","text":%q}],"timestamp":1767225604000}}
{"type":"message","id":"aaaa0005","parentId":"aaaa0004","timestamp":"2026-01-01T00:00:05Z","message":{"role":"user","content":"继续","timestamp":1767225605000}}
{"type":"message","id":"aaaa0006","parentId":"aaaa0005","timestamp":"2026-01-01T00:00:06Z","message":{"role":"assistant","provider":"prior","model":"local","stopReason":"stop","content":[{"type":"text","text":"完成"}],"usage":{"input":50,"cacheRead":5000},"timestamp":1767225606000}}
`, dir, original, gap)
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	var first mockReq
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkModelContext(t, req)
		if step == 1 {
			if !archivedID.MatchString(receipt(req, "file")) {
				t.Error("expected the pending read to be shortened on the first request")
			}
			first = req
			return tc("role", "switch_role", `{"role":"developer-test"}`)
		}
		checkCachePrefix(t, first, req)
		return sseReply{Text: "完成"}
	})
	h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
	h.runCommand(map[string]string{"id": "resume", "type": "switch_session", "sessionPath": path}, "")
	h.promptAndWaitRuns("continue", "再次检查", 1)
}

// Each scenario projects one receipt across consecutive requests in one run.
type projectionCheck struct {
	priorRuns, l2Bytes, l3Bytes int
}

// The mock is still holding the next request. Only earlier, successfully
// answered requests can contribute savings, and agent_end has not yet run.
func (p projectionCheck) checkLive(t *testing.T, dir string, sends int) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "agent", "sessions", "*", "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Errorf("expected one active session: %v, %v", files, err)
		return
	}
	log, err := os.ReadFile(files[0])
	if err != nil {
		t.Error(err)
		return
	}
	p.check(t, log, sends, false)
}

type usageRecord struct {
	RunID                          int64
	StartedAt, DurationMS          int64
	Seq, L1Saved, L2Saved, L3Saved int
	NewSavedTokens                 int
	RebuildTokens, CacheRead       *int
}

func (p projectionCheck) check(t *testing.T, log []byte, sends int, settled bool) []usageRecord {
	t.Helper()
	var runs, progress []usageRecord
	for line := range bytes.Lines(log) {
		var entry struct {
			CustomType string
			Data       json.RawMessage
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Error(err)
			continue
		}
		if entry.CustomType != "devflow.usage.v1" && entry.CustomType != "devflow.usage.progress.v1" {
			continue
		}
		var record usageRecord
		if err := json.Unmarshal(entry.Data, &record); err != nil || record.StartedAt <= 0 {
			t.Errorf("invalid usage %s: %v", entry.Data, err)
		}
		if entry.CustomType == "devflow.usage.v1" {
			if record.DurationMS <= 0 {
				t.Errorf("invalid run duration: %+v", record)
			}
			runs = append(runs, record)
		} else {
			progress = append(progress, record)
		}
	}
	completed := p.priorRuns
	if settled {
		completed++
	}
	if len(runs) != completed || len(progress) != sends {
		t.Errorf("expected %d settled runs and %d projected replies, got runs=%v progress=%v", completed, sends, runs, progress)
		return runs
	}
	t.Logf("settled=%t, projected replies=%d, L2=%d L3=%d", settled, sends, progress[sends-1].L2Saved, progress[sends-1].L3Saved)
	for i, snapshot := range progress {
		if i == 0 {
			if snapshot.NewSavedTokens != (p.l2Bytes+p.l3Bytes)/4 || snapshot.RebuildTokens == nil || snapshot.CacheRead == nil {
				t.Errorf("missing initial rebuild forecast or usage: %+v", snapshot)
			}
		} else if snapshot.NewSavedTokens != 0 || snapshot.RebuildTokens != nil || snapshot.CacheRead != nil {
			t.Errorf("repeated rebuild on reuse: %+v", snapshot)
		}
		if snapshot.RunID == 0 || snapshot.RunID != progress[0].RunID || snapshot.StartedAt != progress[0].StartedAt ||
			snapshot.Seq != i+1 || snapshot.L2Saved != (i+1)*p.l2Bytes/4 || snapshot.L3Saved != (i+1)*p.l3Bytes/4 {
			t.Errorf("unexpected cumulative progress after reply %d: %+v", i+1, snapshot)
		}
	}
	if settled {
		run, last := runs[p.priorRuns], progress[len(progress)-1]
		if run.RunID != last.RunID || run.StartedAt != last.StartedAt || run.L2Saved != last.L2Saved || run.L3Saved != last.L3Saved {
			t.Errorf("final usage %+v differs from last progress %+v", run, last)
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
	half := strings.Repeat("task evidence\n", 320)
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(half+marker+"\n"+half), 0600); err != nil {
		t.Fatal(err)
	}
	var dispatch mockReq
	var noteBytes int
	var savings projectionCheck
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkModelContext(t, req)
		if step == 8 || step == 9 {
			if persist {
				savings.checkLive(t, dir, step-7)
			}
			checkCachePrefix(t, dispatch, req)
			dispatch = req
		}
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
			noteBytes = len(receipt(req, "note"))
			if !strings.Contains(receipt(req, "note"), marker) {
				t.Error("T1 completion invalidated the cached read before T2 dispatch")
			}
			if got := receipt(req, "finish1"); !strings.Contains(got, "待派发 · 1/2") || !strings.Contains(got, "T2") || strings.Contains(got, "NOTE_CONFIRMED") {
				t.Errorf("expected compact completion receipt: %s", got)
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
			savings = projectionCheck{priorRuns: 2, l3Bytes: noteBytes - len(note)}
			return tc("verify", "devflow_obs", fmt.Sprintf(`{"action":"search","id":%q,"query":%q}`, archivedID.FindString(note), marker))
		case 8:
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
		usage := savings.check(t, log, 3, true)
		if len(usage) != 3 || usage[0].L3Saved != 0 || usage[1].L3Saved != 0 || usage[2].L3Saved <= 0 {
			t.Fatalf("expected L3 after dispatch only: %v", usage)
		}
		return
	}
	files, err := filepath.Glob(filepath.Join(dir, "state", "*", "observations-*"))
	if err != nil || len(files) != 0 {
		t.Fatalf("unexpected persistent observation in --no-session: %v, %v", files, err)
	}
}
