package devflow

import (
	"fmt"
	"strings"
	"unicode"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

type controlPanel struct {
	section, roleMessage, footer  string
	staged                        bool
	project, phase, current, info string
	pending                       bool
	completed, total              int
	theme                         sdk.UITheme
	height                        func() int
	tabs                          [tabCount][]panelItem
	empty                         [tabCount]string
	selected                      [tabCount]int
	tab, scroll, limit            int
	detail                        string
}

func (p *controlPanel) diagnostics() string {
	if p.info != "" {
		return p.info
	}
	return "暂无活动工作流\n" + p.current + "\n\n" + help
}

func (p *controlPanel) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	var result sdk.RemoteComponentResult
	key, _ := tui.ParseKey(data)
	if key == "escape" || key == "q" || key == "ctrl+c" {
		if p.detail != "" {
			p.detail = ""
			p.scroll = 0
		} else {
			result.Done = true
		}
		return result, nil
	}
	if p.detail != "" {
		switch key {
		case "down", "j":
			p.scroll = min(p.limit, p.scroll+1)
		case "up", "k":
			p.scroll = max(0, p.scroll-1)
		case "home":
			p.scroll = 0
		case "end":
			p.scroll = p.limit
		}
		return result, nil
	}
	items := p.tabs[p.tab]
	cursor := &p.selected[p.tab]
	switch key {
	case "left", "shift+tab":
		p.tab = (p.tab + tabCount - 1) % tabCount
	case "right", "tab":
		p.tab = (p.tab + 1) % tabCount
	case "m", "s":
		if p.tab == rolesTab && len(items) > 0 && (key == "m" || p.staged) {
			return sdk.RemoteComponentResult{Done: true, Value: key}, nil
		}
	case "a":
		p.tab = actionsTab
	case "up", "k":
		*cursor = max(0, *cursor-1)
	case "down", "j":
		*cursor = max(0, min(len(items)-1, *cursor+1))
	case "d", "enter":
		if len(items) > 0 {
			item := items[*cursor]
			if key == "enter" && item.action != "" {
				result = sdk.RemoteComponentResult{Done: true, Value: fmt.Sprintf("%d/%d", p.tab, *cursor)}
			} else {
				p.detail = item.detail
			}
		}
		if key == "d" && p.detail == "" {
			p.detail = p.diagnostics()
		}
	}
	return result, nil
}

// Keep file names and model output from injecting terminal styles into the panel.
func cleanLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, tui.StripTerminalSequences(s))
}

