package devflow

import (
	"fmt"
	"time"

	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const streamingLabel = "↓ 模型响应"

// A sample belongs to a single model request. Never carry usage across a
// tool boundary, or retain prompt, tool argument or model text in the footer.
type requestSample struct {
	start, first time.Time
	bytes        int
	output       int64
}

type activity struct {
	role, model, progress string
	started, changed      time.Time
	phase                 string
	request               requestSample
	result                []string
	tools                 map[string]string
}

func (a *activity) change(phase string, now time.Time) {
	a.phase, a.changed = phase, now
}

func (a *activity) observe(kind string, event map[string]any, now time.Time) {
	switch kind {
	case "authorization_start":
		a.change("等待授权", now)
	case "authorization_end":
		a.change("处理中", now)
	case "turn_start":
		a.request = requestSample{start: now}
		a.result = nil
		a.change("↑ 等待模型", now)
	case "message_update":
		delta, _ := event["assistantMessageEvent"].(map[string]any)
		switch delta["type"] {
		case "text_delta", "thinking_delta", "toolcall_delta":
			text, _ := delta["delta"].(string)
			if text == "" {
				return
			}
			if a.request.first.IsZero() {
				a.request.first = now
				a.change(streamingLabel, now)
			}
			a.request.bytes += len(text)
			partial, _ := delta["partial"].(map[string]any)
			usage, _ := partial["usage"].(map[string]any)
			if n := number(usage["output"]); n != nil && *n > 0 {
				a.request.output = *n
			}
		}
	case "message_end":
		m, _ := event["message"].(map[string]any)
		if m["role"] != "assistant" {
			return
		}
		a.result = a.request.metrics(m, now)
		a.change("处理中", now)
	case "tool_execution_start", "tool_execution_end":
		id, _ := event["toolCallId"].(string)
		if kind == "tool_execution_start" {
			if a.tools == nil {
				a.tools = make(map[string]string)
			}
			name, _ := event["toolName"].(string)
			a.tools[id] = tui.TruncateToWidth(cleanLine(name), 20, "…", false)
		} else {
			delete(a.tools, id)
		}
		label := "处理中"
		if len(a.tools) == 1 {
			for _, name := range a.tools {
				label = "执行 " + name
			}
		} else if len(a.tools) > 1 {
			label = fmt.Sprintf("执行工具 ×%d", len(a.tools))
		}
		a.change(label, now)
	case "auto_compaction_start", "session_before_compact":
		a.change("压缩上下文", now)
	case "auto_retry_start":
		a.result = nil
		a.change("等待重试", now)
	case "auto_retry_end", "auto_compaction_end", "session_compact", "session_compact_failed":
		a.change("处理中", now)
	}
}

func elapsed(d time.Duration) string {
	if d < 100*time.Millisecond {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Truncate(time.Second).String()
}

func (r requestSample) firstToken() string {
	if r.start.IsZero() || r.first.IsZero() {
		return ""
	}
	return "首包 " + elapsed(r.first.Sub(r.start))
}

// Both live and final rates include the initial wait, never tool execution.
// A provider's final usage takes precedence over all partial estimates.
func (r requestSample) metrics(m map[string]any, now time.Time) []string {
	switch m["stopReason"] {
	case "error":
		return []string{"请求失败"}
	case "aborted":
		return []string{"已中止"}
	}
	u, _ := m["usage"].(map[string]any)
	out, read, write := number(u["output"]), number(u["cacheRead"]), number(u["cacheWrite"])
	duration := now.Sub(r.start)
	if ms := number(m["durationMs"]); ms != nil && *ms > 0 {
		duration = time.Duration(*ms) * time.Millisecond
	}
	speed := "TPS —"
	output := ""
	if out != nil && *out > 0 {
		output = fmt.Sprintf("输出 %d", *out)
		if !r.start.IsZero() && duration > 0 {
			speed = fmt.Sprintf("%.1f TPS", float64(*out)/duration.Seconds())
		}
	}
	cache := "缓存 —"
	if read != nil && write != nil && *read >= 0 && *write >= 0 && (*read > 0 || *write > 0) {
		cache = fmt.Sprintf("缓存 R%d W%d", *read, *write)
	}
	return []string{speed, r.firstToken(), cache, output}
}

func (a *activity) live(now time.Time) []string {
	parts := []string{a.phase + " " + elapsed(now.Sub(a.changed))}
	r := a.request
	if !r.first.IsZero() && a.phase == streamingLabel && !r.start.IsZero() {
		if d := now.Sub(r.start).Seconds(); d > 0 {
			tokens := float64(r.output)
			if tokens == 0 {
				tokens = float64(r.bytes) / 4
			}
			parts = append(parts, fmt.Sprintf("≈%.1f TPS", tokens/d))
		}
		parts = append(parts, r.firstToken())
	}
	return append(parts, a.progress, a.model)
}

// Prefer complete measurements over a cut-off number on narrow terminals.
func statusLine(width int, parts ...string) string {
	var line string
	for _, part := range parts {
		if part == "" {
			continue
		}
		next := part
		if line != "" {
			next = line + " · " + part
		}
		if width <= 0 || tui.VisibleWidth(next) <= width {
			line = next
		} else if line == "" {
			return tui.TruncateToWidth(next, width, "…", false)
		}
	}
	return line
}
