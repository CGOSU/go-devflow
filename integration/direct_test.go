package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/sol"
)

func directConfig(t *testing.T, dir string, cfg policy.Config) {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, policy.Filename), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDirectObservation(t *testing.T) {
	for _, role := range []string{"architect", "developer-test", "docs-commit"} {
		t.Run(role, func(t *testing.T) {
			dir := t.TempDir()
			cfg := policy.Defaults()
			cfg.Persist = true
			cfg.Sol = sol.Defaults()
			directConfig(t, dir, cfg)
			path := filepath.Join(dir, "large.txt")
			head := strings.Repeat("中文资料\n", 450)
			body := head + "MIDDLE_731\n" + strings.Repeat("end\n", 1200) + "LAST"
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			var tools json.RawMessage
			var prefix []json.RawMessage
			var id, preview string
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
				if n == 1 {
					tools = req.Tools
				}
				if n <= 6 {
					if !bytes.Equal(tools, req.Tools) {
						t.Errorf("request %d: tools changed", n)
					}
					if len(req.Messages) <= len(prefix) || len(prefix) > 0 && !reflect.DeepEqual(prefix, req.Messages[:len(prefix)]) {
						t.Errorf("request %d: prefix changed", n)
					}
				}
				prefix = req.Messages
				var msg struct{ Content any }
				if err := json.Unmarshal(req.Messages[len(req.Messages)-1], &msg); err != nil {
					t.Error(err)
				}
				last := fmt.Sprint(msg.Content)
				check := func(want string) {
					if !strings.Contains(last, want) {
						t.Errorf("request %d want %q: %.210s", n, want, last)
					}
				}
				switch n {
				case 1:
					if !bytes.Contains(tools, []byte(`"name":"devflow_obs"`)) || bytes.Contains(tools, []byte(`codemode"`)) {
						t.Error("expected only direct archive access")
					}
					invoke(w, "read", map[string]string{"path": "large.txt"})
				case 2:
					preview = last
					id = regexp.MustCompile(`df_[a-f0-9]{24}`).FindString(last)
					if id == "" || strings.Contains(last, "MIDDLE_731") || strings.Contains(last, "tools.") {
						t.Errorf("missing direct preview %.200s", last)
						say(w, "DONE")
						return
					}
					check(`devflow_obs({action:"recall"`)
					check(`devflow_obs({action:"search"`)
					check("LAST")
					if err := os.Remove(path); err != nil {
						t.Error(err)
					}
					invoke(w, "devflow_obs", map[string]any{"action": "list"})
				case 3:
					check(id)
					check(fmt.Sprint(len(body)))
					invoke(w, "devflow_obs", map[string]any{"action": "search", "id": id, "query": "MIDDLE_"})
				case 4:
					check("MIDDLE_731")
					check(fmt.Sprint(len(head)))
					invoke(w, "devflow_obs", map[string]any{"action": "recall", "id": id, "offset": len(head)})
				case 5:
					check("MIDDLE_731")
					check(fmt.Sprintf("nextOffset=%d", len(head)+4096))
					invoke(w, "devflow_obs", map[string]any{"action": "recall", "id": id, "offset": 1})
				case 6:
					check("UTF-8")
					say(w, "DONE")
				case 7, 9, 11:
					history, _ := json.Marshal(req.Messages)
					if n == 9 && bytes.Contains(history, []byte(id)) {
						t.Error("private history reached another role")
					}
					if n == 11 && !slices.ContainsFunc(req.Messages, func(raw json.RawMessage) bool {
						var item struct{ Content any }
						return json.Unmarshal(raw, &item) == nil && item.Content == preview
					}) {
						t.Error("preview lost on resume")
					}
					invoke(w, "devflow_obs", map[string]string{"action": "recall", "id": id})
				case 8, 10, 12:
					check("当前派发没有该归档")
					say(w, "DONE")
				default:
					t.Error("extra request")
					say(w, "DONE")
				}
			}))
			defer server.Close()
			run, stop := host(t, dir, server.URL)
			run("first", role+" inspect", "DONE")
			if calls.Load() != 6 {
				t.Fatalf("requests %d", calls.Load())
			}
			run("stats", "status", "首轮预览 1 次 · 嵌套归档 0 次")
			run("recalls", "status", "召回 1 次")
			if role != "architect" {
				return
			}
			run("next", role+" again", "DONE")
			run("other", "docs-commit other", "DONE")
			stop()
			states, _ := filepath.Glob(filepath.Join(dir, "state", "*", "*.json"))
			if len(states) != 1 {
				t.Fatal(states)
			}
			run, _ = host(t, dir, server.URL)
			run("resume", "resume "+strings.TrimSuffix(filepath.Base(states[0]), ".json"), "首轮预览 1 次")
			run("restored", role+" restored", "DONE")
			run("unchanged", "status", "召回 1 次")
			if calls.Load() != 12 {
				t.Fatalf("requests %d", calls.Load())
			}
		})
	}
}

func TestDirectLookupIsNotEvidence(t *testing.T) {
	dir := t.TempDir()
	cfg := policy.Defaults()
	cfg.Sol = sol.Defaults()
	cfg.Persist = true
	directConfig(t, dir, cfg)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch calls.Add(1) {
		case 1:
			invoke(w, "devflow_obs", map[string]any{"action": "list"})
		case 2:
			if !strings.Contains(fmt.Sprint(req.Messages[len(req.Messages)-1].Content), `"items":[]`) {
				t.Error("missing empty archive list")
			}
			say(w, `{"status":"complete","summary":"checked","pending":[]}`)
		default:
			t.Error("extra request")
			say(w, "unexpected")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("queue", `queue [{"role":"docs-commit","task":"check","check":"read","require":["read"]}]`, "核对")
	run("next", "next", "缺少成功工具回执")
}

func TestDirectUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name            string
		disabled        bool
		excluded, tools []string
	}{
		{"disabled", true, nil, []string{"read"}},
		{"direct-excluded", false, []string{"devflow_obs"}, []string{"read"}},
		{"only", false, nil, []string{"read"}},
		{"excluded", false, []string{"read"}, []string{"read"}},
		{"no-query", false, nil, []string{"edit"}},
		{"no-tools", false, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := policy.Defaults()
			cfg.Sol = sol.Defaults()
			if tc.name == "only" {
				agent := filepath.Join(dir, "agent")
				if err := os.MkdirAll(agent, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"codemode":{"mode":"only"}}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg.Sol.ObservationPack = !tc.disabled
			cfg.Sol.Excluded = tc.excluded
			cfg.Roles["developer-test"] = policy.Profile{Tools: tc.tools}
			directConfig(t, dir, cfg)
			body := strings.Repeat("plain ", 1600)
			if err := os.WriteFile(filepath.Join(dir, "plain"), []byte(body), 0600); err != nil {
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
				for _, tool := range req.Tools {
					if tool.Function.Name == "devflow_obs" || strings.Contains(tool.Function.Name, "codemode") {
						t.Error(tool.Function.Name)
					}
				}
				if calls.Add(1) == 1 && slices.Contains(tc.tools, "read") {
					invoke(w, "read", map[string]string{"path": "plain"})
					return
				}
				if slices.Contains(tc.tools, "read") && !strings.Contains(fmt.Sprint(req.Messages), body) {
					t.Error("unexpected preview")
				}
				say(w, "DONE")
			}))
			defer server.Close()
			run, _ := host(t, dir, server.URL)
			run("first", "developer-test inspect", "DONE")
		})
	}
}
