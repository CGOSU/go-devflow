package main

import (
	"fmt"
	"strings"
)

// Add columns in order of usefulness, measuring the actual data first.
// Very narrow windows get a separate line for the key instead of a clipped table.
type column struct {
	label  string
	width  int
	values []string
}

func makeColumn(s summary, label string, value func(row) string) column {
	c := column{label: label, width: labelWidth(label)}
	for _, r := range s.Rows {
		v := value(r)
		c.values = append(c.values, v)
		c.width = max(c.width, labelWidth(v))
	}
	return c
}

func timeColumn(group string) (string, func(row) string) {
	if group == "model" {
		return "模型等待", func(r row) string { return duration(r.ModelWaitSeconds) }
	}
	return "执行时间", func(r row) string { return duration(r.ActiveSeconds) }
}

func (p *report) breakdown(s summary, details bool) {
	title := groupNames[s.GroupBy]
	names := makeColumn(s, title, func(r row) string { return cleanLabel(r.Name) })
	tokens := makeColumn(s, "Token", func(r row) string { return formatNumber(r.Tokens) })
	cost := makeColumn(s, "费用", costLabel)
	timeLabel, elapsed := timeColumn(s.GroupBy)
	if p.width < min(16, names.width)+tokens.width+cost.width+6 {
		p.fields(subtle, title+"明细")
		for i, r := range s.Rows {
			if details {
				p.fields(bold, names.values[i])
			} else {
				p.line(p.ink(bold, shorten(names.values[i], p.width)))
			}
			p.fields("", tokens.values[i]+" Token", cost.values[i])
			p.fields(subtle, "命中 "+hitRate(r), fmt.Sprintf("%d 次调用", r.Calls))
			if details {
				p.detail(r, timeLabel+" "+elapsed(r), formatTPS(r.AvgTPS)+" tok/s")
			}
		}
		return
	}
	rate := makeColumn(s, "命中率", hitRate)
	calls := makeColumn(s, "调用", func(r row) string { return formatNumber(int64(r.Calls)) })
	pace := makeColumn(s, "tok/s", func(r row) string { return formatTPS(r.AvgTPS) })
	wait := makeColumn(s, timeLabel, elapsed)
	room := p.width - tokens.width - cost.width - 4
	for _, c := range []*column{&rate, &calls, &pace, &wait} {
		if room-c.width-2 >= min(28, names.width) {
			room -= c.width + 2
		} else {
			c.width = 0
		}
	}
	names.width = min(names.width, room)
	// Bars share one scale, based on the filtered total rather than the
	// largest row. Always retain the numeric token count for small groups.
	bar := 0
	if room-names.width >= 11 {
		bar = min(16, room-names.width-2)
	}
	names.width = room
	if bar > 0 {
		names.width -= bar + 2
	}
	for i := -1; i < len(s.Rows); i++ {
		name := title
		if i >= 0 {
			name = shorten(names.values[i], names.width)
		}
		line := name + spaces(names.width-labelWidth(name))
		for _, c := range []*column{&calls, &tokens, &rate, &pace, &wait, &cost} {
			if c.width == 0 {
				continue
			}
			v := c.label
			if i >= 0 {
				v = c.values[i]
			}
			w := labelWidth(v)
			if i >= 0 && c == &cost {
				v = p.ink(bold, v)
			}
			line += spaces(2+c.width-w) + v
			if c == &tokens && bar > 0 {
				line += "  "
				if i < 0 {
					line += "用量占比" + spaces(bar-8)
				} else {
					share := float64(s.Rows[i].Tokens) / float64(max(int64(1), s.Total.Tokens))
					n := max(0, min(bar, int(float64(bar)*share+.5)))
					line += p.ink(accent, strings.Repeat("━", n)) + p.ink(subtle, strings.Repeat("╌", bar-n))
				}
			}
		}
		if i < 0 {
			p.line(p.ink(subtle, line))
			continue
		}
		p.line(line)
		if details {
			if name != names.values[i] {
				p.fields(subtle, names.values[i])
			}
			var extra []string
			for _, c := range []*column{&calls, &rate, &pace, &wait} {
				if c.width == 0 {
					extra = append(extra, c.label+" "+c.values[i])
				}
			}
			p.detail(s.Rows[i], extra...)
		}
	}
}

func (p *report) detail(r row, extra ...string) {
	if len(extra) > 0 {
		extra[0] = "  " + extra[0]
		p.fields(subtle, extra...)
	}
	p.fields(subtle, "  输入 "+formatNumber(r.Input), "输出 "+formatNumber(r.Output), "缓存读 "+formatNumber(r.CacheRead), "缓存写 "+formatNumber(r.CacheWrite))
	cost, saved := costLabel(r), savingsCost(r)
	if cost != "未知" {
		cost = fmt.Sprintf("$%.4f", r.Cost)
	}
	if saved != "未知" {
		saved = fmt.Sprintf("$%.4f", r.CacheSavings)
	}
	p.fields(subtle, "  费用 "+cost, "预估节省 "+saved, priceCoverage(r))
}
