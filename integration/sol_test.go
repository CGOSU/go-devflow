package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/state"
	"devflow/internal/trace"
)

var handlePattern = regexp.MustCompile(`obs_[a-zA-Z0-9-]+_[0-9a-f]{24}`)

func checkTrace(t *testing.T, dir, private string, expected map[string]string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "logs", "*.jsonl"))
	var metrics, delta bool
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), private) {
			t.Fatal("trace leaked tool output")
		}
		for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
			var event trace.Event
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatal(err)
			}
			if event.Event == "task.metrics" && event.Requests > 0 && event.ToolCalls > 0 && event.HeapBytes > 0 {
				metrics = true
			}
			if event.FirstDeltaMS != nil {
				delta = true
			}
			if status, ok := expected[event.Event]; ok && event.Status == status {
				if event.TaskID == "" || event.Role == "" || event.SessionKey == "" {
					t.Error("unlinked trace")
				}
				if event.Event == "sol.pack" || event.Event == "sol.reduce" {
					if event.BeforeBytes <= event.AfterBytes || event.AfterBytes <= 0 || event.SavedTokens <= 0 {
						t.Errorf("invalid metrics %+v", event)
					}
					t.Logf("%s %d -> %d bytes", event.Event, event.BeforeBytes, event.AfterBytes)
				}
				delete(expected, event.Event)
			}
		}
	}
	if !metrics || !delta || len(expected) > 0 {
		t.Fatalf("metrics=%v first delta=%v missing=%v", metrics, delta, expected)
	}
}

func TestRolePackingAndRecall(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	payload := strings.Repeat("text ", 2500) + "EVIDENCE_END"
	plain := strings.Repeat("old ", 3000) + "OLD_UNPACKED"
	if err := os.WriteFile(filepath.Join(dir, "plain.txt"), []byte(plain), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.txt"), []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var handle atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		history := fmt.Sprint(req.Messages)
		last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
		switch calls.Add(1) {
		case 1:
			invoke(w, "read", map[string]any{"path": "data.txt"})
		case 2, 3:
			if !strings.Contains(history, "EVIDENCE_END") {
				t.Error("observation lost too early")
			}
			say(w, "OK")
		case 4:
			id := handlePattern.FindString(history)
			handle.Store(id)
			if strings.Contains(history, "EVIDENCE_END") || id == "" {
				t.Errorf("no packed projection, id=%s size=%d", id, len(history))
			}
			// Leave a second full result old enough for packing, but restart
			// before another prompt boundary can replace it.
			invoke(w, "read", map[string]any{"path": "plain.txt"})
		case 5:
			invoke(w, "ls", map[string]any{"path": "."})
		case 6:
			say(w, "OK")
		case 7:
			if !strings.Contains(history, plain) || strings.Contains(history, "EVIDENCE_END") || !strings.Contains(history, handle.Load().(string)) {
				t.Error("projection not restored")
			}
			invoke(w, "obs_recall", map[string]any{"id": handle.Load()})
		case 8:
			if !strings.Contains(last, payload) {
				t.Errorf("cannot recall: %.125s", last)
			}
			say(w, "OK")
		case 9:
			invoke(w, "obs_recall", map[string]any{"id": handle.Load()})
		case 10:
			if strings.Contains(history, "EVIDENCE_END") || !strings.Contains(last, "归档") {
				t.Errorf("role isolation failed: %.120s", last)
			}
			say(w, "DENIED")
		default:
			t.Error("unexpected request")
			say(w, "BAD")
		}
	}))
	defer server.Close()
	run, stop := host(t, dir, server.URL)
	run("init", "init", "已创建")
	// Exercise an actual legacy context edit with both new entry points disabled.
	config := filepath.Join(dir, ".devflow.json")
	cfg, err := policy.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sol.Excluded = []string{"devflow_obs"}
	cfg.Sol.Ratio = new(float64) // make both old and new results economically eligible
	for role, p := range cfg.Roles {
		p.Tools = slices.DeleteFunc(p.Tools, func(t string) bool { return t == "codemode" })
		cfg.Roles[role] = p
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	run("one", "architect first", "OK")
	run("two", "architect second", "OK")
	run("three", "architect third", "OK")
	stop()
	states, _ := filepath.Glob(filepath.Join(dir, "state", "*", "*.json"))
	if len(states) != 1 {
		t.Fatal(states)
	}
	data, err := os.ReadFile(states[0])
	if err != nil {
		t.Fatal(err)
	}
	var record state.Record
	if err := json.Unmarshal(data, &record); err != nil || record.Savings.Packed <= 0 {
		t.Fatalf("missing savings: %v %+v", err, record.Savings)
	}
	expected := fmt.Sprintf("累计精简约 %d tokens", record.Savings.Packed)
	run, _ = host(t, dir, server.URL)
	run("resume", "resume "+strings.TrimSuffix(filepath.Base(states[0]), ".json"), expected)
	run("again", "architect again", "OK")
	run("other", "docs-commit other", "DENIED")
	run("savings", "status", expected)
	run("recalls", "status", "召回 1 次")
	checkTrace(t, dir, "EVIDENCE_END", map[string]string{"sol.pack": "packed", "sol.recall": ""})
}