func (p *controlPanel) Render(width int) []string {
	if width < 1 {
		return nil
	}
	height := p.height()
	if height == 0 {
		height = 24
	}
	rows := min(19, max(1, height-2))
	if p.detail == "" {
		// Keep the frame steady across tabs without filling a tall screen with blank rows.
		longest := 0
		for _, items := range p.tabs {
			longest = max(longest, len(items))
		}
		rows = min(rows, 9+longest)
	}
	if rows < 7 || width < 22 {
		return []string{tui.TruncateToWidth("DevFlow · Esc 关闭", width, "", true)}
	}
	inner := width - 4
	color := func(token, s string) string {
		if _, err := p.theme.GetFgAnsi(token); err != nil {
			return s
		}
		return p.theme.Fg(token, s)
	}
	accent := func(s string) string { return color("accent", s) }
	muted := func(s string) string { return color("muted", s) }
	var lines []string
	line := func(s string) {
		lines = append(lines, muted("│ ")+tui.TruncateToWidth(s, inner, "…", true)+muted(" │"))
	}
	rule := func(l, r string) string { return muted(l + strings.Repeat("─", width-2) + r) }
	lines = append(lines, rule("╭", "╮"))
	name := "DevFlow"
	if inner >= 48 {
		name += " 控制中心"
	}
	title := accent(p.theme.Bold(name)) + "  " + p.phase
	if p.total > 0 {
		title += fmt.Sprintf("  %d/%d", p.completed, p.total)
		if inner >= 45 {
			n := 10 * p.completed / p.total
			title += "  " + accent(strings.Repeat("━", n)) + muted(strings.Repeat("─", 10-n))
		}
	}
	if inner > 36 && p.project != "" {
		title += muted("  ·  " + cleanLine(p.project))
	}
	line(title)
	if rows >= 10 {
		message := p.current
		if p.tab == rolesTab && p.roleMessage != "" {
			message = p.roleMessage
		}
		line(muted(cleanLine(message)))
	}
	var tabs []string
	for i, name := range []string{"操作", "任务", "角色", "恢复"} {
		if i == p.tab {
			name = accent(p.theme.Bold("[" + name + "]"))
		} else {
			name = muted(name)
		}
		tabs = append(tabs, name)
	}
	if p.detail != "" {
		line(accent("详情"))
	} else if p.section != "" {
		line(accent(cleanLine(p.section)))
	} else if inner < 21 {
		line(tabs[p.tab] + "  ← →")
	} else {
		line(strings.Join(tabs, " "))
	}
	if rows >= 11 {
		lines = append(lines, rule("├", "┤"))
	}
	space := rows - len(lines) - 2
	footer := "←→ 切页  ↑↓ 选择  Enter 确认  d 详情  Esc 关闭"
	if inner < 48 {
		footer = "←→ 切页  ↑↓ 选择  ↵ 确认  d 详情  Esc"
	}
	if inner < 36 {
		footer = "←→ ↑↓ ↵ d Esc"
	}
	if p.footer != "" {
		footer = p.footer
		if inner < 42 {
			footer = "↑↓ 选择  ↵ 确认  Esc 返回"
		}
		if inner < 26 {
			footer = "↑↓ ↵ Esc"
		}
	}
	if p.tab == rolesTab {
		footer = "m 配置模型与推理  d 详情  ←→ 切页  Esc 关闭"
		if p.staged {
			footer = "m 配置  s 保存暂存  d 详情  ←→ 切页  Esc 关闭"
		}
		if inner < 46 {
			footer = "m 配置  d 详情  ←→  Esc"
			if p.staged {
				footer = "m 配置  s 保存  d 详情  Esc"
			}
		}
		if inner < 26 {
			footer = "m 配置  d  Esc"
			if p.staged {
				footer = "m 配置 s 保存 Esc"
			}
		}
	}
	items := p.tabs[p.tab]
	idx := p.selected[p.tab]
	if p.detail != "" {
		var wrapped []string
		for _, part := range strings.Split(p.detail, "\n") {
			wrapped = append(wrapped, tui.WrapTextWithAnsi(cleanLine(part), inner)...)
		}
		p.limit = max(0, len(wrapped)-space)
		p.scroll = min(p.scroll, p.limit)
		for _, row := range wrapped[p.scroll:min(p.scroll+space, len(wrapped))] {
			line(row)
		}
		footer = fmt.Sprintf("↑↓ 滚动  Esc 返回  %d/%d", p.scroll+1, p.limit+1)
	} else if len(items) == 0 {
		msg := p.empty[p.tab]
		if msg == "" {
			msg = "暂无任务"
		}
		line(muted(msg))
	} else {
		hint := space >= 4
		if hint {
			space--
		}
		start := max(0, min(idx-space/2, len(items)-space))
		for i := start; i < min(start+space, len(items)); i++ {
			label := cleanLine(items[i].label)
			if i == idx {
				line(accent(p.theme.Bold("› " + label)))
			} else {
				line("  " + label)
			}
		}
		if hint {
			for len(lines) < rows-3 {
				line("")
			}
			item := items[idx]
			prefix := ""
			if p.tab == rolesTab && item.action != "" {
				prefix = "↵ 派发  ·  "
			}
			if p.tab == resumeTab && item.action != "" {
				prefix = "↵ 恢复  ·  "
			}
			line(muted(prefix + cleanLine(item.hint)))
		}
	}
	for len(lines) < rows-2 {
		line("")
	}
	line(muted(footer))
	lines = append(lines, rule("╰", "╯"))
	return lines
}
