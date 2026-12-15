package devflow

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/trace"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func pickerFixture(t *testing.T) *modelPicker {
	t.Helper()
	simple := map[string]any{"provider": "a", "id": "basic"}
	models := modelOptions([]map[string]any{
		{"provider": "b", "id": "think/v1", "name": "推理 Pro", "reasoning": true, "thinkingLevelMap": map[string]any{"minimal": nil, "max": "max"}},
		simple, simple,
	})
	if len(models) != 2 || models[0].id != "a/basic" || !slices.Equal(models[0].levels, []string{"off"}) {
		t.Fatal(models)
	}
	p, err := newPicker(&controlPanel{height: func() int { return 15 }}, "架构师", models, policy.Profile{Thinking: "auto"}, "a/basic", "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestModelSearchAndLevelSelection(t *testing.T) {
	m := pickerFixture(t)
	for _, key := range []string{"推理 PRO", "\r", "\x1b[F"} {
		m.HandleInput(key)
	}
	if m.chosen.id != "b/think/v1" || slices.Contains(m.levels, "minimal") || slices.Contains(m.levels, "xhigh") || m.levels[m.index] != "max" {
		t.Fatal(m.levels, m.chosen)
	}
	for _, line := range m.Render(34) {
		if tui.VisibleWidth(line) > 34 {
			t.Fatal(line)
		}
	}
	result, _ := m.HandleInput("\x13")
	if !result.Done || result.Value != "save" || m.selection().Thinking != "max" {
		t.Fatal(result)
	}
	if validateChoice(m.models, policy.Profile{Model: "a/basic", Thinking: "high"}, "") == nil {
		t.Fatal("unsupported level accepted")
	}
	if validateChoice(m.models, policy.Profile{Model: "b/other", Thinking: "off"}, "") == nil {
		t.Fatal("missing model accepted")
	}
}

func TestPickerCancelAndSession(t *testing.T) {
	p := pickerFixture(t)
	for _, input := range []string{"missing", "\r", "\x15", "\r", "\r", "\x1b", "\x1b"} {
		r, _ := p.HandleInput(input)
		if r.Done {
			t.Fatal("unexpected apply")
		}
	}
	if p.step != modelStep || p.query != "" {
		t.Fatal("lost picker state")
	}
	if r, _ := p.HandleInput("\x1b"); !r.Done || r.Value != nil {
		t.Fatal("escape must cancel")
	}
	p = pickerFixture(t)
	p.HandleInput("think")
	p.HandleInput("\r")
	p.HandleInput("\r")
	if r, _ := p.HandleInput("\r"); r.Value != "session" || p.selection().Model != "b/think/v1" {
		t.Fatal(r)
	}
}

func TestPanelModelShortcut(t *testing.T) {
	p := panelFixture(t, "paused")
	p.tab = rolesTab
	p.selected[rolesTab] = 1
	if !strings.Contains(strings.Join(p.Render(76), ""), "m 配置") {
		t.Fatal("edit shortcut not visible")
	}
	if r, _ := p.HandleInput("m"); r.Value != "m" || p.tabs[rolesTab][1].role != roles.Developer {
		t.Fatal(r)
	}
	if r, _ := p.HandleInput("s"); r.Done {
		t.Fatal("saved without draft")
	}
	p.staged = true
	if r, _ := p.HandleInput("s"); r.Value != "s" {
		t.Fatal("missing save action")
	}
}

func TestScopedDraftAndSelectiveSessionReset(t *testing.T) {
	base := policy.Defaults()
	key := scope{cwd: "project", parent: "session", config: base.Fingerprint(), provider: "p", model: "base"}
	draft := base
	draft.Roles = maps.Clone(base.Roles)
	profile := draft.Roles[roles.Docs]
	profile.Thinking = "high"
	draft.Roles[roles.Docs] = profile
	c := controller{draft: &roleDraft{key.parent, key.cwd, key.config, draft}}
	if c.effectiveConfig(key, base).Roles[roles.Docs].Thinking != "high" {
		t.Fatal("missing draft")
	}
	other := key
	other.parent = "other"
	if c.effectiveConfig(other, base).Fingerprint() != base.Fingerprint() {
		t.Fatal("leaked draft")
	}
	flow, err := roles.Restore(trace.New("", "test"), roles.Snapshot{Shared: []string{"shared"}, Slots: map[roles.Role]roles.Reference{roles.Docs: {Key: "s1", Cursor: 1}, roles.Developer: {Key: "s2", Cursor: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	defer flow.Close()
	w := work{key: key, config: base, flow: flow}
	w.updateProfiles(draft, key.config)
	if len(flow.Snapshot().Slots) != 2 {
		t.Fatal("thinking change cleared history")
	}
	next := draft
	next.Roles = maps.Clone(draft.Roles)
	profile.Model = "p/other"
	next.Roles[roles.Docs] = profile
	w.updateProfiles(next, next.Fingerprint())
	snap := flow.Snapshot()
	if len(snap.Slots) != 1 || snap.Slots[roles.Developer].Cursor != 1 || len(snap.Shared) != 1 || w.record.Scope != w.key.signature() {
		t.Fatal(snap)
	}
}

func TestPickerSeparatesCurrentValueFromCursor(t *testing.T) {
	m := pickerFixture(t)
	m.HandleInput("\x1b[B")
	frame := strings.Join(m.Render(74), "\n")
	for _, line := range strings.Split(frame, "\n") {
		if strings.Contains(line, "当前") && !strings.Contains(line, "跟随宿主") {
			t.Fatal(frame)
		}
	}
	if !strings.Contains(frame, "当前") || !strings.Contains(tui.StripTerminalSequences(frame), "› a/basic") {
		t.Fatal(frame)
	}
	m.HandleInput(strings.Repeat("长名称", 15) + "tail")
	frame = strings.Join(m.Render(38), "\n")
	if !strings.Contains(frame, "tail") || !strings.Contains(frame, "Ctrl+U") || strings.Contains(frame, "下一步") {
		t.Fatal(frame)
	}
	m.HandleInput("\x15")
	m.Render(16)
	m.HandleInput("\r")
	if m.step != modelStep {
		t.Fatal("advanced while hidden")
	}
}
