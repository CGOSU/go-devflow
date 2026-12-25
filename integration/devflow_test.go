// The integration suite runs against a real PiG 0.9.5 binary when PIG_BIN is set.
// No external model, credentials, or user PiG configuration are used.
package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"devflow/internal/workflow"
)

type mockReq struct {
	Tools    json.RawMessage `json:"tools"`
	Messages []struct {
		Role       string `json:"role"`
		Content    any    `json:"content"`
		ToolCallID string `json:"tool_call_id"`
		ToolCalls  []struct {
			ID       string
			Function json.RawMessage
		} `json:"tool_calls"`
	} `json:"messages"`
}

type sseReply struct {
	Text         string
	PromptTokens int
	ToolCalls    []struct {
		ID   string
		Name string
		Args string
	}
}

func startMockLLM(t *testing.T, handler func(step int, req mockReq) sseReply) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req mockReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		mu.Lock()
		step++
		n := step
		mu.Unlock()

		reply := handler(n, req)
		w.Header().Set("Content-Type", "text/event-stream")
		tokens := reply.PromptTokens
		if tokens == 0 {
			tokens = 40
		}
		if len(reply.ToolCalls) > 0 {
			var tcs []map[string]any
			for i, tc := range reply.ToolCalls {
				tcs = append(tcs, map[string]any{
					"index": i,
					"id":    tc.ID,
					"type":  "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Args,
					},
				})
			}
			chunk, _ := json.Marshal(map[string]any{
				"id": "mock", "object": "chat.completion.chunk", "model": "local",
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": tcs}, "finish_reason": nil}},
			})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
			fmt.Fprintf(w, `data: {"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":%d,"completion_tokens":8,"total_tokens":%d}}`+"\n\n", tokens, tokens+8)
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		text := reply.Text
		if text == "" {
			text = "ok"
		}
		chunk, _ := json.Marshal(map[string]any{
			"id": "mock", "object": "chat.completion.chunk", "model": "local",
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}},
		})
		fmt.Fprintf(w, "data: %s\n\n", chunk)
		fmt.Fprintf(w, `data: {"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":8,"total_tokens":%d}}`+"\n\n", tokens, tokens+8)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func tc(id, name, args string) sseReply {
	return sseReply{
		ToolCalls: []struct{ ID, Name, Args string }{{ID: id, Name: name, Args: args}},
	}
}

type pigHost struct {
	t         *testing.T
	in        *json.Encoder
	lines     *bufio.Scanner
	closeHost func()
}

func mustCacheDir(t *testing.T) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type hostOptions struct {
	persistSession bool
	install        bool
	enableSkills   bool
	untrusted      bool
}

func setMockModel(t *testing.T, agent, url string) {
	t.Helper()
	models := fmt.Sprintf(`{"providers":{"devflowmock":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"mock-only","models":[{"id":"local","name":"local","contextWindow":32768,"maxTokens":2048}]}}}`, url)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
}

func startHost(t *testing.T, dir, url string, opts hostOptions) *pigHost {
	t.Helper()
	bin := os.Getenv("PIG_BIN")
	if bin == "" {
		t.Skip("set PIG_BIN to run the PiG integration test")
	}
	extension, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	setMockModel(t, agent, url)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	t.Cleanup(cancel)

	args := []string{
		"--offline", "--agent-dir", agent, "--mode", "rpc",
		"--no-mcp", "--no-context-files",
		"--model", "devflowmock/local",
	}
	if opts.untrusted {
		args = append(args, "--no-approve")
	} else {
		args = append(args, "--approve")
	}
	if !opts.enableSkills {
		args = append(args, "--no-skills")
	}
	if !opts.persistSession {
		args = append(args, "--no-session")
	}
	if !opts.install && os.Getenv("DEVFLOW_BUILT") != "1" {
		args = append(args, "--no-extensions", "-e", extension)
	}
	modules, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir,
		"DEVFLOW_STATE_DIR=" + filepath.Join(dir, "state"),
		"PATH=" + os.Getenv("PATH"),
		"TMPDIR=" + agent,
		"GOCACHE=" + filepath.Join(mustCacheDir(t), "go-build"),
		"GOTOOLCHAIN=local",
		"GOPROXY=off",
		"GOMODCACHE=" + strings.TrimSpace(string(modules)),
		"PIG_OFFLINE=1",
		"PIG_CODING_AGENT_DIR=" + agent,
	}
	if realHome, err := os.UserHomeDir(); err == nil && realHome != "" {
		miseEnv := func(key, rel string) string {
			if v := os.Getenv(key); v != "" {
				return key + "=" + v
			}
			return key + "=" + filepath.Join(realHome, rel)
		}
		cmd.Env = append(cmd.Env,
			miseEnv("MISE_DATA_DIR", filepath.Join(".local", "share", "mise")),
			miseEnv("MISE_CONFIG_DIR", filepath.Join(".config", "mise")),
			miseEnv("MISE_CACHE_DIR", filepath.Join(".cache", "mise")),
			miseEnv("MISE_STATE_DIR", filepath.Join(".local", "state", "mise")),
		)
	}
	if opts.install {
		install := exec.CommandContext(ctx, "sh", "packaging/install.sh")
		install.Dir = extension
		install.Env = append(cmd.Env, "PIG_BIN="+bin)
		if out, err := install.CombinedOutput(); err != nil {
			t.Fatalf("install: %v\n%s", err, out)
		}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	closeHost := sync.OnceFunc(func() {
		_ = stdin.Close()
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log("stderr:\n" + stderr.String())
		}
	})
	t.Cleanup(closeHost)
	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, 2<<20)
	return &pigHost{t: t, in: json.NewEncoder(stdin), lines: lines, closeHost: closeHost}
}

