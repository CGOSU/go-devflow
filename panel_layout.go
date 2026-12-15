package devflow

import (
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// All sizing uses terminal cells, including CJK, combining marks and PiG styles.
func cell(text string, width int) string {
	if width <= 0 {
		return ""
	}
	return tui.TruncateToWidth(text, width, "…", true)
}

func pair(left, right string, width int) string {
	if right == "" {
		return cell(left, width)
	}
	n := width - tui.VisibleWidth(right)
	if n < 3 {
		return cell(right, width)
	}
	return cell(left, n-1) + " " + right
}

func (p *controlPanel) ink(token, text string) string {
	if _, err := p.theme.GetFgAnsi(token); err != nil {
		return text
	}
	return p.theme.Fg(token, text)
}
func (p *controlPanel) quiet(s string) string    { return p.ink("muted", s) }
func (p *controlPanel) emphasis(s string) string { return p.ink("accent", p.theme.Bold(s)) }

func (p *controlPanel) heading(width int) string {
	brand := p.theme.Bold("DevFlow")
	if p.section != "" {
		return pair(p.theme.Bold(cleanLine(p.phase)), p.quiet(fmt.Sprintf("%d / 3", p.pickerStep)), width)
	}
	right := p.phase
	if p.total > 0 {
		progress := fmt.Sprintf("%d/%d", p.completed, p.total)
		if width >= 48 && p.completed < p.total {
			right += "  ·  已完成 " + progress
		} else {
			right += "  " + progress
		}
	}
	if p.tab == resumeTab && len(p.tabs[resumeTab]) > 0 && p.tabs[resumeTab][0].action == "resume" {
		right = fmt.Sprintf("最近 %d 条", len(p.tabs[resumeTab]))
	}
	if p.locked || p.warning != "" {
		right = p.ink("warning", right)
	}
	if width >= 40 && p.project != "" {
		brand += p.quiet("  /  " + cleanLine(p.project))
	}
	return pair(brand, right, width)
}

func (p *controlPanel) nav(width int) string {
	if p.section != "" {
		return p.emphasis(cleanLine(p.section))
	}
	names := []string{"操作", "任务", "角色", "工程", "技能", "恢复"}
	if p.detail != "" {
		return p.emphasis(names[p.tab]) + p.quiet("  /  详情")
	}
	if width < 31 {
		return p.emphasis(names[p.tab]) + p.quiet("   ← →")
	}
	gap := "  "
	if width < 46 {
		gap = " "
	}
	for i, name := range names {
		if width < 41 {
			if i == p.tab {
				names[i] = p.emphasis("[" + name + "]")
			} else {
				names[i] = p.quiet(name)
			}
		} else if i == p.tab {
			names[i] = p.emphasis("[" + name + "]")
		} else {
			names[i] = p.quiet(" " + name + " ")
		}
	}
	return strings.Join(names, gap)
}

// Include whole shortcuts in priority order. Never leave a dangling key label.
func shortcuts(width int, keys ...string) string {
	result := ""
	for _, key := range keys {
		if key == "" {
			continue
		}
		next := key
		if result != "" {
			next = result + "   " + key
		}
		if tui.VisibleWidth(next) <= width {
			result = next
		}
	}
	return result
}

func (p *controlPanel) keys(width int) string {
	back, exit := "Esc 返回", "Esc 关闭"
	enter := "Enter "
	if width < 48 {
		enter = "↵ "
	}
	if width < 29 || (width < 35 && p.tab == rolesTab && p.staged) {
		exit, back = "Esc", "Esc"
	}
	if p.detail != "" {
		if p.limit == 0 {
			return back
		}
		return shortcuts(width, back, "↑↓ 滚动", fmt.Sprintf("%d/%d", p.scroll+1, p.limit+1))
	}
	items := p.tabs[p.tab]
	if p.section != "" {
		if len(items) == 0 {
			return shortcuts(width, back, "Ctrl+U 清空")
		}
		action := p.footer
		if action != "" {
			action = enter + action
		}
		return shortcuts(width, action, back, p.extraKey, "↑↓ 选择")
	}
	if len(items) == 0 {
		return shortcuts(width, exit, "←→ 切页")
	}
	item := items[p.selected[p.tab]]
	primary := "详情"
	switch {
	case item.prompt != "":
		primary = "输入"
	case item.action == "resume":
		primary = "恢复"
	case item.confirm != "":
		primary = "确认"
	case item.action != "":
		primary = "执行"
	}
	edit, save, detail := "", "", ""
	if p.tab == rolesTab {
		if item.action != "" {
			primary = "派发"
		}
		if !p.locked {
			edit = "m 配置"
			if p.staged {
				save = "s 保存"
			}
		}
	}
	if primary != "详情" && item.detail != "" {
		detail = "d 详情"
	}
	if width < 29 {
		return shortcuts(width, edit, save, enter+primary, exit, "←→")
	}
	if width < 54 {
		return shortcuts(width, enter+primary, edit, save, exit, detail, "←→", "↑↓")
	}
	return pair(shortcuts(width-tui.VisibleWidth(exit)-2, enter+primary, edit, save, detail, "←→ 切页", "↑↓ 选择"), exit, width)
}

func (p *controlPanel) contextLine() string {
	if p.warning != "" {
		return p.ink("warning", cleanLine(p.warning))
	}
	switch {
	case p.section != "":
		return p.quiet(cleanLine(p.current))
	case p.tab == actionsTab:
		return cleanLine(p.current)
	case p.tab == tasksTab && p.goal != "":
		return p.quiet("目标  ") + cleanLine(p.goal)
	case p.tab == rolesTab:
		if p.locked {
			return p.ink("warning", "请先核对上次执行结果，角色设置暂时只读")
		}
		if p.roleMessage != "" {
			return p.quiet(cleanLine(p.roleMessage))
		}
	}
	return ""
}

func (p *controlPanel) row(item panelItem, width int, selected bool) string {
	cursor := "  "
	if selected {
		cursor = p.emphasis("› ")
	}
	label, value, meta := cleanLine(item.label), cleanLine(item.value), cleanLine(item.meta)
	if item.staged {
		label += " *"
	}
	main := func(s string) string {
		if selected {
			return p.emphasis(s)
		}
		return s
	}
	w := width - 2
	switch {
	case p.section != "":
		return cursor + pair(main(label), p.quiet(meta), w)
	case p.tab == actionsTab:
		if w >= 51 {
			return cursor + cell(main(label), 16) + p.quiet(cleanLine(item.hint))
		}
		return cursor + main(label)
	case p.tab == rolesTab:
		if w < 46 && tui.VisibleWidth(value)+tui.VisibleWidth(meta)+12 > w {
			if _, short, ok := strings.Cut(value, "/"); ok {
				value = short
			}
		}
		if w < 28 {
			return cursor + pair(main(label), meta, w)
		}
		return cursor + cell(main(label), 11) + pair(value, p.quiet(meta), w-11)
	case p.tab == tasksTab:
		if w < 37 {
			label = strings.SplitN(label, " ", 2)[0] + "  "
		} else {
			label = cell(label, 13)
		}
		return cursor + pair(p.quiet(label)+main(value), meta, w)
	case p.tab == projectTab || p.tab == skillsTab:
		return cursor + pair(main(label), p.quiet(meta), w)
	case p.tab == resumeTab:
		if w < 45 {
			label = ""
		} else {
			label = cell(label, 14)
		}
		return cursor + pair(p.quiet(label)+main(value), meta, w)
	}
	return cursor + main(label)
}

func (p *controlPanel) hint(width int, item panelItem) string {
	if p.section != "" {
		return item.hint
	}
	switch p.tab {
	case actionsTab:
		if width < 53 {
			return item.hint
		}
	case tasksTab:
		if width < 39 {
			return roleLabels[item.role] + "  " + item.hint
		}
		if item.hint != "" {
			return "验收  " + item.hint
		}
	case rolesTab:
		if width < 48 {
			return item.value
		}
		return "模型来源  " + item.hint
	case projectTab, skillsTab:
		return item.hint
	case resumeTab:
		return "编号  " + item.hint
	}
	return ""
}

func (p *controlPanel) bodyHeight(width int) int {
	// Reserve space for a caption, the role column labels and selection hints.
	actions := len(p.tabs[actionsTab])
	if p.current != "" || p.warning != "" {
		actions++
	}
	if width < 53 {
		actions++
	}
	tasks := len(p.tabs[tasksTab]) + 1
	if p.goal != "" {
		tasks++
	}
	roles := len(p.tabs[rolesTab]) + 2
	if p.roleMessage != "" || p.locked {
		roles++
	}
	return min(11, max(3, actions, tasks, roles, len(p.tabs[projectTab])+1, len(p.tabs[skillsTab])+1, len(p.tabs[resumeTab])+1))
}

func (p *controlPanel) Render(width int) []string {
	if width < 1 {
		return nil
	}
	height := p.height()
	if height == 0 {
		height = 24
	}
	maxRows := min(21, max(1, height-2))
	p.tooSmall = maxRows < 7 || width < 22
	if p.tooSmall {
		return []string{cell("Esc 返回 · 请放大终端", width)}
	}
	w := width - 4
	var lines []string
	line := func(s string) { lines = append(lines, p.quiet("│ ")+cell(s, w)+p.quiet(" │")) }
	rule := func(l, r string) { lines = append(lines, p.quiet(l+strings.Repeat("─", width-2)+r)) }
	rule("╭", "╮")
	line(p.heading(w))
	line(p.nav(w))
	if maxRows >= 9 {
		rule("├", "┤")
	}
	// Keep tabs and navigation at a fixed height when switching between lists.
	separator := maxRows >= 11
	footerRows := 2
	if separator {
		footerRows++
	}
	if p.section == "" && p.detail == "" {
		maxRows = min(maxRows, len(lines)+p.bodyHeight(w)+footerRows)
	}
	remaining := func() int { return maxRows - len(lines) - footerRows }
	items := p.tabs[p.tab]
	idx := p.selected[p.tab]
	if p.detail != "" {
		var text []string
		for _, part := range strings.Split(p.detail, "\n") {
			if part == "" {
				text = append(text, "")
				continue
			}
			text = append(text, tui.WrapTextWithAnsi(cleanLine(part), w)...)
		}
		space := remaining()
		p.limit = max(0, len(text)-space)
		p.scroll = min(p.scroll, p.limit)
		for _, row := range text[p.scroll:min(p.scroll+space, len(text))] {
			line(row)
		}
	} else {
		if msg := p.contextLine(); msg != "" && remaining() >= 3 {
			line(msg)
		}
		if len(items) == 0 {
			for _, s := range tui.WrapTextWithAnsi(cleanLine(p.empty[p.tab]), w) {
				if remaining() <= 0 {
					break
				}
				line(p.quiet(s))
			}
		} else {
			if p.tab == rolesTab && w >= 30 && remaining() >= 5 {
				line(p.quiet("  " + cell("角色", 11) + pair("模型", "推理策略", w-13)))
			}
			hint := p.hint(w, items[idx])
			space := remaining()
			if hint != "" && space >= 3 {
				space--
			} else {
				hint = ""
			}
			start := max(0, min(idx-space/2, len(items)-space))
			end := min(start+space, len(items))
			for i := start; i < end; i++ {
				line(p.row(items[i], w, i == idx))
			}
			if hint != "" {
				if p.section == "" {
					for remaining() > 1 {
						line("")
					}
				}
				where := ""
				if end-start < len(items) {
					where = fmt.Sprintf("%d/%d", idx+1, len(items))
				}
				line(p.quiet(pair(cleanLine(hint), where, w)))
			}
		}
	}
	if p.section == "" && p.detail == "" {
		for remaining() > 0 {
			line("")
		}
	}
	if separator {
		rule("├", "┤")
	}
	line(p.quiet(p.keys(w)))
	rule("╰", "╯")
	return lines
}
