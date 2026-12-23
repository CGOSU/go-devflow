package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOrdinaryTUIHandoff(t *testing.T) {
	bin := os.Getenv("PIG_BIN")
	if os.Getenv("DEVFLOW_BUILT") != "1" || bin == "" {
		t.Skip("requires a fused DevFlow binary")
	}
	expect, err := exec.LookPath("expect")
	if err != nil {
		t.Skip("expect is required to drive a pseudo-terminal")
	}
	dir := t.TempDir()
	setAgentSettings(t, dir, `{"compaction":{"enabled":true,"keepRecentTokens":512,"reserveTokens":4096}}`)
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkModelContext(t, req)
		switch step {
		case 1:
			return tc("role", "switch_role", `{"role":"developer-test"}`)
		case 2:
			r := tc("save", "write", `{"path":"answer.txt","content":"RAW_TUI_BODY"}`)
			r.PromptTokens = 31000
			return r
		case 3:
			text := fmt.Sprint(req.Messages)
			if !strings.Contains(text, "【继续执行】") || !strings.Contains(text, "answer.txt") ||
				strings.Contains(text, "RAW_TUI_BODY") || strings.Contains(text, "/devflow _handoff") {
				t.Error("expected the TUI to continue from the completed write in a fresh session")
			}
		default:
			t.Errorf("unexpected TUI request %d", step)
		}
		return sseReply{Text: "HANDOFF_FINISHED"}
	})
	logs := runTUIHandoff(t, bin, expect, dir, srv.URL)
	before := readOrdinaryLog(t, logs[0], "devflow.ordinary.checkpoint.v1")
	after := readOrdinaryLog(t, logs[1], "devflow.ordinary.received.v1")
	if before.elapsedMS <= 0 || before.elapsedMS != after.elapsedMS {
		t.Fatalf("ordinary task timer changed across handoff: %dms → %dms", before.elapsedMS, after.elapsedMS)
	}
}

type ordinaryLog struct {
	parent     string
	elapsedMS  int64
	continuing bool
}

func readOrdinaryLog(t *testing.T, path, kind string) ordinaryLog {
	t.Helper()
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out ordinaryLog
	var count int
	for line := range bytes.Lines(log) {
		var e struct {
			Type, ParentSession, CustomType string
			Data                            json.RawMessage
		}
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "compaction" || strings.HasPrefix(e.CustomType, "devflow.workflow.") {
			t.Fatalf("unexpected %s %s in ordinary handoff", e.Type, e.CustomType)
		}
		if e.Type == "session" {
			out.parent = e.ParentSession
		}
		if e.CustomType == kind {
			var transfer struct {
				ElapsedMS int64
				Continue  bool
			}
			if err := json.Unmarshal(e.Data, &transfer); err != nil {
				t.Fatal(err)
			}
			out.elapsedMS, out.continuing = transfer.ElapsedMS, transfer.Continue
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one %s in %s, got %d", kind, path, count)
	}
	return out
}

func checkOrdinarySession(t *testing.T, before, after sessionStats, continuing bool) {
	t.Helper()
	if before.SessionID == "" || after.SessionID == "" || before.SessionID == after.SessionID {
		t.Fatalf("expected replacement, got %q → %q", before.SessionID, after.SessionID)
	}
	source := readOrdinaryLog(t, before.SessionFile, "devflow.ordinary.checkpoint.v1")
	dest := readOrdinaryLog(t, after.SessionFile, "devflow.ordinary.received.v1")
	if dest.parent != before.SessionFile || source.continuing != continuing || dest.continuing != continuing {
		t.Fatalf("unexpected handoff from %s: source=%+v dest=%+v", before.SessionFile, source, dest)
	}
}

func TestOrdinaryCheckpointBeforeCompaction(t *testing.T) {
	if !autoHandoffHost() {
		t.Skip("requires a host supporting automatic session replacement")
	}
	for _, tt := range []struct {
		name            string
		tokens, reserve int
	}{
		{"usage", 28000, 4096},           // Above 85%, below the host threshold.
		{"host-threshold", 20000, 16384}, // Below 80%, but the host needs to compact.
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			setAgentSettings(t, dir, fmt.Sprintf(`{"compaction":{"enabled":true,"keepRecentTokens":512,"reserveTokens":%d}}`, tt.reserve))
			const goal = "生成 ORDINARY_REPORT 并核实结果"
			var prefix mockReq
			srv := startMockLLM(t, func(step int, req mockReq) sseReply {
				checkModelContext(t, req)
				switch step {
				case 1:
					return tc("role", "switch_role", `{"role":"developer-test"}`)
				case 2:
					// Give PiG a preceding exchange it can actually compact.
					return sseReply{Text: strings.Repeat("历史说明", 1500)}
				case 3:
					prefix = req
					return tc("probe", "bash", `{"command":"printf PRIVATE_RESULT"}`)
				case 4:
					checkCachePrefix(t, prefix, req)
					if !strings.Contains(receipt(req, "probe"), "PRIVATE_RESULT") {
						t.Error("the source did not receive the tool result")
					}
					r := tc("save", "bash", `{"command":"printf x >> report.txt"}`)
					r.PromptTokens = tt.tokens
					return r
				case 5:
					text := fmt.Sprint(req.Messages)
					for _, want := range []string{"DevFlow 跨会话交接背景", goal, "report.txt", "【继续执行】", "当前角色：开发测试（developer-test）"} {
						if !strings.Contains(text, want) {
							t.Errorf("missing %q in resumed request", want)
						}
					}
					for _, avoid := range []string{"PRIVATE_RESULT", "printf x", "# Conversation", "职责恢复门已激活"} {
						if strings.Contains(text, avoid) {
							t.Errorf("unexpected %q in resumed request", avoid)
						}
					}
					prefix = req
					return tc("finish", "bash", `{"command":"printf y >> report.txt"}`)
				case 6:
					checkCachePrefix(t, prefix, req)
				default:
					t.Errorf("unexpected request %d after resuming", step)
				}
				return sseReply{Text: "核实完毕"}
			})
			h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
			before := h.sessionStats()
			h.promptAndWaitRuns("setup", "整理历史记录", 1)
			h.promptAndWaitRuns("work", goal, 2)
			after := h.sessionStats()
			checkOrdinarySession(t, before, after, true)
			// Neither branch may authorize another continuation when reopened.
			for i, s := range []sessionStats{before, after} {
				h.runCommand(map[string]string{"id": fmt.Sprint("reopen", i), "type": "switch_session", "sessionPath": s.SessionFile}, "")
				if got := h.sessionStats().SessionID; got != s.SessionID {
					t.Fatalf("reopened %q, want %q", got, s.SessionID)
				}
			}
			if data, err := os.ReadFile(filepath.Join(dir, "report.txt")); err != nil || string(data) != "xy" {
				t.Fatalf("expected one write per session, got %q: %v", data, err)
			}
		})
	}
}