func (h *pigHost) sendCommand(id, cmd, expectNotify string) {
	h.t.Helper()
	h.runCommand(map[string]string{"type": "prompt", "id": id, "message": cmd}, expectNotify)
}

func (h *pigHost) runCommand(command map[string]string, expectNotify string) {
	h.t.Helper()
	id := command["id"]
	if err := h.in.Encode(command); err != nil {
		h.t.Fatal(err)
	}
	notified, responded := expectNotify == "", false
	for h.lines.Scan() {
		var e struct {
			Type, ID, Method string
			Message          json.RawMessage
			Success          bool
		}
		if err := json.Unmarshal(h.lines.Bytes(), &e); err != nil {
			h.t.Fatal(err)
		}
		var msg string
		_ = json.Unmarshal(e.Message, &msg)
		if e.Type == "extension_ui_request" && e.Method == "confirm" {
			_ = h.in.Encode(map[string]any{"type": "extension_ui_response", "id": e.ID, "confirmed": true})
			continue
		}
		if e.Type == "extension_ui_request" && e.Method == "notify" {
			if expectNotify != "" && strings.Contains(msg, expectNotify) {
				notified = true
			}
		}
		if e.Type == "response" && e.ID == id {
			if !e.Success {
				h.t.Fatalf("%s failed: %s", id, h.lines.Text())
			}
			responded = true
		}
		if e.Type == "extension_error" {
			h.t.Fatalf("%s extension_error: %s", id, h.lines.Text())
		}
		if notified && responded {
			return
		}
	}
	h.t.Fatalf("host exited before command %s completed", id)
}

func (h *pigHost) promptAndWaitRuns(id, message string, expectedRuns int) {
	h.t.Helper()
	if err := h.in.Encode(map[string]string{"type": "prompt", "id": id, "message": message}); err != nil {
		h.t.Fatal(err)
	}
	runs, responded := 0, false
	for h.lines.Scan() {
		var e struct {
			Type, ID, Method string
			Success          bool
		}
		if err := json.Unmarshal(h.lines.Bytes(), &e); err != nil {
			h.t.Fatal(err)
		}
		if e.Type == "extension_ui_request" && e.Method == "confirm" {
			h.t.Fatalf("%s requested confirmation during automatic execution: %s", id, h.lines.Text())
		}
		if e.Type == "extension_error" {
			h.t.Fatalf("%s extension_error: %s", id, h.lines.Text())
		}
		if e.Type == "response" && e.ID == id {
			if !e.Success {
				h.t.Fatalf("%s failed: %s", id, h.lines.Text())
			}
			responded = true
		}
		if e.Type == "agent_end" {
			runs++
		}
		if responded && runs >= expectedRuns {
			return
		}
	}
	h.t.Fatalf("host exited before %s completed (%d/%d runs)", id, runs, expectedRuns)
}

func lastToolResultText(req mockReq) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "tool" {
			return fmt.Sprint(req.Messages[i].Content)
		}
	}
	return ""
}

func TestInstalledCommandInAnotherDirectory(t *testing.T) {
	if os.Getenv("DEVFLOW_BUILT") == "1" {
		t.Skip("fused binary already contains DevFlow")
	}
	h := startHost(t, t.TempDir(), "http://127.0.0.1:1", hostOptions{install: true})
	h.sendCommand("installed", "/devflow status", "工作流策略")
}

