package main

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func selectionLabel(f options) string {
	var parts []string
	for _, v := range []string{f.Project, f.Workflow, f.Model} {
		if v != "" {
			parts = append(parts, cleanLabel(v))
		}
	}
	return strings.Join(parts, "  /  ")
}

func dateLabel(s summary) string {
	switch {
	case s.Start == "":
		return "全部日期"
	case s.Start == s.End:
		return s.Start
	default:
		return s.Start + " 至 " + s.End
	}
}

func costTitle(r row) string {
	switch r.CostSource {
	case "estimated":
		return "预估费用"
	case "provider":
		return "服务商费用"
	case "mixed":
		return "费用（混合）"
	default:
		return "费用"
	}
}

func money(n float64) string {
	digits := 2
	if n != 0 && math.Abs(n) < 1 {
		digits = 4
	}
	sign := ""
	if n < 0 {
		sign = "-"
	}
	whole, frac, _ := strings.Cut(strconv.FormatFloat(math.Abs(n), 'f', digits, 64), ".")
	if v, err := strconv.ParseInt(whole, 10, 64); err == nil {
		whole = formatNumber(v)
	}
	return sign + "$" + whole + "." + frac
}

func costLabel(r row) string {
	if r.UnpricedCalls > 0 && r.UnpricedCalls == r.Calls {
		return "未知"
	}
	return money(r.Cost)
}

func savingsCost(r row) string {
	if r.CacheCalls > 0 && r.PricedCacheCalls == 0 {
		return "未知"
	}
	return money(r.CacheSavings)
}

func priceCoverage(r row) string {
	if r.CacheCalls > 0 && r.PricedCacheCalls == 0 {
		return "缺少基准价"
	}
	if r.PricedCacheCalls < r.CacheCalls {
		return fmt.Sprintf("%d / %d 次有基准价", r.PricedCacheCalls, r.CacheCalls)
	}
	return ""
}

func formatNumber(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func formatTPS(tps float64) string {
	if tps <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f", tps)
}

func duration(seconds float64) string {
	n := int64(math.Round(seconds))
	if seconds > 0 && seconds < 1 {
		return "<1s"
	}
	if n >= 3600 {
		return fmt.Sprintf("%dh %02dm %02ds", n/3600, n/60%60, n%60)
	}
	if n >= 60 {
		return fmt.Sprintf("%dm %02ds", n/60, n%60)
	}
	return fmt.Sprintf("%ds", n)
}

func inputTotal(r row) int64 { return r.Input + r.CacheRead + r.CacheWrite }

func hitRate(r row) string {
	if inputTotal(r) == 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f%%", 100*r.CacheHitRate)
}

func levels(r row) [3]string {
	values := [3]string{formatNumber(r.L1Saved), "—", "—"}
	if r.MeasuredRuns > 0 || r.PendingRuns > 0 {
		values[1], values[2] = formatNumber(r.L2Saved), formatNumber(r.L3Saved)
	}
	return values
}

func runNote(r row) string {
	if r.PendingRuns > 0 {
		return fmt.Sprintf("%d 轮已结算，%d 轮未结算", r.MeasuredRuns, r.PendingRuns)
	}
	if r.MeasuredRuns == 0 {
		return "旧日志仅记录 L1"
	}
	return fmt.Sprintf("%d 轮有分级记录", r.MeasuredRuns)
}

// Treat terminal escapes and direction overrides from session metadata as data.
func cleanLabel(label string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, label)
}

func cellWidth(r rune) int {
	switch {
	case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
		return 0
	case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul),
		r >= 0x3000 && r <= 0x303f, r >= 0xff01 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1faff:
		return 2
	}
	return 1
}

func labelWidth(s string) int {
	w := 0
	for _, r := range s {
		w += cellWidth(r)
	}
	return w
}

// Keep both ends so paths and model variants remain distinguishable.
func shorten(s string, width int) string {
	if labelWidth(s) <= width {
		return s
	}
	if width <= 1 {
		return "…"
	}
	runes := []rune(s)
	i, j := 0, len(runes)
	left, right := (width-1)*2/5, width-1
	for i < j && cellWidth(runes[i]) <= left {
		w := cellWidth(runes[i])
		left -= w
		right -= w
		i++
	}
	for j > i && cellWidth(runes[j-1]) <= right {
		j--
		right -= cellWidth(runes[j])
	}
	return string(runes[:i]) + "…" + string(runes[j:])
}

func useColor(out *os.File) bool {
	if out == nil || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	stat, err := out.Stat()
	return err == nil && stat.Mode()&os.ModeCharDevice != 0
}

type report struct {
	lines []string
	width int
	color bool
}

const (
	bold   = "1"
	accent = "1;36"
	subtle = "90"
)

