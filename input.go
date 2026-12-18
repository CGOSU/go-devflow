package devflow

import (
	"os"
	"path/filepath"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/trace"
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
		if intent := queue.Detect(text, ""); intent.Role == "" && !intent.Continue {
			return nil, nil
		}
		ctx.Notify("DevFlow 正忙，未派发新任务", "warning")
		return handled, nil
	}
	defer c.gate.Unlock()
	switch text {
	case "配置项目", "配置本项目", "检查配置", "仅检查配置":
		action := ""
		if strings.HasPrefix(text, "配置") {
			action = "configure"
		}
		if err := c.dispatch(ctx, "project", action, trace.Event{Status: "rules"}, func(answer string) { showRouteEntry(ctx, answer) }); err != nil {
			ctx.Notify(err.Error(), "error")
		}
		return handled, nil
	}
	intent := c.takeIntent(text)
	pending := c.work != nil && c.work.record.Plan.Current() != nil
	var hint string
	if intent.Continue {
		hint = c.work.nextHint()
		if hint == "" && c.work.completedQueue() {
			hint = "队列已完成，未重新执行。可直接追问方案，或说明新任务。"
		}
	}
	headingForModel := routingHeading(text)
	if intent.Role == "" && !(intent.Continue && pending) && headingForModel == "" && hint == "" {
		return nil, nil
	}
	// After accepting the task, even a failure must not replay it in the
	// parent session with different tools, context or permissions.
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return nil, nil
	}
	if hint != "" {
		ctx.Notify(hint, "info")
		return handled, nil
	}
	ev := trace.Event{Event: "route.decision", Status: "rules"}

	if intent.Role == "" && !pending {
		intent = c.classify(ctx, headingForModel, &ev)
		if intent.Role == "" {
			c.recordRoute(ev)
			return nil, nil
		}
	}
	ev.Role = string(intent.Role)
	if pending {
		ev.Status = "pending"
		c.recordRoute(ev)
		if (intent.Continue || intent.Plan) && (c.work.record.Plan.Phase == queue.Ready || c.work.record.Plan.Phase == queue.Paused) {
			ctx.Notify("已有交接计划。核对后用 /devflow next 执行一步，或用 /devflow run 执行剩余步骤。", "info")
			return handled, nil
		}
		ctx.Notify("有未完成的队列，本次未派发。用 /devflow 查看当前步骤或结束工作流。", "warning")
		return handled, nil
	}
	handoff := roles.Handoff{To: intent.Role}
	if c.work != nil {
		handoff.From = c.work.lastHandoff().To
	}
	heading, action := autoHeading(handoff), string(intent.Role)
	if intent.Plan {
		heading, action = "› 交接规划  "+handoffLabel(handoff), "plan"
	}
	if intent.Role != roles.Architect && (c.work == nil || !c.work.config.Persist) {
		if _, err := os.Lstat(filepath.Join(ctx.Cwd(), policy.Filename)); os.IsNotExist(err) {
			heading += " · 未初始化，仅可读取"
		}
	}
	showRouteEntry(ctx, heading+"  "+text)
	if err := c.dispatch(ctx, action, text, ev, func(answer string) { showRouteEntry(ctx, answer) }); err != nil {
		ctx.Notify("DevFlow · "+err.Error(), "error")
	}
	return handled, nil
}

func (c *controller) takeIntent(text string) queue.Intent {
	intent := queue.Detect(text, c.follow)
	c.follow = ""
	// Never inherit the final executor's write access or replay a bare continue.
	if intent == (queue.Intent{}) && c.work.completedQueue() && queue.ResultQuestion(text) {
		return queue.Intent{Role: roles.Architect}
	}
	return intent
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
		if before, after, ok := strings.Cut(line, " · 省约 "); ok && strings.HasPrefix(before, "› ") && strings.Contains(before, " → 预览 ") && tui.VisibleWidth(line) > width {
			lines = append(lines, tui.WrapTextWithAnsi(cleanLine(before), max(width, 1))...)
			line = "  省约 " + after
		}
		lines = append(lines, tui.WrapTextWithAnsi(cleanLine(line), max(width, 1))...)
	}
	return lines, nil
}