func TestSingleSessionRolesAndBoundaries(t *testing.T) {
	dir := t.TempDir()
	var results []string
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		if step > 1 {
			results = append(results, lastToolResultText(req))
		}
		switch step {
		case 1:
			return tc("c1", "switch_role", `{"role":"architect"}`)
		case 2:
			// Architect attempting write should be blocked
			return tc("c2", "write", `{"path":"a.go","content":"package a\n"}`)
		case 3:
			// Switch to developer-test (no init required!)
			return tc("c3", "switch_role", `{"role":"developer-test"}`)
		case 4:
			return tc("c4", "write", `{"path":"a.go","content":"package a\n"}`)
		case 5:
			// Developer git push should be blocked
			return tc("c5", "bash", `{"command":"git push origin main"}`)
		case 6:
			return tc("c6", "switch_role", `{"role":"docs-commit"}`)
		case 7:
			// Docs-commit cannot write .go
			return tc("c7", "write", `{"path":"a.go","content":"package b\n"}`)
		case 8:
			// Docs-commit CAN write .gitignore
			return tc("c8", "write", `{"path":".gitignore","content":"dist/\n"}`)
		default:
			return sseReply{Text: "all boundary checks done"}
		}
	})

	h := startHost(t, dir, srv.URL, hostOptions{})
	h.promptAndWaitRuns("p1", "验证角色边界", 1)

	if len(results) < 8 {
		t.Fatalf("expected 8 tool results, got %d: %v", len(results), results)
	}
	if !strings.Contains(results[1], "devflow-architect") {
		t.Fatalf("expected architect write block, got: %s", results[1])
	}
	if !strings.Contains(results[4], "git push") {
		t.Fatalf("expected git push block, got: %s", results[4])
	}
	if !strings.Contains(results[6], "devflow-docs") {
		t.Fatalf("expected docs .go write block, got: %s", results[6])
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a.go")); err != nil || string(b) != "package a\n" {
		t.Fatalf("developer write failed or overwritten: err=%v content=%q", err, string(b))
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".gitignore")); err != nil || string(b) != "dist/\n" {
		t.Fatalf("docs .gitignore write failed: err=%v content=%q", err, string(b))
	}
}

func TestFlatWorkflowAutoDispatchWithTDDFailure(t *testing.T) {
	dir := t.TempDir()
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		switch step {
		case 1:
			return tc("w1", "switch_role", `{"role":"architect"}`)
		case 2:
			return tc("w2", "task_workflow", `{"action":"plan","summary":"实现并文档化","orchestration":"required","tasks":[{"id":"T1","role":"developer-test","task":"写代码并测试","acceptanceCriteria":["通过"]},{"id":"T2","role":"docs-commit","task":"补 README","dependsOn":["T1"],"acceptanceCriteria":["已写"]}]}`)
		case 3:
			return sseReply{Text: "规划已提交"}
		// Run 2: auto-dispatched T1 (developer-test)
		case 4:
			// Simulate TDD red-phase failing command
			return tc("w3", "bash", `{"command":"exit 1"}`)
		case 5:
			// Fix code and pass
			return tc("w4", "write", `{"path":"feature.go","content":"package main\n"}`)
		case 6:
			return tc("w5", "bash", `{"command":"echo ok"}`)
		case 7:
			return tc("w6", "task_workflow", `{"action":"complete","taskId":"T1","completionSummary":"已实现 feature.go","verification":["echo ok -> 0"]}`)
		case 8:
			return sseReply{Text: "T1 完成"}
		// Run 3: auto-dispatched T2 (docs-commit)
		case 9:
			return tc("w7", "write", `{"path":"README.md","content":"# Done\n"}`)
		case 10:
			return tc("w8", "task_workflow", `{"action":"complete","taskId":"T2","completionSummary":"已更新 README.md"}`)
		default:
			return sseReply{Text: "全部完成"}
		}
	})

	h := startHost(t, dir, srv.URL, hostOptions{})
	h.promptAndWaitRuns("wf1", "开始规划和实现", 3)
	h.sendCommand("st1", "/devflow status", "已完成 · 2/2")

	if _, err := os.Stat(filepath.Join(dir, "feature.go")); err != nil {
		t.Fatalf("expected feature.go to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("expected README.md to exist: %v", err)
	}
}