func (p *report) ink(code, s string) string {
	if !p.color || code == "" || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p *report) line(s string) { p.lines = append(p.lines, s) }
func spaces(n int) string       { return strings.Repeat(" ", max(0, n)) }

func (p *report) ends(left, right, style string) {
	if right == "" {
		p.fields(style, left)
		return
	}
	if labelWidth(left)+labelWidth(right)+2 <= p.width {
		p.line(p.ink(style, left) + spaces(p.width-labelWidth(left)-labelWidth(right)) + p.ink(subtle, right))
		return
	}
	p.fields(style, left)
	p.fields(subtle, right)
}

// Break at field boundaries before splitting a long field.
func (p *report) fields(style string, parts ...string) {
	var line string
	for _, part := range parts {
		if part == "" {
			continue
		}
		if line != "" && labelWidth(line)+3+labelWidth(part) > p.width {
			p.line(p.ink(style, line))
			line = ""
		}
		if line != "" {
			line += "   "
		}
		// Split very long fields rather than truncating a measurement.
		if remaining := labelWidth(part); remaining > p.width {
			w := 0
			for _, r := range part {
				// Keep a useful suffix together instead of stranding one
				// or two characters on the final line of a long identifier.
				if w > 0 && (w+cellWidth(r) > p.width || (remaining > p.width && remaining-w <= p.width/2)) {
					p.line(p.ink(style, line))
					line = ""
					remaining -= w
					w = 0
				}
				line += string(r)
				w += cellWidth(r)
			}
		} else {
			line += part
		}
	}
	if line != "" {
		p.line(p.ink(style, line))
	}
}

// Keep values next to their labels. A pair is never split across columns,
// and a narrow terminal sees the same readings in the same order.
type reading struct {
	label, value string
}

func (p *report) readings(items []reading, highlight bool) {
	gutter := 9
	if p.width < 60 {
		gutter = 6
	}
	col := (p.width - gutter) / 2
	two := len(items)%2 == 0
	for _, item := range items {
		if labelWidth(item.label)+3+labelWidth(item.value) > col {
			two = false
		}
	}
	if !two {
		col = p.width
	}
	cell := func(r reading) string {
		style := ""
		if highlight {
			style = bold
			if strings.Contains(r.label, "费用") {
				style = accent
			}
		}
		return r.label + spaces(col-labelWidth(r.label)-labelWidth(r.value)) + p.ink(style, r.value)
	}
	for i := 0; i < len(items); i++ {
		if two {
			p.line(cell(items[i]) + spaces(p.width-2*col) + cell(items[i+1]))
			i++
		} else if labelWidth(items[i].label)+2+labelWidth(items[i].value) <= col {
			p.line(cell(items[i]))
		} else {
			p.fields(subtle, items[i].label)
			p.fields(bold, items[i].value)
		}
	}
}

func (p *report) header(s summary) {
	title := s.selection
	if title == "" {
		title = "pi-usage"
	}
	if labelWidth(title) > p.width {
		for _, v := range strings.Split(title, "  /  ") {
			p.fields(bold, v)
		}
		p.fields(subtle, dateLabel(s))
	} else {
		p.ends(title, dateLabel(s), bold)
	}
	updated := ""
	if t, err := time.Parse(time.RFC3339, s.UpdatedAt); err == nil {
		updated = t.Local().Format("01-02 15:04") + " 更新"
	}
	counts := fmt.Sprintf("%d 个会话   %s 次调用", s.Total.Sessions, formatNumber(int64(s.Total.Calls)))
	p.ends(counts, updated, subtle)
	p.line("")
}

func formatReport(s summary, columns int, color, details bool) string {
	// Bound the reading distance even when stdout spans an entire desktop.
	p := report{width: min(74, max(1, columns-2)), color: color}
	p.header(s)
	r := s.Total
	if len(s.Rows) == 0 {
		p.fields("", "暂无用量记录", "用 pi-usage --update 刷新")
	} else {
		elapsed := "执行时间"
		if r.MeasuredRuns == 0 || r.PendingRuns > 0 {
			elapsed = "估算执行时间"
		}
		p.readings([]reading{
			{"总 Token", formatNumber(r.Tokens)}, {costTitle(r), displayCost(r)},
			{"缓存命中率", hitRate(r)}, {elapsed, duration(r.ActiveSeconds)},
		}, true)
		if r.UnpricedCalls > 0 {
			p.fields("", fmt.Sprintf("费用未计入 %d 次缺价调用", r.UnpricedCalls))
		}
		p.line("")
		p.breakdown(s)
		if details {
			p.details(s)
		} else {
			p.line("")
			p.fields(subtle, "--details 查看用量明细")
		}
	}
	if columns >= 2 {
		for i, line := range p.lines {
			if line != "" {
				p.lines[i] = " " + line
			}
		}
	}
	return strings.Join(p.lines, "\n")
}
