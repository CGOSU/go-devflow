package devflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/state"
	"devflow/internal/trace"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func panelFixture(t *testing.T, phase queue.Phase) *controlPanel {
	t.Helper()
	plan, err := queue.Decode("goal", `[{"role":"developer-test","task":"implement","check":"tests"},{"role":"docs-commit","task":"更新文档","check":"README 示例","require":["change"]}]`)
	if err != nil {
		t.Fatal(err)
	}
	plan.Index = 1
	plan.Phase = phase
	w := new(work)
	w.record.Plan = plan
	p := &controlPanel{height: func() int { return 19 }}
	p.setPlan(plan)
	p.setRoles(policy.Defaults(), []string{"read"}, "local", "test")
	p.actions(w)
	return p
}

func TestPanelNavigationDoesNotDispatchTasks(t *testing.T) {
	p := panelFixture(t, queue.Paused)
	for _, key := range []string{"\x1b[C", "\r"} {
		if result, err := p.HandleInput(key); err != nil || result.Done {
			t.Fatal(result, err)
		}
	}
	if !strings.Contains(p.detail, "README 示例") || !strings.Contains(p.detail, "change") {
		t.Fatal(p.detail)
	}
	p.HandleInput("\x1b")
	if p.detail != "" || p.selected[tasksTab] != 1 {
		t.Fatal("lost task cursor")
	}
	p.HandleInput("\t")
	if p.tab != rolesTab {
		t.Fatal("tab failed")
	}
	if r, _ := p.HandleInput("\r"); r.Done || !strings.Contains(p.detail, "local/test") {
		t.Fatal("pending queue allowed manual dispatch")
	}
	p.HandleInput("\x1b")
	p.HandleInput("a")
	result, err := p.HandleInput("\r")
	cmd, ok := p.command(result.Value)
	if err != nil || !result.Done || !ok || cmd.action != "next" {
		t.Fatal(result, err, cmd)
	}
	if _, ok := p.command("1/1"); ok {
		t.Fatal("detail became executable")
	}
}

func TestPanelUnknownRequiresConfirmation(t *testing.T) {
	p := panelFixture(t, queue.Unknown)
	if len(p.tabs[actionsTab]) != 1 {
		t.Fatal(p.tabs[actionsTab])
	}
	item := p.tabs[actionsTab][0]
	if item.action != "retry" || item.confirm == "" || item.body != "--confirm-unknown" {
		t.Fatal(item)
	}
	p.tab, p.staged = rolesTab, true
	frame := strings.Join(p.Render(84), "\n")
	if strings.Contains(frame, "m 配置") || strings.Contains(frame, "s 保存") || !strings.Contains(frame, "只读") {
		t.Fatal(frame)
	}
	for _, key := range []string{"m", "s"} {
		if result, _ := p.HandleInput(key); result.Done {
			t.Fatal("unknown outcome allowed edits")
		}
	}
	result, _ := p.HandleInput("\x1b")
	if !result.Done || result.Value != nil {
		t.Fatal("escape executed a command")
	}
}

func TestPanelFitsTerminalAndScrolls(t *testing.T) {
	p := panelFixture(t, queue.Ready)
	p.current = "\x1b[2J中文项目\r\n标题"
	for _, w := range []int{16, 22, 26, 40, 56, 83, 120} {
		for _, h := range []int{7, 10, 14, 22, 36} {
			p.height = func() int { return h }
			rows := len(p.Render(w))
			for tab := 0; tab < tabCount; tab++ {
				p.tab = tab
				frame := p.Render(w)
				if len(frame) != rows {
					t.Fatal("tab switch changed panel height", w, h, tab)
				}
				if len(frame) > h {
					t.Fatal("overflow", h)
				}
				for _, line := range frame {
					if tui.VisibleWidth(line) > w || strings.ContainsAny(line, "\r\n") || strings.Contains(line, "\x1b[2J") {
						t.Fatalf("invalid row for %d: %q", w, line)
					}
				}
			}
		}
	}
	p.height = func() int { return 14 }
	p.detail = strings.Repeat("长任务说明", 40) + "\n终点"
	p.Render(32)
	p.HandleInput("\x1b[F")
	if p.scroll == 0 || !strings.Contains(strings.Join(p.Render(32), ""), "终点") {
		t.Fatalf("failed to scroll %d/%d", p.scroll, p.limit)
	}
}

