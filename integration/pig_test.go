// The integration test runs only when PIG_BIN is supplied. No external model,
// credentials, user's PiG configuration or project files are used.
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
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type request struct {
	RawMessages []json.RawMessage
	RawTools    json.RawMessage
	Messages    []struct {
		Role    string
		Content any
	}
	Tools []struct{ Function struct{ Name string } }
}

func TestRoleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.WriteFile(filepath.Join(dir, "private-example.txt"), []byte("READ_WITNESS"), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := make(chan request, 12)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var raw json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
			return
		}
		var original struct {
			Messages []json.RawMessage
			Tools    json.RawMessage
		}
		if err := json.Unmarshal(raw, &original); err != nil {
			t.Error(err)
			return
		}
		req.RawMessages, req.RawTools = original.Messages, original.Tools
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		select {
		case inbox <- req:
		default:
			t.Error("unexpected request storm")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if len(req.Messages) > 0 && strings.Contains(fmt.Sprint(req.Messages[len(req.Messages)-1].Content), "PRIVATE_A") {
			fmt.Fprint(w, "data: "+`{"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":\"private-example.txt\"}"}}]},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: "+`{"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{"role":"assistant","content":"mock-answer"},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, "data: "+`{"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":40,"completion_tokens":5,"total_tokens":45}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "status", "/devflow")
	run("delta1", "share SHARED_1", "追加")
	run("a", "developer-test PRIVATE_A", "mock-answer")
	run("b", "docs-commit PRIVATE_B", "mock-answer")
	run("delta2", "share SHARED_2", "追加")
	run("c", "developer-test PRIVATE_C", "mock-answer")
	run("arch", "architect PRIVATE_PLAN", "mock-answer")
	run("reset", "reset", "清空")
	run("d", "developer-test PRIVATE_D", "mock-answer")
	if len(inbox) != 6 {
		t.Fatalf("expected 5 prompts plus one tool result, got %d", len(inbox))
	}
	expected := [][]string{{"PRIVATE_A", "SHARED_1"}, {"PRIVATE_A", "SHARED_1"}, {"PRIVATE_B", "SHARED_1"}, {"PRIVATE_A", "PRIVATE_C", "SHARED_1", "SHARED_2"}, {"PRIVATE_PLAN", "SHARED_1", "SHARED_2"}, {"PRIVATE_D"}}
	var previous request
	for i, want := range expected {
		req := <-inbox
		if i == 4 && !strings.Contains(fmt.Sprint(req.Messages), "你是架构师") {
			t.Fatal("role instructions missing")
		}
		if i == 1 {
			previous = req
		}
		if i == 3 {
			if len(req.Messages) < len(previous.Messages) || !reflect.DeepEqual(previous.RawMessages, req.RawMessages[:len(previous.RawMessages)]) || !bytes.Equal(previous.RawTools, req.RawTools) {
				t.Fatal("developer prefix changed after role switch")
			}
		}
		var history string
		sawRead := strings.Contains(fmt.Sprint(req.Messages), "READ_WITNESS")
		if sawRead != (i == 1 || i == 3) {
			t.Fatalf("turn %d unexpected tool result history: %+v", i, req.Messages)
		}
		if len(req.Tools) != 4 {
			t.Fatalf("expected 4 read-only tools, got %+v", req.Tools)
		}
		for _, m := range req.Messages {
			if m.Role == "user" {
				history += fmt.Sprint(m.Content)
			}
		}
		for _, token := range []string{"PRIVATE_A", "PRIVATE_B", "PRIVATE_C", "PRIVATE_D", "PRIVATE_PLAN", "SHARED_1", "SHARED_2"} {
			count := 0
			for _, item := range want {
				if token == item {
					count++
				}
			}
			if strings.Count(history, token) != count {
				t.Fatalf("turn %d unexpected history: %s", i, history)
			}
		}
		for _, tool := range req.Tools {
			switch tool.Function.Name {
			case "read", "grep", "find", "ls":
			default:
				t.Fatalf("unexpected tool %s", tool.Function.Name)
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(logs, "*.jsonl"))
	if len(files) != 2 {
		t.Fatalf("log files %v", files)
	}
	var reused, reads int
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("PRIVATE_")) || bytes.Contains(data, []byte("SHARED_")) || bytes.Contains(data, []byte("mock-answer")) {
			t.Fatal("text leaked into trace")
		}
		reused += bytes.Count(data, []byte(`"sessionReused":true`))
		reads += bytes.Count(data, []byte(`"event":"tool.end"`))
		if bytes.Contains(data, []byte(`"event":"tool.end"`)) && (!bytes.Contains(data, []byte(`"fileKey":`)) || !bytes.Contains(data, []byte(`"textKey":`))) {
			t.Fatalf("missing read trace: %s", data)
		}
		if bytes.Contains(data, []byte("READ_WITNESS")) || bytes.Contains(data, []byte("private-example.txt")) {
			t.Fatal("leaked file data")
		}
	}
	if reads != 1 {
		t.Fatalf("read tool end events: %d", reads)
	}
	if reused != 1 {
		t.Fatalf("expected exactly one reuse, got %d", reused)
	}
}

func mustCacheDir(t *testing.T) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func host(t *testing.T, dir, url string, withSkills ...bool) (func(string, string, string), func()) {
	bin := os.Getenv("PIG_BIN")
	if bin == "" {
		t.Skip("set PIG_BIN to run the PiG integration test")
	}
	extension, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	logs := filepath.Join(dir, "logs")
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := fmt.Sprintf(`{"providers":{"devflowmock":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"mock-only","models":[{"id":"local","name":"local","contextWindow":32768,"maxTokens":2048}]}}}`, url)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, bin, "--offline", "--agent-dir", agent, "--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp", "--no-skills", "--no-context-files", "--approve", "-e", extension, "--model", "devflowmock/local")
	if os.Getenv("DEVFLOW_BUILT") == "1" {
		cmd.Args = slices.DeleteFunc(cmd.Args, func(arg string) bool { return arg == "-e" || arg == extension || arg == "--no-extensions" })
	}
	modules, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Args = append(cmd.Args, "-e", "builtin:codemode", "--tools", "read,grep,find,ls,edit,write,bash,codemode,devflow_dispatch")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "DEVFLOW_STATE_DIR=" + filepath.Join(dir, "state"), "PATH=" + os.Getenv("PATH"), "TMPDIR=" + agent, "DEVFLOW_TRACE_DIR=" + logs, "GOCACHE=" + filepath.Join(mustCacheDir(t), "go-build"), "GOTOOLCHAIN=local", "GOPROXY=off", "GOMODCACHE=" + strings.TrimSpace(string(modules)), "PIG_OFFLINE=1", "PIG_CODING_AGENT_DIR=" + agent}
	if len(withSkills) > 0 && withSkills[0] {
		cmd.Args = slices.DeleteFunc(cmd.Args, func(arg string) bool { return arg == "--no-skills" })
		cmd.Env = append(cmd.Env, "DEVFLOW_SKILL_CONFIG="+filepath.Join(dir, "guide"), "DEVFLOW_PROJECT_SKILLS=1", "DEVFLOW_KNOWLEDGE_DIR="+filepath.Join(dir, "kb"))
	}
	if _, err := os.Stat(filepath.Join(dir, "bin", "mise")); err == nil {
		cmd.Env = append(cmd.Env, "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	closeHost := sync.OnceFunc(func() {
		in.Close()
		cancel()
		cmd.Wait()
		if t.Failed() {
			t.Log(stderr.String())
		}
	})
	t.Cleanup(closeHost)
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	run := func(id, task, expect string) {
		t.Helper()
		message, parent := strings.CutPrefix(task, "@parent ")
		if !parent {
			message = "/devflow " + task
		}
		if err := json.NewEncoder(in).Encode(map[string]string{"type": "prompt", "id": id, "message": message}); err != nil {
			t.Fatal(err)
		}
		notified, responded := false, false
		for lines.Scan() {
			var e struct {
				Type, ID, Method, Error string
				Message                 json.RawMessage
				Success                 bool
			}
			if err := json.Unmarshal(lines.Bytes(), &e); err != nil {

				t.Fatal(err)
			}
			var message string
			_ = json.Unmarshal(e.Message, &message)
			if e.Type == "extension_ui_request" && e.Method == "confirm" {
				allow := strings.Contains(message, "mise run check:changed") || strings.Contains(message, "fixture-approved") || strings.Contains(message, "fixture-docs-only") || strings.Contains(message, "go test") || strings.Contains(message, "恢复") || strings.Contains(message, "载入")
				if err := json.NewEncoder(in).Encode(map[string]any{"type": "extension_ui_response", "id": e.ID, "confirmed": allow}); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if parent && e.Type == "agent_end" {
				notified = true
			}
			if !parent && e.Type == "extension_ui_request" && e.Method == "notify" {
				if !strings.Contains(message, expect) {
					t.Fatalf("%s: %s", id, e.Message)
				}
				notified = true
			}
			if e.Type == "response" && e.ID == id && e.Success {
				responded = true
			}
			if notified && responded {
				return
			}
			if e.Type == "extension_error" || (e.Type == "response" && !e.Success) {
				t.Fatalf("%s: %s", id, lines.Text())
			}
			if !parent && e.Type == "agent_start" {
				t.Fatal("unexpected parent model turn")
			}
		}
		t.Fatalf("PiG exited before %s: %v %v", id, ctx.Err(), lines.Err())
	}

	return run, closeHost
}
