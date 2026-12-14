package devflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/state"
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
			frame := p.Render(w)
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
	p := controlPanel{}
	id := state.ID()
	p.setRecent([]string{id + "  paused  1/2  12-15 12:00"}, false, true)
	p.HandleInput("\x1b[D")
	result, _ := p.HandleInput("\r")
	item, ok := p.command(result.Value)
	if !ok || item.body != id || item.action != "resume" {
		t.Fatal(item)
	}
}
