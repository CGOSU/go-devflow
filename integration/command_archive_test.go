package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCommandArchive(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	payload := strings.Repeat("output\n", 820) + "PRIVATE_TEST_WITNESS\n" + strings.Repeat("output\n", 780)
	if err := os.WriteFile(filepath.Join(dir, "fixture-approved"), []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	var handle string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(fmt.Sprint(req.Messages), "省约") {
			t.Error("UI usage leaked to provider")
		}
		last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
		code := func(s string) { invoke(w, "codemode", map[string]string{"code": s}) }
		switch n.Add(1) {
		case 1:
			invoke(w, "flow_bash", map[string]string{"command": "cat fixture-approved"})
		case 2:
			handle = regexp.MustCompile(`df_[0-9a-f]{24}`).FindString(last)
			if handle == "" || strings.Contains(last, "PRIVATE_TEST_WITNESS") {
				t.Errorf("not packed %.140q", last)
			}
			code(`const r=await tools.flow_bash({command:"cat fixture-approved"});text("script="+r.output.includes("PRIVATE_TEST_WITNESS"))`)
		case 3:
			if !strings.Contains(last, "script=true") {
				t.Errorf("script got %.300q", last)
			}
			code(`text("count="+(await tools.devflow_obs_list({})).items.filter(x=>x.tool==="flow_bash").length)`)
		case 4:
			if !strings.Contains(last, "count=2") {
				t.Errorf("missing %.180q", last)
			}
			say(w, "DONE")
		case 5:
			code(fmt.Sprintf(`try{await tools.devflow_obs_recall({id:%q});text("leak")}catch{text("not available")}`, handle))
		case 6:
			if !strings.Contains(last, "not available") {
				t.Errorf("scope %.120q", last)
			}
			say(w, "DONE")
		default:
			t.Error("unexpected request")
			say(w, "DONE")
		}
	}))
	defer server.Close()
	run, stop := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("bash", "developer-test check command", "DONE")
	stop()
	paths, _ := filepath.Glob(filepath.Join(dir, "state", "*", "*.json"))
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	run, _ = host(t, dir, server.URL)
	run("resume", "resume "+strings.TrimSuffix(filepath.Base(paths[0]), ".json"), "DevFlow")
	run("stats", "status", "首轮预览 1 次 · 嵌套归档 1 次")
	run("after", "developer-test restored", "DONE")
	if n.Load() != 6 {
		t.Fatal(n.Load())
	}
	logs, _ := filepath.Glob(filepath.Join(dir, "logs", "*.jsonl"))
	if len(logs) == 0 {
		t.Fatal("missing traces")
	}
	for _, log := range logs {
		b, err := os.ReadFile(log)
		if err != nil || strings.Contains(string(b), "PRIVATE_TEST_WITNESS") || strings.Contains(string(b), "fixture-approved") {
			t.Error("trace privacy", err)
		}
	}
}