func TestWorkflowRequiresDispatchAndUserCancellation(t *testing.T) {
	dir := t.TempDir()
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		check := func(want string) {
			if got := lastToolResultText(req); !strings.Contains(got, want) {
				t.Errorf("step %d: wanted %q in %q", step, want, got)
			}
		}
		switch step {
		case 1:
			return tc("a1", "switch_role", `{"role":"architect"}`)
		case 2:
			return tc("a2", "task_workflow", `{"action":"plan","summary":"按序交付","orchestration":"required","tasks":[{"id":"code","role":"developer-test","task":"开发"},{"id":"docs","role":"docs-commit","task":"文档","dependsOn":["code"]}]}`)
		case 3:
			return tc("a3", "switch_role", `{"role":"developer-test"}`)
		case 4:
			check("待派发")
			return tc("a4", "task_workflow", `{"action":"complete","taskId":"code","completionSummary":"提前完成"}`)
		case 5:
			check("待派发")
			return sseReply{Text: "等待派发"}
		case 6:
			return tc("a5", "switch_role", `{"role":"docs-commit"}`)
		case 7:
			check("developer-test")
			return tc("a6", "task_workflow", `{"action":"complete","taskId":"code","completionSummary":"开发完成"}`)
		case 8:
			check("待派发")
			return tc("a7", "bash", `{"command":"touch premature"}`)
		case 9:
			check("待派发")
			return tc("a8", "write", `{"path":"premature","content":"提前执行"}`)
		case 10:
			check("待派发")
			return sseReply{Text: "等待下一任务"}
		case 11:
			return tc("a9", "task_workflow", `{"action":"cancel"}`)
		case 12:
			return tc("a10", "task_workflow", `{"action":"status"}`)
		case 13:
			check("执行中 · 2/2")
		}
		return sseReply{Text: "等待用户操作"}
	})
	h := startHost(t, dir, srv.URL, hostOptions{})
	h.promptAndWaitRuns("dispatch", "验证派发约束", 3)
	// The last turn ended without completing the assigned task. Warn at
	// settlement and keep the same recovery advice available in status.
	h.expectIdleWarning("任务 docs 未报告完成或阻塞")
	h.sendCommand("idle", "/devflow status", "继续当前任务")
	h.sendCommand("cancel", "/devflow cancel", "工作流已取消")
	h.sendCommand("status", "/devflow status", "已取消 · 1/2")
	if _, err := os.Stat(filepath.Join(dir, "premature")); !os.IsNotExist(err) {
		t.Fatalf("unexpected side effect before dispatch: %v", err)
	}
}

func TestFirstPassPreviewAndObsRecall(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("normal log line\n", 400) +
		"CRITICAL_MARKER_7788: found here\n" +
		strings.Repeat("tail log line\n", 400)
	if err := os.WriteFile(filepath.Join(dir, "big.log"), []byte(big), 0600); err != nil {
		t.Fatal(err)
	}

	var previewSeen, searchSeen, recallSeen string
	var archiveID string
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		switch step {
		case 1:
			return tc("o1", "switch_role", `{"role":"developer-test"}`)
		case 2:
			return tc("o2", "read", `{"path":"big.log"}`)
		case 3:
			previewSeen = lastToolResultText(req)
			if idx := strings.Index(previewSeen, "df_"); idx >= 0 && idx+27 <= len(previewSeen) {
				archiveID = previewSeen[idx : idx+27]
			}
			return tc("o3", "devflow_obs", fmt.Sprintf(`{"action":"search","id":%q,"query":"CRITICAL_MARKER_7788"}`, archiveID))
		case 4:
			searchSeen = lastToolResultText(req)
			return tc("o4", "devflow_obs", fmt.Sprintf(`{"action":"recall","id":%q}`, archiveID))
		case 5:
			recallSeen = lastToolResultText(req)
			return sseReply{Text: "preview, search and recall verified"}
		default:
			return sseReply{Text: "done"}
		}
	})

	h := startHost(t, dir, srv.URL, hostOptions{})
	h.promptAndWaitRuns("obs1", "读取 big.log 并查找标记", 1)

	if !strings.Contains(previewSeen, "DevFlow 已精简") || !strings.Contains(previewSeen, "省≈") || !strings.Contains(previewSeen, "tok (-") || archiveID == "" {
		t.Fatalf("expected first-pass preview with savings & df_ id, got: %s", previewSeen)
	}
	if !strings.Contains(searchSeen, "CRITICAL_MARKER_7788") {
		t.Fatalf("expected devflow_obs search to find marker, got: %s", searchSeen)
	}
	var page struct {
		Text string
		EOF  bool
	}
	if err := json.Unmarshal([]byte(recallSeen), &page); err != nil || !page.EOF || !strings.Contains(page.Text, "CRITICAL_MARKER_7788") || len(page.Text) < 10<<10 {
		t.Fatalf("expected full log in one page, got %d bytes, eof=%v, err=%v", len(page.Text), page.EOF, err)
	}
	h.sendCommand("obs_st", "/devflow status", "省 Token（首轮预览）：已精简 1 次")
}

type sessionStats struct {
	SessionID   string `json:"sessionId"`
	SessionFile string `json:"sessionFile"`
	Tokens      struct{ Total int }
}

func (h *pigHost) sessionStats() sessionStats {
	h.t.Helper()
	if err := h.in.Encode(map[string]string{"id": "stats", "type": "get_session_stats"}); err != nil {
		h.t.Fatal(err)
	}
	for h.lines.Scan() {
		var e struct {
			ID      string
			Success bool
			Data    sessionStats
		}
		if err := json.Unmarshal(h.lines.Bytes(), &e); err != nil {
			h.t.Fatal(err)
		}
		if e.ID == "stats" {
			if !e.Success {
				h.t.Fatal(h.lines.Text())
			}
			return e.Data
		}
	}
	h.t.Fatal("host exited before returning session stats")
	return sessionStats{}
}

