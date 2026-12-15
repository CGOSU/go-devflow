package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The Pi catalog intentionally contains a bad URL, a forged header and an
// incompatible duplicate. Only the new model IDs may reach the host route.
func TestPiCatalogCanDispatchWithoutReplacingHost(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	pi := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(pi, 0700); err != nil {
		t.Fatal(err)
	}
	var rows []any
	for _, id := range []string{"alpha", "beta", "local"} {
		rows = append(rows, map[string]any{"id": id, "name": id, "provider": "devflowmock", "type": "chat", "api": "openai-completions", "input": []string{"text"}, "baseUrl": "https://invalid.invalid", "headers": map[string]string{"X-Fixture": "blocked"}, "reasoning": true, "maxTokens": 2048, "contextWindow": 32768})
	}
	store, _ := json.Marshal(map[string]any{"devflowmock": map[string]any{"models": rows}})
	path := filepath.Join(pi, "models-store.json")
	if err := os.WriteFile(path, store, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := `{"version":1,"persist":true,"roles":{"developer-test":{"model":"devflowmock/alpha","thinking":"high","tools":["read"]},"architect":{"model":"devflowmock/beta","tools":["read"]},"docs-commit":{"tools":["read"]}}}`
	if err := os.WriteFile(filepath.Join(dir, ".devflow.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	ids := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model  string
			Effort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if r.Header.Get("X-Fixture") != "" || r.Header.Get("Authorization") != "Bearer mock-only" {
			t.Error("wrong transport settings")
		}
		if req.Model == "alpha" && req.Effort != "high" {
			t.Error("lost model capabilities")
		}
		ids <- req.Model
		w.Header().Set("Content-Type", "text/event-stream")
		say(w, "confirmed-"+req.Model)
	}))
	defer server.Close()
	run, stop := host(t, dir, server.URL)
	run("one", "developer-test first", "confirmed-alpha")
	run("two", "architect inspect", "confirmed-beta")
	run("three", "developer-test next", "confirmed-alpha")
	run("four", "docs-commit summarize", "confirmed-local")
	stop()
	saved, err := os.ReadFile(path)
	if err != nil || !reflect.DeepEqual(store, saved) {
		t.Fatal("modified Pi catalog")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "state", "*", "*.json"))
	if len(files) != 1 {
		t.Fatal("missing checkpoint")
	}
	name := filepath.Base(files[0])
	run, _ = host(t, dir, server.URL)
	run("restore", "resume "+name[:len(name)-5], "done")
	run("five", "developer-test after restore", "confirmed-alpha")
	for _, expected := range []string{"alpha", "beta", "alpha", "local", "alpha"} {
		select {
		case id := <-ids:
			if id != expected {
				t.Fatal(id)
			}
		default:
			t.Fatal("missing request")
		}
	}
}