func TestPanelReadOnlyRecovery(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "state")
	t.Setenv("DEVFLOW_STATE_DIR", base)
	if rows, err := state.RecentFor(dir); err != nil || len(rows) != 0 {
		t.Fatal(err, rows)
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatal("browsing created storage")
	}
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := state.ID()
	plan, err := queue.Decode(strings.Repeat("长标题", 15)+"\n编号  fake", `[{"role":"developer-test","task":"first","check":"ok"},{"role":"docs-commit","task":"second","check":"ok"}]`)
	if err != nil {
		t.Fatal(err)
	}
	plan.Index, plan.Phase = 1, queue.Running
	if err := store.Save(&state.Record{ID: id, Plan: plan}); err != nil {
		t.Fatal(err)
	}
	rows, err := state.RecentFor(dir)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	p := controlPanel{height: func() int { return 20 }}
	p.setRecent(rows, false, true)
	p.HandleInput("\x1b[D")
	if frame := strings.Join(p.Render(36), "\n"); !strings.Contains(frame, "结果未知 1/2") || !strings.Contains(frame, "长标题") {
		t.Fatal(frame)
	}
	p.HandleInput("d")
	if !strings.Contains(p.detail, id) || !strings.Contains(p.detail, plan.Goal) {
		t.Fatal(p.detail)
	}
	p.HandleInput("\x1b")
	result, _ := p.HandleInput("\r")
	item, ok := p.command(result.Value)
	if !ok || item.body != id || item.action != "resume" {
		t.Fatal(item)
	}
}

func TestPanelMatchesWorkflowPhase(t *testing.T) {
	w := &work{flow: roles.New(trace.New("", "test"))}
	w.record.Plan = queue.Plan{Phase: queue.Paused, Index: 1, Tasks: make([]queue.Task, 2)}
	p := panelFixture(t, queue.Paused)
	for _, text := range []string{w.status(), w.badge(), w.summary(), strings.Join(p.Render(84), "\n")} {
		if !strings.Contains(text, "已暂停") || strings.Contains(text, "空闲") {
			t.Fatal(text)
		}
	}
	if p.selected[tasksTab] != 1 || !strings.Contains(p.heading(70), "已完成 1/2") {
		t.Fatal(p.heading(70))
	}
	p.tab = rolesTab
	if keys := p.keys(78); !strings.Contains(keys, "Enter 详情") || strings.Contains(keys, "派发") {
		t.Fatal(keys)
	}
}

func TestPanelShowsEffectiveRoleModel(t *testing.T) {
	cfg := policy.Defaults()
	cfg.Model = "project/forced"
	role := cfg.Roles[roles.Architect]
	role.Model = "provider/retained"
	cfg.Roles[roles.Architect] = role
	p := controlPanel{tab: rolesTab, height: func() int { return 22 }}
	p.setRoles(cfg, []string{"read"}, "host", "base")
	frame := strings.Join(p.Render(84), "\n")
	if !strings.Contains(frame, cfg.Model) || strings.Contains(frame, role.Model) || !strings.Contains(frame, "项目固定") {
		t.Fatal(frame)
	}
	p.HandleInput("d")
	if !strings.Contains(p.detail, role.Model) || !strings.Contains(p.detail, cfg.Model) {
		t.Fatal(p.detail)
	}
}

func TestPanelOnlyRunsVisibleSelection(t *testing.T) {
	p := panelFixture(t, queue.Ready)
	p.Render(16)
	if r, _ := p.HandleInput("\r"); r.Done {
		t.Fatal("executed hidden action")
	}
	p.Render(80)
	if _, ok := p.command("0/1"); ok {
		t.Fatal("accepted a different action")
	}
	if r, _ := p.HandleInput("\r"); !r.Done {
		t.Fatal("still locked after resize")
	}
}