func TestFreshSessionHandoffAndResearchSubagent(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clue.txt"), []byte("SUBAGENT_SECRET_CLUE_99\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var sawSeedInNewSession bool
	var researchResult string
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		joined := fmt.Sprint(req.Messages)
		// Subagent prompt has our read-only research system prompt
		if strings.Contains(joined, "独立只读代码调研助手") {
			if strings.Contains(joined, "SUBAGENT_SECRET_CLUE_99") {
				return sseReply{Text: "在 clue.txt 发现 SUBAGENT_SECRET_CLUE_99"}
			}
			return tc("r1", "read", `{"path":"clue.txt"}`)
		}
		if strings.Contains(joined, "DevFlow 跨会话交接背景") && strings.Contains(joined, "HANDOFF_GOAL_ALPHA") {
			sawSeedInNewSession = true
			return sseReply{Text: "新会话已收到交接背景"}
		}
		switch step {
		case 1:
			return tc("h1", "switch_role", `{"role":"developer-test"}`)
		case 2:
			return tc("h2", "devflow_research", `{"task":"检查 clue.txt 里的值"}`)
		default:
			if researchResult == "" && strings.Contains(lastToolResultText(req), "SUBAGENT_SECRET_CLUE_99") {
				researchResult = lastToolResultText(req)
				return tc("h3", "session_handoff", `{"goal":"HANDOFF_GOAL_ALPHA","completed":["完成调研"],"decisions":[{"statement":"采用单主会话","status":"confirmed"}],"nextStep":"继续实现"}`)
			}
			return sseReply{Text: "已准备好交接包"}
		}
	})

	h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
	h.promptAndWaitRuns("hr1", "先调研再准备交接", 1)
	if !strings.Contains(researchResult, "SUBAGENT_SECRET_CLUE_99") {
		t.Fatalf("expected research subagent conclusion, got: %s", researchResult)
	}
	// Four main turns and two research turns, each billed 48 mock tokens.
	if got, want := h.sessionStats().Tokens.Total, (4+2)*48; got != want {
		t.Fatalf("session tokens including research = %d, want %d", got, want)
	}
	h.sendCommand("fresh1", "/devflow fresh", "已切换到新会话")
	h.promptAndWaitRuns("hr2", "确认你看到了交接背景", 1)
	if !sawSeedInNewSession {
		t.Fatal("new session did not receive seeded handoff prompt")
	}
}

func TestSafetyGatesStopContinueAndEditGuard(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello world\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var editGuardErr, stoppedWriteErr, stoppedReadOK, resumedWriteOK string
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		last := lastToolResultText(req)
		switch step {
		case 1:
			return tc("g1", "switch_role", `{"role":"developer-test"}`)
		case 2:
			return tc("g2", "edit", `{"path":"a.txt","offset":1,"limit":1,"edits":[{"oldText":"hello","newText":"hi"}]}`)
		case 3:
			editGuardErr = last
			return sseReply{Text: "edit 参数已校验"}
		case 4:
			return tc("g3", "write", `{"path":"blocked.txt","content":"no"}`)
		case 5:
			stoppedWriteErr = last
			return tc("g4", "read", `{"path":"a.txt"}`)
		case 6:
			stoppedReadOK = last
			return sseReply{Text: "停止态下仅只读"}
		case 7:
			return tc("g5", "write", `{"path":"resumed.txt","content":"yes"}`)
		default:
			resumedWriteOK = last
			return sseReply{Text: "恢复后写入完成"}
		}
	})

	h := startHost(t, dir, srv.URL, hostOptions{})
	h.promptAndWaitRuns("sg1", "切到开发并测试 edit-guard", 1)
	if !strings.Contains(editGuardErr, "offset/limit") {
		t.Fatalf("expected edit-guard to reject offset/limit, got: %s", editGuardErr)
	}

	h.sendCommand("sg_stop", "停止工作", "自动执行已停止")
	h.promptAndWaitRuns("sg2", "尝试在停止态写入再读取", 1)
	if !strings.Contains(stoppedWriteErr, "devflow-stop") {
		t.Fatalf("expected write blocked while stopped, got: %s", stoppedWriteErr)
	}
	if !strings.Contains(stoppedReadOK, "hello world") {
		t.Fatalf("expected read allowed while stopped, got: %s", stoppedReadOK)
	}
	if _, err := os.Stat(filepath.Join(dir, "blocked.txt")); !os.IsNotExist(err) {
		t.Fatal("blocked.txt should not have been created while stopped")
	}

	h.promptAndWaitRuns("sg3", "继续", 1)
	if resumedWriteOK == "" {
		t.Fatal("expected write tool result after continue")
	}
	data, err := os.ReadFile(filepath.Join(dir, "resumed.txt"))
	if err != nil || string(data) != "yes" {
		t.Fatalf("expected resumed.txt='yes', got %q (err=%v)", string(data), err)
	}
}

