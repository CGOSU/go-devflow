package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNativeCoordinator(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		history := fmt.Sprint(req.Messages)
		tools := fmt.Sprint(req.Tools)
		n := calls.Add(1)
		t.Log(n, tools)
		switch n {
		case 1:
			if !strings.Contains(history, "只读协调者") || len(req.Tools) != 5 || !strings.Contains(tools, "devflow_dispatch") {
				t.Errorf("projection %s prompt=%v", tools, strings.Contains(history, "只读协调者"))
			}
			invoke(w, "bash", map[string]string{"command": "touch escaped"})
		case 2:
			invoke(w, "devflow_dispatch", map[string]string{"action": "architect", "task": "REVIEW_CASE"})
		case 3:
			if strings.Contains(tools, "devflow_dispatch") || !strings.Contains(history, "REVIEW_CASE") {
				t.Errorf("expected architect %v", req.Messages[len(req.Messages)-1])
			}
			say(w, "ARCH_PRIVATE\n"+`<devflow_handoff>{"summary":"BRIEF_OK","pending":["QUESTION"]}</devflow_handoff>`)
		case 4:
			if strings.Contains(history, "ARCH_PRIVATE") || !strings.Contains(history, "BRIEF_OK") || !strings.Contains(history, "QUESTION") {
				t.Errorf("bad handoff %v", req.Messages[len(req.Messages)-1])
			}
			say(w, "OK")
		case 5:
			if !strings.Contains(history, "ARCH_PRIVATE") {
				t.Error("lost role history")
			}
			say(w, "REUSED")
		case 6:
			invoke(w, "devflow_dispatch", map[string]string{"action": "developer-test", "task": "fixture-approved verification"})
		case 7:
			if !strings.Contains(history, "BRIEF_OK") || strings.Contains(history, "ARCH_PRIVATE") || !strings.Contains(tools, "flow_bash") {
				t.Error("incorrect cross-role handoff")
			}
			invoke(w, "flow_bash", map[string]string{"command": "touch refused"})
		case 8:
			if !strings.Contains(history, "未获用户批准") {
				t.Error("approval was not requested")
			}
			say(w, "could not run")
		case 9:
			if !strings.Contains(history, "需核对") {
				t.Error("failure missing from coordinator")
			}
			invoke(w, "devflow_dispatch", map[string]string{"action": "architect", "task": "no repeat"})
		case 10:
			if !strings.Contains(history, "本轮已派发") {
				t.Error("duplicate delegation")
			}
			say(w, "done")
		default:
			t.Error("unexpected call")
			say(w, "stop")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("main", "@parent hello", "")
	if _, err := os.Stat(filepath.Join(dir, "escaped")); !os.IsNotExist(err) {
		t.Fatal("parent escaped")
	}
	run("manual", "architect continue", "REUSED")
	run("again", "@parent try tool", "")
	if _, err := os.Stat(filepath.Join(dir, "refused")); !os.IsNotExist(err) {
		t.Fatal("refused command ran")
	}
	if calls.Load() != 10 {
		t.Error(calls.Load())
	}
}
