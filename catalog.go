package devflow

import (
	"context"
	"fmt"

	"devflow/internal/catalog"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Only DevFlow's picker and role sessions see the supplement. Never replace
// a provider in the shared model runtime, which would also affect the parent.
func roleModels(ctx sdk.Context, provider string) ([]catalog.Model, error) {
	scoped, err := ctx.ScopedModels()
	if err != nil {
		return nil, err
	}
	if len(scoped) > 0 {
		out := make([]catalog.Model, 0, len(scoped))
		for _, entry := range scoped {
			out = append(out, entry.Model)
		}
		return out, nil
	}
	registry := ctx.ModelRegistry()
	available, err := registry.GetAvailable()
	if err != nil {
		return nil, err
	}
	if len(available) == 0 {
		return available, nil
	}
	all, err := registry.GetAll()
	if err != nil {
		return available, nil
	}
	run, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-run.Done():
		}
	}()
	extra := catalog.Missing(run, available, all, provider)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append(available, extra...), nil
}

// PiG resolves child model IDs again during CreateAgentSession. Its provider
// registration can replace a whole model list, so isolate it from the parent.
type supplementalRuntime struct {
	runtime *sdk.ModelRuntime
	models  map[string]map[string]catalog.Model
}

func (s *supplementalRuntime) resolve(ctx sdk.Context, provider, id string) (catalog.Model, *sdk.ModelRuntime, error) {
	m, err := ctx.ModelRegistry().Find(provider, id)
	if err != nil || m != nil {
		return m, nil, err
	}
	models, err := roleModels(ctx, provider)
	if err != nil {
		return nil, nil, err
	}
	for _, candidate := range models {
		if candidate["provider"] == provider && candidate["id"] == id {
			m = candidate
			break
		}
	}
	if m == nil {
		return nil, nil, fmt.Errorf("PiG 和原版 Pi 的可用目录中均未找到模型 %s/%s", provider, id)
	}
	if s.runtime == nil {
		s.runtime, err = sdk.ModelRuntimeCreate(ctx, sdk.ModelRuntimeCreateOptions{RefreshOnCreate: new(false)})
		if err != nil {
			return nil, nil, err
		}
		s.models = map[string]map[string]catalog.Model{}
	}
	group := s.models[provider]
	if group == nil {
		group = map[string]catalog.Model{}
	}
	definitions := []catalog.Model{m}
	for other, model := range group {
		if other != id {
			definitions = append(definitions, model)
		}
	}
	if err := s.runtime.RegisterProvider(provider, map[string]any{"models": definitions}); err != nil {
		return nil, nil, err
	}
	resolved, err := s.runtime.GetModel(provider, id)
	if err != nil {
		return nil, nil, err
	}
	if resolved == nil || resolved["baseUrl"] != m["baseUrl"] || resolved["api"] != m["api"] {
		return nil, nil, fmt.Errorf("无法核对补充模型的请求地址或接口 %s/%s", provider, id)
	}
	group[id] = m
	s.models[provider] = group
	return resolved, s.runtime, nil
}
