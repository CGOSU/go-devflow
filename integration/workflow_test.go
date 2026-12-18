package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func chunk(w http.ResponseWriter, delta any, reason any) {
	b, _ := json.Marshal(map[string]any{"id": "chatcmpl-1", "object": "chat.completion.chunk", "model": "local", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
	fmt.Fprintf(w, "data: %s\n\n", b)
}

func say(w http.ResponseWriter, text string) {
	chunk(w, map[string]string{"role": "assistant", "content": text}, nil)
	chunk(w, map[string]string{}, "stop")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func invoke(w http.ResponseWriter, name string, args any) {
	payload, _ := json.Marshal(args)
	chunk(w, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_" + name, "type": "function", "function": map[string]any{"name": name, "arguments": string(payload)}}}}, nil)
	chunk(w, map[string]string{}, "tool_calls")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestPersistentWorkflow(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n\ngo 1.26\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "answer_test.go"), []byte("package example\nimport \"testing\"\nfunc TestAnswer(t *testing.T){if Answer!=42{t.Fatal(Answer)}}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := calls.Add(1)
		history := fmt.Sprint(req.Messages)
		t.Logf("model call %d tools %v", n, req.Tools)
		switch n {
		case 1:
			say(w, `[{"role":"developer-test","task":"implement EXAMPLE_API","check":"tests","require":["change","shell"]},{"role":"docs-commit","task":"write README","check":"docs","require":["change"]},{"role":"developer-test","task":"inspect code","check":"read","require":["read"]}]`)
		case 2:
			invoke(w, "flow_write", map[string]string{"path": "answer.go", "content": "package example\nconst Answer = 41\n"})
		case 3:
			invoke(w, "flow_edit", map[string]any{"path": "answer.go", "edits": []any{map[string]string{"oldText": "Answer = 41", "newText": "Answer = 42"}}})
		case 4:
			invoke(w, "flow_bash", map[string]string{"command": "go test ./... && echo CHECK_OK"})
		case 5:
			if !strings.Contains(history, "CHECK_OK") || !strings.Contains(fmt.Sprint(req.Messages[len(req.Messages)-1].Content), "CHECK_OK") {
				t.Errorf("missing validation: %v", req.Messages[len(req.Messages)-1])
			}
			say(w, `{"status":"complete","summary":"Verified result 42"}`)
		case 6:
			if strings.Contains(history, "EXAMPLE_API") || !strings.Contains(history, "Verified result 42") {
				t.Error("docs received wrong history")
			}
			invoke(w, "flow_write", map[string]string{"path": "README.md", "content": "Answer 42"})
		case 7:
			say(w, `{"status":"complete","summary":"README ready"}`)
		case 8:
			if !strings.Contains(history, "EXAMPLE_API") || !strings.Contains(history, "README ready") {
				t.Error("missing restored history")
			}
			invoke(w, "read", map[string]string{"path": "answer.go"})
		case 9:
			say(w, `{"status":"complete","summary":"verified final file"}`)
		case 10:
			invoke(w, "flow_write", map[string]string{"path": "not-allowed.go", "content": "must not exist"})
		case 11:
			if !strings.Contains(history, "超出角色") {
				t.Errorf("wrong path rejection: %v", req.Messages[len(req.Messages)-1])
			}
			say(w, "DENIED")
		default:
			t.Errorf("extra model call %d", n)
			say(w, "unexpected")
		}
	}))
	defer server.Close()
	run, stop := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("plan", "plan build example", "核对")
	run("planned-roles", "status", "最近派发  架构师 · 下一步  开发测试")
	run("step", "next", "paused")
	data, err := os.ReadFile(filepath.Join(dir, "answer.go"))
	if err != nil || !strings.Contains(string(data), "Answer = 42") {
		t.Fatalf("missing edited file %s: %v", data, err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "state", "*", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("missing state %v: %v", files, err)
	}
	id := strings.TrimSuffix(filepath.Base(files[0]), ".json")
	stop()
	run, _ = host(t, dir, server.URL)
	run("restore", "resume "+id, "paused")
	run("restored-roles", "status", "最近派发  架构师 → 开发测试 · 下一步  文档提交")
	if calls.Load() != 5 {
		t.Fatal("unexpected replay")
	}
	run("rest", "run", "verified final file")
	run("end-roles", "status", "最近派发  文档提交 → 开发测试")
	data, err = os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil || string(data) != "Answer 42" {
		t.Fatal("missing docs", err)
	}
	run("deny", "auto 更新文档 only", "DENIED")
	if _, err = os.Stat(filepath.Join(dir, "not-allowed.go")); !os.IsNotExist(err) {
		t.Fatal("wrote source as docs")
	}
}

func TestRestrictedScriptAndUnknownOutcome(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "example.md"), []byte("READ_BY_VM"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
		switch calls.Add(1) {
		case 1:
			invoke(w, "architect_codemode", map[string]string{"code": `text(["flow_write" in tools,"bash" in tools,typeof models].join(",")); text(await tools.read({path:"example.md"}))`})
		case 2:
			if !strings.Contains(last, "false,false,undefined") || !strings.Contains(last, "READ_BY_VM") {
				t.Errorf("bad VM result: %s", last)
			}
			say(w, "OK")
		case 3:
			invoke(w, "flow_bash", map[string]string{"command": "echo unexpected > denied.txt"})
		case 4:
			if !strings.Contains(last, "未获用户批准") {
				t.Errorf("missing rejection: %s", last)
			}
			say(w, "refused")
		case 5:
			fmt.Fprint(w, "data: {bad json}\n\ndata: [DONE]\n\n")
		case 6:
			say(w, "EXPLICIT_RETRY")
		default:
			t.Error("unexpected repeat")
			say(w, "oops")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("arch", "auto 分析文件", "OK")
	run("dev", "auto 运行命令", "refused")
	run("review", "status", "需核对")
	run("direction", "status", "核对后用 /devflow developer-test")
	if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("command was not refused")
	}
	run("fail", "developer-test simulate failure", "unknown")
	run("stop", "continue", "核对")
	if calls.Load() != 5 {
		t.Fatal("implicit replay")
	}
	run("retry", "retry --confirm-unknown", "EXPLICIT_RETRY")
}

func gitFixture(t *testing.T) (string, func(...string) string, func(string, string)) {
	t.Helper()
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	put := func(file, value string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, git, put
}

func TestDocsCommitOnlySelectedFiles(t *testing.T) {
	dir, git, put := gitFixture(t)
	put("guide.md", "initial docs")
	git("add", "guide.md")
	git("commit", "-qm", "initial")
	put("guide.md", "updated docs")
	put("unrelated.go", "package example")
	git("add", "unrelated.go")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			invoke(w, "flow_commit_docs", map[string]any{"message": "fixture-docs-only", "paths": []string{"guide.md"}})
			return
		}
		say(w, `{"status":"complete","summary":"committed docs"}`)
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("queue", `queue [{"role":"docs-commit","task":"commit guide.md","check":"commit","require":["commit"]}]`, "核对")
	run("run", "run", "committed docs")
	if git("show", "HEAD:guide.md") != "updated docs" || git("diff", "--cached", "--name-only") != "unrelated.go" || git("ls-tree", "--name-only", "HEAD") != "guide.md" {
		t.Fatal("unrelated change committed or lost")
	}
}

func TestAdviceCreatesReviewablePlan(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n\ngo 1.26\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		history := fmt.Sprint(req.Messages)
		switch calls.Add(1) {
		case 1:
			say(w, "ARCH_PRIVATE")
		case 2:
			if !strings.Contains(history, "ARCH_PRIVATE") || !strings.Contains(history, "clarify") || strings.Contains(fmt.Sprint(req.Tools), "flow_write") {
				t.Error("planner lost context or had write access")
			}
			say(w, `{"clarify":"选哪些模块？"}`)
		case 3:
			if !strings.Contains(history, "选哪些模块") || !strings.Contains(history, "按建议") {
				t.Error("clarification dropped")
			}
			say(w, `[{"role":"developer-test","task":"HANDOFF_A implement feature","check":"test feature","require":["change","shell"]},{"role":"docs-commit","task":"read example.go","check":"check summary","require":["read"]}]`)
		case 4:
			if !strings.Contains(history, "HANDOFF_A") || strings.Contains(history, "ARCH_PRIVATE") {
				t.Error("plan or isolation lost")
			}
			invoke(w, "flow_write", map[string]any{"path": "example.go", "content": "package example\n", "then_run": map[string]string{"command": "go test ./..."}})
		case 5:
			say(w, `{"status":"complete","summary":"IMPLEMENTATION_OK"}`)
		case 6:
			if !strings.Contains(history, "IMPLEMENTATION_OK") || strings.Contains(history, "ARCH_PRIVATE") {
				t.Error("missing or excessive handoff")
			}
			invoke(w, "read", map[string]string{"path": "example.go"})
		case 7:
			say(w, `{"status":"complete","summary":"REVIEW_OK"}`)
		default:
			t.Error("unexpected model request")
			say(w, "bad")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("investigate", "auto 看看项目", "ARCH_PRIVATE")
	run("clarify", "auto 嗯规划实现", "选哪些模块")
	run("plan", "auto 按建议把该对接的都对接了", "核对")
	run("status", "status", "下一步  开发测试")
	run("duplicate", "auto 嗯规划实现", "当前队列尚未完成")
	if _, err := os.Stat(filepath.Join(dir, "example.go")); !os.IsNotExist(err) || calls.Load() != 3 {
		t.Fatal("ran before review", err, calls.Load())
	}
	run("execute", "run", "REVIEW_OK")
	if calls.Load() != 7 {
		t.Fatal(calls.Load())
	}
}

func TestVerifiedBatches(t *testing.T) {
	dir, git, put := gitFixture(t)
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	put("mise.toml", "[tasks.'check:changed']\nhide=true\nrun='go test ./...'\n")
	if err := os.WriteFile(filepath.Join(dir, "bin", "mise"), []byte("#!/bin/sh\n[ \"$*\" = \"run check:changed\" ] || exit 1\nexec go test ./...\n"), 0700); err != nil {
		t.Fatal(err)
	}
	put("go.mod", "module example\n\ngo 1.26\n")
	put("verify_test.go", "package example\nimport \"testing\"\nfunc TestExample(t *testing.T){}\n")
	files := []string{"a.go", "b.go", "dirty.go", "late.go"}
	for _, name := range files {
		put(name, "package example\n")
	}
	git("add", ".")
	git("commit", "-qm", "start")
	put("dirty.go", "package example\n// user\n")
	put("other.txt", "user")
	git("add", "other.txt")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := int(calls.Add(1))
		last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
		t.Logf("step %d %.200s", n, last)
		commit := func(name, msg string) {
			invoke(w, "flow_commit_verified", map[string]any{"paths": []string{name}, "message": msg})
		}
		switch n {
		case 1, 2, 3, 4:
			invoke(w, "flow_edit", map[string]any{"path": files[n-1], "edits": []any{map[string]string{"oldText": "package example", "newText": "package example\n// checked"}}})
		case 5:
			invoke(w, "flow_bash", map[string]string{"command": "mise run check:changed"})
		case 6:
			say(w, `{"status":"complete","summary":"tests ok"}`)
		case 7:
			invoke(w, "flow_git", map[string]any{"action": "diff", "paths": files})
		case 8:
			commit("a.go", "fixture-approved A")
		case 9:
			commit("b.go", "fixture-approved B")
		case 10:
			say(w, `{"status":"complete","summary":"two batches"}`)
		case 11:
			invoke(w, "flow_git", map[string]any{"action": "diff", "paths": files[2:]})
		case 12:
			commit("dirty.go", "fixture-approved DENY")
		case 13, 14:
			if !strings.Contains(last, "拒绝提交") {
				t.Error("unverified change accepted")
			}
			if n == 13 {
				commit("late.go", "fixture-approved DENY")
			} else {
				say(w, "REFUSED")
			}
		default:
			t.Error("unexpected")
			say(w, "stop")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("queue", `queue [{"role":"developer-test","task":"edit","check":"tests","require":["change","verify"]},{"role":"docs-commit","task":"review commit","check":"two","require":["read","commit"]}]`, "核对")
	run("next", "next", "tests ok")
	put("late.go", "package example\n// new user edit\n")
	run("docs", "run", "two batches")
	run("deny", "docs-commit verify remaining", "REFUSED")
	if git("log", "-2", "--format=%s") != "fixture-approved B\nfixture-approved A" || git("diff", "--cached", "--name-only") != "other.txt" || git("diff", "--name-only") != "dirty.go\nlate.go" {
		t.Fatal("incorrect batches")
	}
}
