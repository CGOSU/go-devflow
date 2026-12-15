package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const modelJSON = `{"type":"chat","id":"supplement","provider":"openai-codex","name":"Astra","api":"openai-codex-responses","baseUrl":"https://invalid.invalid","input":["text"],"contextWindow":272000,"maxTokens":128000,"headers":{"X-Token":"bad"},"apiKey":"bad","reasoning":true,"thinkingLevelMap":{"max":"max","off":null}}`

func TestMergeOnlyMissingAuthorizedChatModels(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("PI_CODING_AGENT_DIR", root)
	t.Setenv("PI_OFFLINE", "1")
	original := Model{"provider": "openai-codex", "api": "openai-codex-responses", "baseUrl": "https://host.invalid", "id": "original"}
	hidden := Model{"provider": "openai-codex", "id": "hidden"}
	available := []Model{original}
	all := []Model{original, hidden}
	variants := []string{modelJSON, modelJSON,
		strings.ReplaceAll(modelJSON, "supplement", "original"),
		strings.ReplaceAll(modelJSON, "supplement", "hidden"),
		strings.ReplaceAll(strings.ReplaceAll(modelJSON, "supplement", "wrong-type"), "chat", "image"),
		strings.ReplaceAll(strings.ReplaceAll(modelJSON, "supplement", "wrong-api"), "openai-codex-responses", "other"),
		strings.ReplaceAll(strings.ReplaceAll(modelJSON, "supplement", "disabled"), `"reasoning":true`, `"enabled":false`),
		strings.ReplaceAll(strings.ReplaceAll(modelJSON, "supplement", "wrong-provider"), "openai-codex", "other"),
	}
	store := `{"openai-codex":{"models":[` + strings.Join(variants, ",") + `]}}`
	if err := os.WriteFile(filepath.Join(root, "models-store.json"), []byte(store), 0600); err != nil {
		t.Fatal(err)
	}
	got := Missing(t.Context(), available, all, "")
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	m := got[0]
	if m["id"] != "supplement" || m["baseUrl"] != original["baseUrl"] || m["thinkingLevelMap"] == nil || m["headers"] != nil || m["apiKey"] != nil {
		t.Fatal(m)
	}
	if len(Missing(t.Context(), available, all, "other")) != 0 {
		t.Fatal("provider filter ignored")
	}
	if len(Missing(t.Context(), nil, all, "")) != 0 {
		t.Fatal("imported provider without an account")
	}
	if !publicProviders()["openai-codex"] || publicProviders()["my-private-gateway"] {
		t.Fatal("wrong public provider selection")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRemoteRefreshCacheAndFallback(t *testing.T) {
	s := source{cacheDir: t.TempDir()}
	calls := 0
	body := `{"models":[` + modelJSON + `]}`
	s.client = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Scheme != "https" || r.URL.Host != "pi.dev" || r.URL.Path != "/api/models/providers/openai-codex" || r.Method != "GET" || r.Body != nil || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected request %v", r)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	get := func(local entry) string {
		t.Helper()
		rows := s.records(t.Context(), "openai-codex", local, true)
		if len(rows) != 1 {
			t.Fatalf("got %d models", len(rows))
		}
		return field(decode(rows[0], "openai-codex"), "id")
	}
	if get(entry{}) != "supplement" || get(entry{}) != "supplement" || calls != 1 {
		t.Fatal("fresh cache miss", calls)
	}
	stale := entry{Models: []json.RawMessage{json.RawMessage(modelJSON)}, Checked: time.Now().Add(-5 * time.Hour).UnixMilli()}
	s.save("openai-codex", stale)
	body = `{"models":[{"id":"invalid","api":"other"}]}`
	if get(entry{}) != "supplement" || calls != 2 {
		t.Fatal("bad remote data replaced good cache")
	}
	s.offline = true
	if get(entry{}) != "supplement" || calls != 2 {
		t.Fatal("offline attempted refresh")
	}
	s.offline = false
	s.records(t.Context(), "private", entry{}, false)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	s.records(canceled, "openai-codex", entry{}, true)
	if calls != 2 {
		t.Fatal("unexpected request")
	}
}

func TestSupportedPiFormats(t *testing.T) {
	for _, body := range []string{"[" + modelJSON + "]", `{"models":[` + modelJSON + "]}", `{"supplement":` + modelJSON + "}"} {
		rows, err := parse([]byte(body), "openai-codex")
		if err != nil || len(rows) != 1 {
			t.Fatal(err)
		}
	}
}
