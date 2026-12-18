package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDeveloperFirstPreview(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "large.txt")
	body := "START\n" + strings.Repeat("中文内容\n", 500) + "MIDDLE_731\n" + strings.Repeat("other\n", 1000) + "END_MARK"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var prefix []json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []json.RawMessage
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		for _, v := range req.Tools {
			if v.Function.Name == "devflow_obs" || strings.HasPrefix(v.Function.Name, "devflow_obs_") {
				t.Error("direct archive tool")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := string(req.Messages[len(req.Messages)-1])
		switch calls.Add(1) {
		case 1:
			invoke(w, "codemode", map[string]string{"code": `if("codemode" in tools || "bash" in tools || "devflow_dispatch" in tools || typeof models!=="undefined") throw Error("escaped");const raw=await tools.read({path:"large.txt"}); if(!raw.includes("MIDDLE_"+731)) throw Error("missing middle");store("saved",731); text(raw)`})
		case 2:
			id := regexp.MustCompile(`df_[0-9a-f]{24}`).FindString(last)
			if id == "" || strings.Contains(last, "MIDDLE_731") || !strings.Contains(last, "START") || !strings.Contains(last, "END_MARK") {
				t.Errorf("no first preview: %.320s", last)
				say(w, "OK")
				return
			}
			prefix = req.Messages
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			invoke(w, "codemode", map[string]string{"code": fmt.Sprintf(`const id=%q;const l=await tools.devflow_obs_list({});if(!l.items.some(x=>x.id===id)) throw Error("list");const s=await tools.devflow_obs_search({id,query:"MIDDLE_"+load("saved")});const p=await tools.devflow_obs_recall({id,offset:s.matches[0].offset});text(p.text.slice(0,10))`, id)})
		case 3:
			if len(req.Messages) <= len(prefix) || !reflect.DeepEqual(prefix, req.Messages[:len(prefix)]) || !strings.Contains(last, "MIDDLE_731") {
				t.Errorf("unstable prefix or recall: %.380s", last)
			}
			invoke(w, "codemode", map[string]string{"code": `await tools.flow_bash({command:"touch forbidden.txt"})`})
		case 4:
			if !strings.Contains(last, "未获用户批准") {
				t.Errorf("missing refusal %.280s", last)
			}
			invoke(w, "codemode", map[string]string{"code": `// @options: {"timeout_ms": 50}
while (true) {}`})
		case 5:
			if !strings.Contains(last, "Script failed") || strings.Contains(last, "df_") {
				t.Errorf("deadline not enforced %.280s", last)
			}
			say(w, "OK")
		default:
			t.Error("unexpected request")
			say(w, "OK")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("dev", "developer-test preview", "OK")
	if _, err := os.Stat(filepath.Join(dir, "forbidden.txt")); !os.IsNotExist(err) {
		t.Fatal("unauthorized script command")
	}
	if calls.Load() != 5 {
		t.Errorf("requests %d", calls.Load())
	}
}