func TestFusionAndReduction(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.go"), []byte("package demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	logData := strings.Repeat("checking package\n", 480) + "FAIL: diagnostic evidence\n"
	if err := os.WriteFile(filepath.Join(dir, "log.txt"), []byte(logData), 0600); err != nil {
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
			invoke(w, "flow_write", map[string]any{"path": "go.mod", "content": "module demo\n\ngo 1.26\n", "then_run": map[string]string{"command": "go test ./... && echo VERIFIED"}})
		case 2:
			if !strings.Contains(last, "[then_run:succeeded]") || !strings.Contains(last, "VERIFIED") {
				t.Errorf("missing validation: %.500s", last)
			}
			say(w, `{"status":"complete","summary":"ALL_OK"}`)
		case 3:
			invoke(w, "flow_bash", map[string]any{"command": "go test ./... && cat log.txt && exit 1"})
		case 4:
			id := handlePattern.FindString(last)
			if id == "" || !strings.Contains(last, "exit=1") || !strings.Contains(last, "FAIL: diagnostic evidence") || len(last) > 1024 {
				t.Errorf("bad receipt: %.200s size=%d", last, len(last))
			}
			invoke(w, "obs_recall", map[string]any{"id": id})
		case 5:
			if !strings.Contains(last, logData) {
				t.Errorf("failed to recall exact log: %.120s", last)
			}
			say(w, "REDUCED")
		case 6:
			invoke(w, "flow_edit", map[string]any{"path": "go.mod", "edits": []any{map[string]string{"oldText": "module demo", "newText": "module revised"}}, "then_run": map[string]string{"command": "touch unauthorized"}})
		case 7:
			if !strings.Contains(last, "[then_run:failed]") || !strings.Contains(last, "未获用户批准") {
				t.Errorf("incorrect rejection: %.200s", last)
			}
			say(w, "REJECTED")
		case 8:
			invoke(w, "codemode", map[string]string{"code": `text(await tools.flow_write({path:"nested.txt",content:"blocked",then_run:{command:"go test ./..."}}))`})
		case 9:
			if !strings.Contains(last, "then_run") {
				t.Errorf("unexpected nested output: %.180s", last)
			}
			say(w, "BLOCKED")
		default:
			t.Error("unexpected request")
			say(w, "BAD")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("queue", `queue [{"role":"developer-test","task":"create","check":"verify","require":["shell","change"]}]`, "核对")
	run("run", "run", "ALL_OK")
	run("check", "developer-test test", "REDUCED")
	run("reject", "developer-test edit", "REJECTED")
	run("nested", "developer-test scripted", "BLOCKED")
	run("savings", "status", "召回 1 次 · 动作融合 1 次")
	if _, err := os.Stat(filepath.Join(dir, "nested.txt")); !os.IsNotExist(err) {
		t.Fatal("nested action mutated file")
	}
	checkTrace(t, dir, "diagnostic evidence", map[string]string{"sol.reduce": "local", "sol.fusion": "validated", "sol.recall": ""})
	if _, err := os.Stat(filepath.Join(dir, "unauthorized")); !os.IsNotExist(err) {
		t.Fatal("ran rejected command")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err != nil || !strings.Contains(string(b), "revised") {
		t.Fatal("lost successful edit")
	}
}

func TestBoundaryNativeCompaction(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"compaction":{"enabled":true,"reserveTokens":16384,"keepRecentTokens":500}}`), 0600); err != nil {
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
		n := calls.Add(1)
		if strings.Contains(history, "FINAL_TASK") {
			if !strings.Contains(history, "ROLE_SUMMARY") || strings.Contains(history, "OLD_BODY") {
				t.Errorf("wrong context after compact: %d, bytes=%d", n, len(history))
			}
			say(w, "FINISHED")
			return
		}
		if n > 2 {
			say(w, "ROLE_SUMMARY")
			return
		}
		chunk(w, map[string]string{"role": "assistant", "content": "ACCEPTED"}, nil)
		fmt.Fprintf(w, "data: "+`{"id":"mock","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":5,"total_tokens":%d}}`+"\n\ndata: [DONE]\n\n", 8000+3700*n, 8005+3700*n)
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("first", "architect OLD_BODY "+strings.Repeat("first ", 2000), "ACCEPTED")
	run("second", "architect "+strings.Repeat("second ", 500), "ACCEPTED")
	run("third", "architect FINAL_TASK", "FINISHED")
	if calls.Load() != 4 {
		files, _ := filepath.Glob(filepath.Join(dir, "logs", "*.jsonl"))
		for _, f := range files {
			data, _ := os.ReadFile(f)
			for _, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, "context.usage") || strings.Contains(line, "compact") {
					t.Log(line)
				}
			}
		}
		t.Fatal("expected exactly one native summary", calls.Load())
	}
}

func TestModelReductionUsesOnlyDiagnosticCandidates(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	cfg := `{"version":1,"sol":{"evidencePreservingReducer":true,"reducerModel":"devflowmock/local"},"roles":{"architect":{"tools":["read"]},"developer-test":{"tools":["bash"]},"docs-commit":{"tools":["read"]}}}`
	if err := os.WriteFile(filepath.Join(dir, ".devflow.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("PRIVATE_PADDING\n", 1200)
	for i := 1; i <= 20; i++ {
		data += fmt.Sprintf("FAIL candidate #%d\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "log.txt"), []byte(data), 0600); err != nil {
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
			invoke(w, "flow_bash", map[string]string{"command": "go test -h >/dev/null 2>&1 ; cat log.txt; exit 1"})
		case 2:
			if strings.Contains(history, "PRIVATE_PADDING") || !strings.Contains(history, "FAIL candidate #7") || strings.Contains(history, "TASK_PROMPT") {
				t.Errorf("wrong selector request: %.135s", history)
			}
			say(w, "[1207]")
		case 3:
			if !strings.Contains(history, "L1207 FAIL candidate #7") || strings.Contains(history, "PRIVATE_PADDING") {
				t.Errorf("not an exact receipt: %.155s", history)
			}
			say(w, "FINISHED")
		default:
			t.Error("unexpected request")
			say(w, "BAD")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("test", "developer-test TASK_PROMPT", "FINISHED")
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