func (h *pigHost) expectIdleWarning(want string) {
	h.t.Helper()
	for h.lines.Scan() {
		var e struct{ Type, Method string }
		if err := json.Unmarshal(h.lines.Bytes(), &e); err != nil {
			h.t.Fatal(err)
		}
		if e.Type == "extension_ui_request" && e.Method == "notify" && strings.Contains(h.lines.Text(), want) {
			return
		}
		if e.Type == "agent_settled" || e.Type == "extension_error" {
			break
		}
	}
	h.t.Fatalf("missing idle warning %q before %s", want, h.lines.Text())
}

func setAgentSettings(t *testing.T, dir, settings string) {
	t.Helper()
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
}

func autoHandoffHost() bool {
	return os.Getenv("DEVFLOW_BUILT") == "1" || os.Getenv("DEVFLOW_PATCHED") == "1"
}

func checkHandoffSession(t *testing.T, before, after sessionStats) (received, completed workflow.State) {
	t.Helper()
	if before.SessionID == "" || after.SessionID == "" || before.SessionID == after.SessionID {
		t.Fatalf("expected a new session, got %q → %q", before.SessionID, after.SessionID)
	}
	source, err := os.ReadFile(before.SessionFile)
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(source) {
		var entry struct{ Type string }
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Type == "compaction" {
			t.Fatal("PiG compacted the outgoing session before handoff")
		}
	}
	log, err := os.ReadFile(after.SessionFile)
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(log) {
		var entry struct {
			Type, ParentSession, CustomType string
			Data                            json.RawMessage
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Type == "session" && entry.ParentSession != before.SessionFile {
			t.Errorf("parent session = %q, want %q", entry.ParentSession, before.SessionFile)
		}
		switch entry.CustomType {
		case "devflow.workflow.received.v2":
			if err := json.Unmarshal(entry.Data, &received); err != nil {
				t.Fatal(err)
			}
		case "devflow.workflow.v2":
			var wf workflow.State
			if err := json.Unmarshal(entry.Data, &wf); err != nil {
				t.Fatal(err)
			}
			completed = wf
		}
	}
	if received.WorkflowID == "" || completed.WorkflowID != received.WorkflowID {
		t.Fatalf("workflow lost on handoff: %q → %q", received.WorkflowID, completed.WorkflowID)
	}
	if completed.SessionID != after.SessionID || completed.Status != workflow.StatusCompleted {
		t.Errorf("last persisted workflow has session %q and status %q, want %q completed", completed.SessionID, completed.Status, after.SessionID)
	}
	return received, completed
}

type handoffCase struct {
	name         string
	promptTokens int
	tool         bool
	large        bool
	atComplete   bool
	wantNew      bool
}

func startAutoHandoffLLM(t *testing.T, tt handoffCase) *httptest.Server {
	t.Helper()
	return startMockLLM(t, func(step int, req mockReq) sseReply {
		if tt.atComplete && step >= 4 {
			// At 82% the ordinary tool must stay in T1's session. Only the
			// following complete call should transfer the queue to T2.
			if step == 4 {
				work := tc("progress", "bash", `{"command":"printf checked"}`)
				work.PromptTokens = tt.promptTokens
				return work
			}
			if step == 5 && (!strings.Contains(fmt.Sprint(req.Messages), "OLD_SESSION_MARKER") || !strings.Contains(lastToolResultText(req), "checked")) {
				t.Error("mid-task tool should stay in the original session below 85%")
			}
			if step == 5 || !tt.wantNew {
				step-- // With handoff, the extra tool replaces the final assistant reply.
			}
		}
		if tt.tool && step >= 5 {
			if step == 5 {
				return tc("handoff", "session_handoff", `{"goal":"交付查询接口","decisions":[{"statement":"采用游标分页","status":"confirmed"}]}`)
			}
			step-- // Rejoin the same sequence after the optional tool call.
		}
		switch step {
		case 1:
			return tc("a1", "switch_role", `{"role":"architect"}`)
		case 2:
			return tc("a2", "task_workflow", `{"action":"plan","summary":"交付查询接口","constraints":["保持兼容"],"orchestration":"required","tasks":[{"id":"T1","role":"developer-test","task":"开发"},{"id":"T2","role":"docs-commit","task":"文档","dependsOn":["T1"]}]}`)
		case 3:
			return sseReply{Text: "OLD_SESSION_MARKER"}
		case 4:
			if !strings.Contains(fmt.Sprint(req.Messages), "任务派发 · T1") {
				t.Error("expected T1 to be dispatched after planning")
			}
			summary := "已实现分页查询"
			if tt.large {
				summary += strings.Repeat("x", 48<<10)
			}
			done := tc("a4", "task_workflow", fmt.Sprintf(`{"action":"complete","taskId":"T1","completionSummary":%q,"verification":["QUERY_TEST_PASS"]}`, summary))
			if tt.atComplete {
				done.PromptTokens = tt.promptTokens
			}
			return done
		case 5:
			return sseReply{Text: "开发完成", PromptTokens: tt.promptTokens}
		case 6:
			messages := fmt.Sprint(req.Messages)
			if !strings.Contains(messages, "任务派发 · T2 · 角色 文档提交") {
				t.Error("expected T2 immediately after T1")
			}
			if strings.Contains(messages, "OLD_SESSION_MARKER") == tt.wantNew {
				t.Errorf("unexpected conversation history for wantNew=%t", tt.wantNew)
			}
			if tt.wantNew {
				for _, want := range []string{"DevFlow 跨会话交接背景", "交付查询接口", "保持兼容", "已实现分页查询", "QUERY_TEST_PASS"} {
					if !strings.Contains(messages, want) {
						t.Errorf("missing %q in automatic handoff", want)
					}
				}
			}
			if tt.wantNew && tt.tool && !strings.Contains(messages, "采用游标分页") {
				t.Error("missing decision from session_handoff")
			}
			return tc("a6", "task_workflow", `{"action":"complete","taskId":"T2","completionSummary":"文档已完成"}`)
		case 7:
			if got := lastToolResultText(req); !strings.Contains(got, "工作流全部任务已完成") {
				t.Errorf("T2 completion failed: %s", got)
			}
		default:
			t.Errorf("unexpected model request %d", step)
		}
		return sseReply{Text: "HANDOFF_FINISHED"}
	})
}

func TestWorkflowAutoHandoff(t *testing.T) {
	// The unmodified 0.9.5 host must keep dispatching in the same session.
	patched := autoHandoffHost()
	for _, tt := range []handoffCase{
		{name: "high", promptTokens: 30000, wantNew: patched},
		{name: "below-80", promptTokens: 26000},
		{name: "tool", promptTokens: 1000, tool: true, wantNew: patched},
		{name: "large-workflow", promptTokens: 30000, large: true, wantNew: patched},
		{name: "complete-tool", promptTokens: 27000, atComplete: true, wantNew: patched},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			// Isolate DevFlow's own decision from PiG's automatic compaction.
			setAgentSettings(t, dir, `{"compaction":{"enabled":false}}`)
			srv := startAutoHandoffLLM(t, tt)
			h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
			before := h.sessionStats()
			h.promptAndWaitRuns("auto", "开始工作", 3)
			after := h.sessionStats()
			if before.SessionID == "" || after.SessionID == "" || (after.SessionID != before.SessionID) != tt.wantNew {
				t.Fatalf("session ID %q → %q, wantNew=%t", before.SessionID, after.SessionID, tt.wantNew)
			}
			h.sendCommand("status", "/devflow status", "已完成 · 2/2")
			if tt.wantNew {
				h.runCommand(map[string]string{"id": "original", "type": "switch_session", "sessionPath": before.SessionFile}, "")
				if got := h.sessionStats().SessionID; got != before.SessionID {
					t.Fatalf("reopened session = %q, want %q", got, before.SessionID)
				}
				h.sendCommand("old-status", "/devflow status", "无活动任务队列")
				_, completed := checkHandoffSession(t, before, after)
				if tt.large && (len(completed.Tasks) != 2 || completed.Tasks[0].Summary != "已实现分页查询"+strings.Repeat("x", 48<<10)) {
					t.Fatal("handoff truncated the persisted workflow")
				}
			}
		})
	}
}

