// Package catalog supplies missing chat model descriptions without registering
// providers, changing account settings, or replacing PiG's native catalog.
package catalog

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/MichaelKinsy/PiG/ai"
)

type Model = map[string]any

type route struct{ provider, api string }
type key struct{ provider, id string }

func field(m Model, name string) string { s, _ := m[name].(string); return s }

// Never send names of custom/local providers to pi.dev.
func publicProviders() map[string]bool {
	ids := map[string]bool{}
	for i := range ai.GeneratedModels {
		ids[ai.GeneratedModels[i].Provider] = true
	}
	return ids
}

// Missing uses the active host routes, including any user-configured endpoint.
// A model known to PiG but filtered out of GetAvailable must stay hidden.
func Missing(ctx context.Context, available, all []Model, only string) []Model {
	routes := map[route]string{}
	providers := map[string]bool{}
	seen := map[key]bool{}
	for _, m := range all {
		seen[key{field(m, "provider"), field(m, "id")}] = true
	}
	for _, m := range available {
		provider := field(m, "provider")
		if provider == "" || (only != "" && only != provider) {
			continue
		}
		seen[key{provider, field(m, "id")}] = true
		r := route{provider, field(m, "api")}
		base := field(m, "baseUrl")
		if r.api == "" || base == "" {
			continue
		}
		if prev, ok := routes[r]; ok && prev != base {
			routes[r] = ""
		} else {
			routes[r] = base
		}
		providers[provider] = true
	}
	if len(providers) == 0 {
		return nil
	}
	source := defaultSource()
	public := publicProviders()
	local := source.readPi()
	// Bound the total time even for accounts with many providers.
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	var mu sync.Mutex
	var out []Model
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for provider := range providers {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			records := source.records(ctx, provider, local[provider], public[provider])
			for _, raw := range records {
				m := decode(raw, provider)
				if m == nil {
					continue
				}
				base := routes[route{provider, field(m, "api")}]
				if base == "" {
					continue
				}
				m["baseUrl"] = base
				k := key{provider, field(m, "id")}
				mu.Lock()
				if !seen[k] {
					seen[k] = true
					out = append(out, m)
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}

// Use an allowlist: a catalog cannot redirect traffic or inject provider
// headers, credentials, request options, or a new transport into the host.
func decode(raw json.RawMessage, provider string) Model {
	var src Model
	if json.Unmarshal(raw, &src) != nil {
		return nil
	}
	if v, ok := src["type"]; ok && v != "chat" {
		return nil
	}
	if v, ok := src["provider"]; ok && v != provider {
		return nil
	}
	id, api := field(src, "id"), field(src, "api")
	if api == "" || len(id) == 0 || len(id) > 512 || strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return nil
	}
	for _, k := range []string{"contextWindow", "maxTokens"} {
		n, _ := src[k].(float64)
		if n < 1 || n > 1<<31 || n != float64(int(n)) {
			return nil
		}
	}
	if enabled, ok := src["enabled"]; ok && enabled != true {
		return nil
	}
	inputs, ok := src["input"].([]any)
	if !ok || !slices.Contains(inputs, any("text")) {
		return nil
	}
	m := src
	for k := range m {
		switch k {
		case "id", "name", "api", "reasoning", "input", "cost", "contextWindow", "maxTokens", "thinkingLevelMap", "compat", "inputLimits", "promptCache":
		default:
			delete(m, k)
		}
	}
	m["provider"] = provider
	if field(m, "name") == "" {
		m["name"] = id
	}
	return m
}
