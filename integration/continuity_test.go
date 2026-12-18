package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/sol"
)

// TUI input selection is tested separately. Check the actual PiG role
// transcript and provider requests after the checked queue has finished.
func TestCompletedQueuePrefix(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "preview"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := policy.Defaults()
			cfg.Persist = true
			cfg.Sol = sol.Defaults()
			if legacy {
				cfg.Sol.Excluded = []string{sol.Direct}
				cfg.Sol.Ratio = new(float64)
			}
			directConfig(t, dir, cfg)
			for _, s := range []string{"ARCH", "DEV", "DOC"} {
				body := "PRIVATE_" + s + " " + strings.Repeat("source ", 850) + "HIDDEN_MID" + strings.Repeat("tail ", 1050)
				if err := os.WriteFile(filepath.Join(dir, s), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			var prefix []json.RawMessage
			var tools json.RawMessage
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []json.RawMessage
					Tools    json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				n := calls.Add(1)
				history, _ := json.Marshal(req.Messages)
				last := string(req.Messages[len(req.Messages)-1])
				if n >= 8 {
					if len(req.Messages) <= len(prefix) || !reflect.DeepEqual(req.Messages[:len(prefix)], prefix) || !bytes.Equal(req.Tools, tools) {
						t.Errorf("request %d changed planner prefix or tools", n)
					}
					if bytes.Contains(history, []byte("PRIVATE_DOC")) || bytes.Contains(history, []byte("PRIVATE_DEV")) {
						t.Error("role history leak")
					}
				}
				switch n {
				case 1:
					invoke(w, "read", map[string]string{"path": "ARCH"})
				case 2:
					if !strings.Contains(last, "PRIVATE_ARCH") || strings.Contains(last, "HIDDEN_MID") != legacy {
						t.Error("unexpected initial result")
					}
					invoke(w, "ls", map[string]string{"path": "."})
				case 3:
					prefix, tools = req.Messages, req.Tools
					say(w, `[{"role":"developer-test","task":"开发检查","check":"核对","require":["read"]},{"role":"docs-commit","task":"文档检查","check":"核对","require":["read"]}]`)
				case 4:
					invoke(w, "read", map[string]string{"path": "DEV"})
				case 5:
					say(w, `{"status":"complete","summary":"PUBLIC_DEV"}`)
				case 6:
					invoke(w, "read", map[string]string{"path": "DOC"})
				case 7:
					say(w, `{"status":"complete","summary":"PUBLIC_DOC"}`)
				case 8:
					if strings.Count(last, "PUBLIC_DEV") != 1 || strings.Count(last, "PUBLIC_DOC") != 1 || !strings.Contains(last, "刚才那个方案") {
						t.Error("missing or repeated result")
					}
					// A fresh large tool result makes the next legacy packing
					// pass eligible again. It must not rewrite the earlier plan.
					invoke(w, "read", map[string]string{"path": "ARCH"})
				case 9:
					prefix = req.Messages
					say(w, "ADVICE")
				case 10:
					if strings.Contains(last, "PUBLIC_") {
						t.Error("repeated handoff")
					}
					say(w, "DETAIL")
				default:
					t.Error("extra model call")
					say(w, "unexpected")
				}
			}))
			defer server.Close()
			run, _ := host(t, dir, server.URL)
			run("plan", "plan 核对模块与说明", "核对后")
			run("next", "next", "PUBLIC_DEV")
			run("finish", "run", "PUBLIC_DOC")
			if calls.Load() != 7 {
				t.Fatalf("unexpected delivery turn: %d", calls.Load())
			}
			run("question", "architect 刚才那个方案还有没有更好的实现？", "ADVICE")
			run("detail", "architect 解释取舍", "DETAIL")
			if calls.Load() != 10 {
				t.Fatal(calls.Load())
			}
		})
	}
}
