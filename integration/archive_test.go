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

func TestScopedArchive(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	for role, script := range map[string]string{"developer-test": "codemode", "architect": "architect_codemode", "docs-commit": "docs_codemode"} {
		t.Run(role, func(t *testing.T) {
			dir := t.TempDir()
			payload := strings.Repeat("first-part\n", 620) + "WITNESS_731\n" + strings.Repeat("last-part\n", 600) + "END_FILE"
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(payload), 0600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			var first string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
				code := func(s string) { invoke(w, script, map[string]string{"code": s}) }
				check := func(token string) {
					if !strings.Contains(last, token) {
						t.Errorf("want %q, got %.230s", token, last)
					}
				}
				switch calls.Add(1) {
				case 1:
					invoke(w, "read", map[string]string{"path": "a.txt"})
				case 2:
					check("已精简 read")
					check("END_FILE")
					first = regexp.MustCompile(`df_[0-9a-f]{24}`).FindString(last)
					if first == "" || strings.Contains(last, "WITNESS_731") {
						t.Error("unpacked read")
						say(w, "DONE")
						return
					}
					code(`const s=await tools.read({path:"a.txt"});if(!s.includes("WITNESS_"+731)) throw Error("truncated");text("only-short-output")`)
				case 3:
					check("only-short-output")
					code(`const a=await tools.devflow_obs_list({});if(a.items.length!==2) throw Error(JSON.stringify(a));const r=await tools.devflow_obs_search({id:a.items[0].id,query:"WITNESS_"});text(r.matches[0].text);text(await tools.read({path:"a.txt"}))`)
				case 4:
					check("已精简 " + script)
					check("WITNESS_731")
					check("END_FILE")
					code(`await tools.read({path:"a.txt"});throw Error("parent failed")`)
				case 5:
					check("parent failed")
					code(`text("after-fail="+(await tools.devflow_obs_list({})).items.length)`)
				case 6:
					check("after-fail=4")
					say(w, "DONE")
				case 7:
					code(fmt.Sprintf(`text("fresh="+(await tools.devflow_obs_list({})).items.length);try { await tools.devflow_obs_recall({id:%q});text("escaped")}catch{ text("denied") }`, first))
				case 8:
					check("fresh=0")
					check("denied")
					if strings.Contains(last, "escaped") {
						t.Error("escaped")
					}
					say(w, "DONE")
				default:
					t.Errorf("unexpected request")
					say(w, "DONE")
				}
			}))
			defer server.Close()
			run, _ := host(t, dir, server.URL)
			run("init", "init", "已创建")
			run("first", role+" query", "DONE")
			if calls.Load() == 6 {
				run("second", role+" again", "DONE")
			}
			if calls.Load() != 8 {
				t.Errorf("calls %d", calls.Load())
			}
		})
	}
}
