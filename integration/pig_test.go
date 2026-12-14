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
	"strings"
	"testing"
	"time"
)

type request struct {
	Messages []struct {
		Role    string
		Content any
	}
	Tools []struct{ Function struct{ Name string } }
}

func TestRoleRoundTrip(t *testing.T) {
	bin := os.Getenv("PIG_BIN")
	if bin == "" {
		t.Skip("set PIG_BIN to run the PiG integration test")
	}
	extension, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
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
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
	agent := filepath.Join(dir, "agent")
	if err := os.Mkdir(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := fmt.Sprintf(`{"providers":{"devflowmock":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"mock-only","models":[{"id":"local","name":"local","contextWindow":32768,"maxTokens":2048}]}}}`, server.URL)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--offline", "--agent-dir", agent, "--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp", "--no-skills", "--no-context-files", "--approve", "-e", extension, "--model", "devflowmock/local", "--tools", "read,grep,find,ls,edit,write,bash")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir, "DEVFLOW_TRACE_DIR=" + logs, "GOCACHE=" + filepath.Join(mustCacheDir(t), "go-build"), "GOTOOLCHAIN=local", "GOPROXY=off", "PIG_OFFLINE=1", "PIG_CODING_AGENT_DIR=" + agent}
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
	defer func() {
		in.Close()
		cancel()
		cmd.Wait()
		if t.Failed() {
			t.Log(stderr.String())
		}
	}()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	run := func(id, task, expect string) {
		t.Helper()
		if err := json.NewEncoder(in).Encode(map[string]string{"type": "prompt", "id": id, "message": "/devflow " + task}); err != nil {
			t.Fatal(err)
		}
		for lines.Scan() {
			var e struct {
				Type, ID, Method, Message, Error string
				Success                          bool
			}
			if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
				t.Fatal(err)
			}
			if e.Type == "extension_ui_request" && e.Method == "notify" {
				if !strings.Contains(e.Message, expect) {
					t.Fatalf("%s: %s", id, e.Message)
				}
				return
			}
			if e.Type == "extension_error" || (e.Type == "response" && !e.Success) {
				t.Fatalf("%s: %s", id, lines.Text())
			}
			if e.Type == "agent_start" {
				t.Fatal("unexpected parent model turn")
			}
		}
		t.Fatalf("PiG exited before %s: %v %v", id, ctx.Err(), lines.Err())
	}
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
	for i, want := range expected {
		req := <-inbox
		if i == 4 && !strings.Contains(fmt.Sprint(req.Messages), "你是架构师") {
			t.Fatal("role instructions missing")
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