func TestRepeatedWorkflowHandoffs(t *testing.T) {
	if !autoHandoffHost() {
		t.Skip("requires a host supporting automatic session replacement")
	}
	dir := t.TempDir()
	setAgentSettings(t, dir, `{"compaction":{"enabled":false}}`)
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		messages := fmt.Sprint(req.Messages)
		switch step {
		case 1:
			return tc("role", "switch_role", `{"role":"architect"}`)
		case 2:
			return tc("plan", "task_workflow", `{"action":"plan","summary":"发布","tasks":[{"role":"developer-test","task":"开发"},{"role":"developer-test","task":"测试"},{"role":"docs-commit","task":"文档"}]}`)
		case 3:
			return sseReply{Text: "PLAN_MARKER"}
		case 4, 6, 8:
			id := fmt.Sprintf("T%d", step/2-1)
			if !strings.Contains(messages, "任务派发 · "+id) ||
				(step >= 6 && (strings.Contains(messages, "PLAN_MARKER") || !strings.Contains(messages, "check-T1"))) ||
				(step == 8 && (strings.Contains(messages, "MESSAGE_7") || !strings.Contains(messages, "check-T2"))) {
				t.Errorf("incorrect dispatch or conversation history on %s", id)
			}
			return tc("finish-"+id, "task_workflow", fmt.Sprintf(`{"action":"complete","taskId":"%[1]s","completionSummary":"完成 %[1]s","verification":["check-%[1]s"]}`, id))
		case 5, 7, 9:
			return sseReply{Text: fmt.Sprintf("MESSAGE_%d", step), PromptTokens: 27000}
		default:
			t.Errorf("unexpected request after final task: %d", step)
			return sseReply{Text: "end"}
		}
	})
	h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
	h.promptAndWaitRuns("repeat", "开始", 4)
	h.sendCommand("end", "/devflow status", "已完成 · 3/3")
	files, err := filepath.Glob(filepath.Join(filepath.Dir(h.sessionStats().SessionFile), "*.jsonl"))
	if err != nil || len(files) != 3 {
		t.Fatalf("want one session per task, got %v, %v", files, err)
	}
}

