package devflow

import (
	"strings"

	"devflow/internal/queue"
	"devflow/internal/roles"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// Only claim plain, idle terminal submissions. Commands, attachments,
// steering and extension-generated messages have their own PiG semantics.
func plainInput(event map[string]any) string {
	if event["source"] != "interactive" {
		return ""
	}
	if behavior, _ := event["streamingBehavior"].(string); behavior != "" {
		return ""
	}
	if images, _ := event["images"].([]any); len(images) > 0 {
		return ""
	}
	text, _ := event["text"].(string)
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
		return ""
	}
	return text
}

func (c *controller) input(ctx sdk.Context, event map[string]any) (any, error) {
	if ctx.Mode() != "tui" {
		return nil, nil
	}
	text := plainInput(event)
	if text == "" {
		if event["source"] == "interactive" && c.gate.TryLock() {
			c.follow = ""
			c.gate.Unlock()
		}
		return nil, nil
	}
	handled := map[string]any{"action": "handled"}
	if !c.gate.TryLock() {
		if queue.DetectRole(text, "") == "" {
			return nil, nil
		}
		ctx.Notify("DevFlow 正忙，未派发新任务", "warning")
		return handled, nil
	}
	defer c.gate.Unlock()
	role := queue.DetectRole(text, c.follow)
	c.follow = ""
	if role == "" {
		return nil, nil
	}
	// After accepting the task, even a failure must not replay it in the
	// parent session with different tools, context or permissions.
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return nil, nil
	}
	if c.work != nil && c.work.record.Plan.Current() != nil {
		ctx.Notify("有未完成的队列，本次未派发。用 /devflow 查看当前步骤或结束工作流。", "warning")
		return handled, nil
	}
	handoff := roles.Handoff{To: role}
	if c.work != nil {
		handoff.From = c.work.lastHandoff().To
	}
	showRouteEntry(ctx, autoHeading(handoff)+"  "+text)
	if err := c.dispatch(ctx, string(role), text, func(answer string) { showRouteEntry(ctx, answer) }); err != nil {
		ctx.Notify("DevFlow · "+err.Error(), "error")
	}
	return handled, nil
}

func autoHeading(h roles.Handoff) string {
	label := "自动选角"
	if h.From != "" {
		if h.From == h.To {
			label = "沿用角色"
		} else {
			label = "角色切换"
		}
	}
	return "› " + label + "  " + handoffLabel(h)
}

// A custom entry is visible in the transcript without becoming an LLM
// message. In particular the next parent prompt must not replay role output.
const routeEntry = "devflow.route"

func showRouteEntry(ctx sdk.Context, text string) {
	if err := ctx.AppendEntry(routeEntry, text); err != nil {
		ctx.Notify(cleanLine(text), "info")
	}
}

func renderRouteEntry(_ sdk.Context, entry map[string]any, _ sdk.EntryRenderOptions, width int) ([]string, error) {
	text, _ := entry["data"].(string)
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, tui.WrapTextWithAnsi(cleanLine(line), max(width, 1))...)
	}
	return lines, nil
}
