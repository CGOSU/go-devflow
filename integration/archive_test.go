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

func TestRolePreviewThreshold(t *testing.T) {
	for role, script := range map[string]string{"developer-test": "codemode", "docs-commit": "docs_codemode", "architect": "architect_codemode"} {
		t.Run(role, func(t *testing.T) {
			dir := t.TempDir()
			body := strings.Repeat("甲", 1100) + "\nMIDDLE_731\n" + strings.Repeat("乙", 1285) + "!"
			if err := os.WriteFile(filepath.Join(dir, "seven.txt"), []byte(body), 0600); err != nil {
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
				last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
				if n == 2 || n == 3 {
					if role == "architect" {
						if !strings.Contains(last, body) || strings.Contains(last, "已精简") {
							t.Errorf("architect lost 7 KiB: %.120s", last)
						}
					} else if !strings.Contains(last, "已精简") || strings.Contains(last, "MIDDLE_731") {
						t.Errorf("no 7 KiB preview: %.120s", last)
					}
				}
				switch n {
				case 1:
					invoke(w, "read", map[string]string{"path": "seven.txt"})
				case 2:
					invoke(w, script, map[string]string{"code": `const s=await tools.read({path:"seven.txt"});if(!s.includes("MIDDLE_"+731))throw Error("missing original");text(s)`})
				case 3:
					invoke(w, script, map[string]string{"code": `text("archives="+(await tools.devflow_obs_list({})).items.length)`})
				case 4:
					want := "archives=3"
					if role == "architect" {
						want = "archives=0"
					}
					if !strings.Contains(last, want) {
						t.Errorf("want %s, got %.120s", want, last)
					}
					say(w, "DONE")
				default:
					t.Error("extra request")
					say(w, "DONE")
				}
			}))
			defer server.Close()
			run, _ := host(t, dir, server.URL)
			run("init", "init", "已创建")
			run("first", role+" read", "DONE")
			if role != "architect" {
				run("stats", "status", "首轮预览 2 次 · 嵌套归档 1 次")
			}
			if calls.Load() != 4 {
				t.Errorf("calls %d", calls.Load())
			}
		})
	}
}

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
						t.Errorf("want %.60q, got %.230s", token, last)
					}
				}
				notPreviewed := func() {
					if strings.Contains(last, "已精简 ") {
						t.Errorf("archive result packed again: %.110s", last)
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
					notPreviewed()
					check("WITNESS_731")
					if script == "codemode" {
						check("END_FILE")
					} else {
						check("输出已截断")
						if len(last) > 8192 {
							t.Error("sandbox limit exceeded")
						}
					}
					code(`await tools.read({path:"a.txt"});throw Error("parent failed")`)
				case 5:
					check("parent failed")
					code(`text("after-fail="+(await tools.devflow_obs_list({})).items.length)`)
				case 6:
					check("after-fail=3")
					code(fmt.Sprintf(`const a=await tools.devflow_obs_recall({id:%q});const b=await tools.devflow_obs_recall({id:%q,offset:a.nextOffset});text(a.text+b.text)`, first, first))
				case 7:
					notPreviewed()
					check("WITNESS_731")
					code(`await tools.devflow_obs_list({});text("x".repeat(9000))`)
				case 8:
					notPreviewed()
					check(strings.Repeat("x", 4000))
					code(fmt.Sprintf(`await tools.devflow_obs_search({id:%q,query:"WITNESS"});text("y".repeat(9000))`, first))
				case 9:
					notPreviewed()
					check(strings.Repeat("y", 4000))
					code(`text("tools.devflow_obs_list({})"+"z".repeat(9000))`)
				case 10:
					check("已精简 " + script)
					check("tools.devflow_obs_list")
					say(w, "DONE")
				case 11:
					code(fmt.Sprintf(`text("fresh="+(await tools.devflow_obs_list({})).items.length);try { await tools.devflow_obs_recall({id:%q});text("escaped")}catch{ text("denied") }`, first))
				case 12:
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
			if calls.Load() == 10 {
				run("stats", "status", "首轮预览 2 次 · 嵌套归档 2 次")
				run("second", role+" again", "DONE")
			}
			if calls.Load() != 12 {
				t.Errorf("calls %d", calls.Load())
			}
		})
	}
}