func TestInterruptedTransferRecovery(t *testing.T) {
	// A crash after shutdown can leave just the outgoing log. Reopening it
	// cannot tell whether the new session has already started this task.
	dir := t.TempDir()
	path := filepath.Join(dir, "source.jsonl")
	log := fmt.Sprintf(`{"type":"session","version":3,"id":"source","timestamp":"2026-01-01T00:00:00Z","cwd":%q}
{"type":"custom","id":"abba0001","parentId":null,"timestamp":"2026-01-01T00:00:01Z","customType":"devflow.workflow.v2","data":{"version":2,"workflowId":"wf_test","sessionId":"source","summary":"交接","status":"running","tasks":[{"id":"T1","role":"developer-test","task":"开发","status":"completed","completionSummary":"完成"},{"id":"T2","role":"docs-commit","task":"文档","status":"pending","dependsOn":["T1"]}]}}
{"type":"custom","id":"abba0002","parentId":"abba0001","timestamp":"2026-01-01T00:00:02Z","customType":"devflow.workflow.transferred.v2","data":"wf_test"}
`, dir)
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		if step == 1 {
			if !strings.Contains(fmt.Sprint(req.Messages), "任务派发 · T2") {
				t.Error("recovery should continue with the pending task")
			}
			return tc("finish", "task_workflow", `{"action":"complete","taskId":"T2","completionSummary":"完成文档"}`)
		}
		if step != 2 {
			t.Error("unexpected replay after recovery")
		}
		return sseReply{Text: "完成"}
	})
	h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
	h.runCommand(map[string]string{"id": "source", "type": "switch_session", "sessionPath": path}, "")
	h.sendCommand("status", "/devflow status", "/devflow recover-handoff wf_test")
	h.sendCommand("wrong", "/devflow recover-handoff wrong", "没有可恢复")
	h.promptAndWaitRuns("recover", "/devflow recover-handoff wf_test", 1)
	h.sendCommand("done", "/devflow status", "已完成 · 2/2")
	h.sendCommand("again", "/devflow recover-handoff wf_test", "没有可恢复")
}

func TestThresholdBetweenTasks(t *testing.T) {
	patched := autoHandoffHost()
	dir := t.TempDir()
	setAgentSettings(t, dir, `{"compaction":{"enabled":true,"keepRecentTokens":512,"reserveTokens":10000}}`)
	srv := startMockLLM(t, func(step int, req mockReq) sseReply {
		if patched && step >= 6 {
			step++ // DevFlow should switch before PiG's summarization request.
		}
		switch step {
		case 1:
			return tc("s1", "switch_role", `{"role":"architect"}`)
		case 2:
			return tc("s2", "task_workflow", `{"action":"plan","summary":"交接","orchestration":"required","tasks":[{"id":"T1","role":"developer-test","task":"开发"},{"id":"T2","role":"docs-commit","task":"文档","dependsOn":["T1"]}]}`)
		case 3:
			return sseReply{Text: strings.Repeat("历史内容", 6500)}
		case 4:
			return tc("s4", "task_workflow", `{"action":"complete","taskId":"T1","completionSummary":"已完成开发","verification":["ok"]}`)
		case 5:
			return sseReply{Text: "T1 完成", PromptTokens: 24000} // Host threshold precedes 80%.
		case 6:
			if b, _ := json.Marshal(req.Messages); !strings.Contains(string(b), "# Conversation") {
				t.Error("expected a compaction request before T2")
			}
			return sseReply{Text: "开发已完成，等待派发文档任务。"}
		case 7:
			if b, _ := json.Marshal(req.Messages); !strings.Contains(string(b), "任务派发 · T2") {
				t.Error("expected T2 to be dispatched after T1")
			}
			return tc("s7", "task_workflow", `{"action":"complete","taskId":"T2","completionSummary":"文档已完成"}`)
		default:
			return sseReply{Text: "完成"}
		}
	})
	h := startHost(t, dir, srv.URL, hostOptions{persistSession: true})
	before := h.sessionStats()
	h.promptAndWaitRuns("wf", "开始工作", 3)
	h.sendCommand("status", "/devflow status", "已完成 · 2/2")
	if patched {
		checkHandoffSession(t, before, h.sessionStats())
	}
}
