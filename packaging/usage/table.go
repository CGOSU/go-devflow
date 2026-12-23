package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Use a consistent cents column without making a sub-cent charge look free.
// --details retains the four-decimal readings from the log.
func displayCost(r row) string {
	if r.Cost > 0 && r.Cost < 0.01 {
		return "<$0.01"
	}
	if r.Cost >= 0.01 && r.Cost < 1 {
		return fmt.Sprintf("$%.2f", r.Cost)
	}
	return costLabel(r)
}

// Lift a shared provider into the heading. For projects only shorten paths
// when the leaf name identifies one project in this result.
func groupLabels(s summary) (string, []string) {
	title := groupNames[s.GroupBy]
	names := make([]string, len(s.Rows))
	for i, r := range s.Rows {
		names[i] = cleanLabel(r.Name)
	}
	switch s.GroupBy {
	case "model":
		provider, _, ok := strings.Cut(names[0], "/")
		if !ok || provider == "" {
			break
		}
		prefix := provider + "/"
		for _, name := range names {
			if !strings.HasPrefix(name, prefix) || name == prefix {
				return title, names
			}
		}
		title += "  /  " + provider
		for i := range names {
			names[i] = strings.TrimPrefix(names[i], prefix)
		}
	case "project":
		count := map[string]int{}
		for _, name := range names {
			count[filepath.Base(name)]++
		}
		for i, name := range names {
			if leaf := filepath.Base(name); count[leaf] == 1 && leaf != "." {
				names[i] = leaf
			}
		}
	}
	return title, names
}

func (p *report) breakdown(s summary) {
	title, names := groupLabels(s)
	// Stable column order. Reserve three spaces between numbers before
	// considering less important columns such as the per-group call count.
	rows := [][5]string{{title, "调用", "Token", "命中率", "费用"}}
	for i, r := range s.Rows {
		rows = append(rows, [5]string{names[i], formatNumber(int64(r.Calls)), formatNumber(r.Tokens), hitRate(r), displayCost(r)})
	}
	var widths [5]int
	for _, row := range rows {
		for i, v := range row {
			widths[i] = max(widths[i], labelWidth(v))
		}
	}
	for _, keys := range [][]int{{0, 1, 2, 3, 4}, {0, 2, 3, 4}, {0, 2, 4}} {
		free := p.width
		for _, k := range keys {
			free -= widths[k]
		}
		if free < 3*(len(keys)-1) {
			continue
		}
		gap := min(7, free/(len(keys)-1))
		for i, row := range rows {
			line := row[0] + spaces(widths[0]-labelWidth(row[0])+free-gap*(len(keys)-1))
			for _, k := range keys[1:] {
				line += spaces(gap+widths[k]-labelWidth(row[k])) + row[k]
			}
			if i == 0 {
				p.line(p.ink(bold, line))
				p.line(p.ink(subtle, strings.Repeat("─", p.width)))
			} else {
				p.line(line)
			}
		}
		return
	}
	// No table fits. Give each name a line and preserve both key amounts.
	p.fields(bold, title)
	for i, r := range s.Rows {
		p.line("")
		p.fields("", names[i])
		n, cost := formatNumber(r.Tokens), displayCost(r)
		if labelWidth(n)+labelWidth(cost)+8 > p.width {
			p.readings([]reading{{"Token", n}, {"费用", cost}}, true)
		} else {
			p.readings([]reading{{n + " Token", cost}}, true)
		}
	}
}

func priceDetail(amount float64, known bool) string {
	if !known {
		return "未知"
	}
	if amount < 0 {
		return fmt.Sprintf("-$%.4f", -amount)
	}
	return fmt.Sprintf("$%.4f", amount)
}

func (p *report) details(s summary) {
	t := s.Total
	p.line("")
	p.fields(bold, "用量明细")
	p.readings([]reading{
		{"普通输入", formatNumber(t.Input)}, {"输出", formatNumber(t.Output)},
		{"缓存读取", formatNumber(t.CacheRead)}, {"缓存写入", formatNumber(t.CacheWrite)},
		{"模型等待", duration(t.ModelWaitSeconds)}, {"会话跨度", duration(t.SessionSpanSeconds)},
		{"平均速度", formatTPS(t.AvgTPS) + " tok/s"}, {"缓存预估节省", savingsCost(t)},
	}, false)
	p.fields(subtle, "缓存读取 / 总输入", formatNumber(t.CacheRead)+" / "+formatNumber(inputTotal(t)), priceCoverage(t))
	p.line("")
	p.fields(bold, "精简估算 (Token)")
	l := levels(t)
	p.fields("", "L1 "+l[0], "L2 "+l[1], "L3 "+l[2])
	p.fields(subtle, runNote(t))
	for _, r := range s.Rows {
		p.line("")
		p.fields(bold, cleanLabel(r.Name))
		wait := reading{"执行时间", duration(r.ActiveSeconds)}
		if s.GroupBy == "model" {
			wait = reading{"模型等待", duration(r.ModelWaitSeconds)}
		}
		p.readings([]reading{
			{"调用", formatNumber(int64(r.Calls))}, {"命中率", hitRate(r)},
			{"普通输入", formatNumber(r.Input)}, {"输出", formatNumber(r.Output)},
			{"缓存读取", formatNumber(r.CacheRead)}, {"缓存写入", formatNumber(r.CacheWrite)},
			wait, {"平均速度", formatTPS(r.AvgTPS) + " tok/s"},
			{"费用", priceDetail(r.Cost, r.UnpricedCalls == 0 || r.UnpricedCalls < r.Calls)},
			{"缓存预估节省", priceDetail(r.CacheSavings, r.CacheCalls == 0 || r.PricedCacheCalls > 0)},
		}, false)
		p.fields(subtle, priceCoverage(r))
	}
	p.line("")
	p.ends("费用以服务商账单为准", version, subtle)
}