func TestOrdinaryHandoffAtReplyBoundary(t *testing.T) {
	if !autoHandoffHost() {
		t.Skip("requires a host supporting automatic session replacement")
	}
	for _, tokens := range []int{26000, 27000} {
		t.Run(fmt.Sprint(tokens), func(t *testing.T) {
			dir := t.TempDir()
			setAgentSettings(t, dir, `{"compaction":{"enabled":false}}`)
			wantNew := tokens == 27000 // 82.4% of the local model's window.
			var prefix mockReq
			srv := startMockLLM(t, func(step int, req mockReq) sseReply {
				checkModelContext(t, req)
				switch step {
				case 1:
					return tc("role", "switch_role", `{"role":"developer-test"}`)
				case 2:
					prefix = req
					r := tc("check", "bash", `{"command":"printf CHECK_OK"}`)
					r.PromptTokens = tokens
					return r
				case 3:
					checkCachePrefix(t, prefix, req)
					if !strings.Contains(receipt(req, "check"), "CHECK_OK") {
						t.Error("premature handoff below 85%")
					}
					return sseReply{Text: "确认发布到哪个环境？", PromptTokens: tokens}
				case 4:
					text := fmt.Sprint(req.Messages)
					if !strings.Contains(text, "USER_REPLY") || strings.Contains(text, "【继续执行】") {
						t.Error("text-only stop must wait for the user")
					}
					if !strings.Contains(text, "RELEASE_TARGET") || !strings.Contains(text, "确认发布到哪个环境") ||
						strings.Contains(text, "DevFlow 跨会话交接背景") != wantNew {
						t.Error("unexpected context after the reply boundary")
					}
				default:
					t.Errorf("unexpected additional request %d", step)
				}
				return sseReply{Text: "明白了"}
			})
			h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
			before := h.sessionStats()
			h.promptAndWaitRuns("check", "核实 RELEASE_TARGET", 1)
			after := h.sessionStats()
			if wantNew {
				// agent_end precedes the deferred command. A silent handoff
				// produces no second agent_end to use as a synchronization point.
				deadline := time.Now().Add(3 * time.Second)
				for after.SessionID == before.SessionID && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
					after = h.sessionStats()
				}
				if before.SessionID == after.SessionID {
					t.Fatal("expected a fresh session waiting for user input")
				}
			} else if before.SessionID != after.SessionID {
				t.Fatal("unexpected handoff below 80%")
			}
			h.promptAndWaitRuns("reply", "USER_REPLY 测试环境", 1)
			if wantNew {
				checkOrdinarySession(t, before, h.sessionStats(), false)
			}
		})
	}
}

// A long task can cross more than one window. An overfull first request
// in a replacement must not recursively start another identical session.
func TestOrdinaryRepeatedHandoff(t *testing.T) {
	if !autoHandoffHost() {
		t.Skip("requires a host supporting automatic session replacement")
	}
	dir := t.TempDir()
	setAgentSettings(t, dir, `{"compaction":{"enabled":false}}`)
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		checkModelContext(t, req)
		text := fmt.Sprint(req.Messages)
		switch step {
		case 1:
			return tc("role", "switch_role", `{"role":"developer-test"}`)
		case 2, 5:
			r := tc(fmt.Sprint("save", step), "bash", fmt.Sprintf(`{"command":"printf x >> report%d.txt"}`, step))
			r.PromptTokens = 28000
			return r
		case 3:
			r := tc("high", "bash", `{"command":"printf KEEP_SAME_SESSION"}`)
			r.PromptTokens = 28000
			return r
		case 4:
			if !strings.Contains(receipt(req, "high"), "KEEP_SAME_SESSION") {
				t.Error("immediate second handoff despite no room in replacement")
			}
			return tc("low", "bash", `{"command":"printf ok"}`)
		case 6:
			for _, want := range []string{"ORIGINAL_GOAL", "report2.txt", "report5.txt", "【继续执行】", "DevFlow 跨会话交接背景"} {
				if strings.Count(text, want) != 1 {
					t.Errorf("expected one occurrence of %q after two handoffs", want)
				}
			}
		default:
			t.Errorf("unexpected request %d", step)
		}
		return sseReply{Text: "done"}
	})
	h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
	h.promptAndWaitRuns("work", "ORIGINAL_GOAL", 3)
	files, err := filepath.Glob(filepath.Join(dir, "agent", "sessions", "*", "*.jsonl"))
	if err != nil || len(files) != 3 {
		t.Fatalf("expected three sessions: %v %v", files, err)
	}
}
