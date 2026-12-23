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

func dateLabel(s summary) string {
	switch {
	case s.Start == "":
		return "全部日期"
	case s.Start == s.End:
		return s.Start
	default:
		return s.Start + " → " + s.End
	}
}

func costSourceLabel(source string) string {
	switch source {
	case "provider":
		return "Provider 上报"
	case "mixed":
		return "混合来源"
	case "estimated":
		return "估算"
	default:
		return "来源未知"
	}
}

func costLabel(r row) string {
	if r.UnpricedCalls > 0 && r.UnpricedCalls == r.Calls {
		return "未知"
	}
	return fmt.Sprintf("$%.4f", r.Cost)
}

func cacheSavingsLabel(r row) string {
	if r.CacheCalls > 0 && r.PricedCacheCalls == 0 {
		return "未知（缺少基准价）"
	}
	price := fmt.Sprintf("$%.4f", math.Abs(r.CacheSavings))
	if r.CacheSavings < 0 {
		price = "-" + price
	}
	if r.PricedCacheCalls < r.CacheCalls {
		return fmt.Sprintf("%s（仅 %d/%d 次可估算）", price, r.PricedCacheCalls, r.CacheCalls)
	}
	return price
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
		return "--"
	}
	return fmt.Sprintf("%.1f", tps)
}

func formatDuration(seconds float64) string {
	n := int64(math.Round(seconds))
	if n >= 3600 {
		return fmt.Sprintf("%dh %dm", n/3600, n%3600/60)
	}
	if n >= 60 {
		return fmt.Sprintf("%dm %ds", n/60, n%60)
	}
	return fmt.Sprintf("%ds", n)
}

func savingsLabel(r row) string {
	l2, l3 := "--", "--"
	if r.MeasuredRuns > 0 {
		l2, l3 = formatNumber(r.L2Saved), formatNumber(r.L3Saved)
	}
	return fmt.Sprintf("L1 %s   L2 %s   L3 %s", formatNumber(r.L1Saved), l2, l3)
}

// Session labels can contain terminal escape codes, newlines and tabs.
func cleanLabel(label string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, label)
}

func labelWidth(label string) int {
	width := 0
	for _, r := range label {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) || (r >= 0xff01 && r <= 0xff60) {
			width++
		}
		width++
	}
	return width
}

func formatReport(s summary) string {
	stat, err := os.Stdout.Stat()
	color := err == nil && stat.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	paint := func(code, text string) string {
		if !color {
			return text
		}
		return "\x1b[" + code + "m" + text + "\x1b[0m"
	}
	var out strings.Builder
	fmt.Fprintln(&out, paint("1;36", "Pi usage · "+dateLabel(s)+" · "+version))
	if t, err := time.Parse(time.RFC3339, s.UpdatedAt); err == nil {
		fmt.Fprintln(&out, "Cache updated:", t.Local().Format("2006-01-02 15:04"))
	}
	total := s.Total
	fmt.Fprintf(&out, "\n会话 %d   总 Token %s   费用 %s（%s）\n",
		total.Sessions, formatNumber(total.Tokens), costLabel(total), costSourceLabel(total.CostSource))
	if total.UnpricedCalls > 0 {
		fmt.Fprintf(&out, "费用未计入 %d 次缺少价格的调用。\n", total.UnpricedCalls)
	}
	fmt.Fprintf(&out, "缓存命中率 %.1f%%（%s / %s）   缓存预估节省 %s\n",
		100*total.CacheHitRate, formatNumber(total.CacheRead),
		formatNumber(total.Input+total.CacheRead+total.CacheWrite), cacheSavingsLabel(total))
	fmt.Fprintf(&out, "精简预估节省 Token   %s（%d 次运行有分级统计）\n", savingsLabel(total), total.MeasuredRuns)
	fmt.Fprintf(&out, "活跃时间 %s   模型等待 %s   会话跨度 %s\n\n",
		formatDuration(total.ActiveSeconds), formatDuration(total.ModelWaitSeconds), formatDuration(total.SessionSpanSeconds))
	if len(s.Rows) == 0 {
		return out.String() + "暂无用量记录，可用 pi-usage --update 刷新。"
	}

	group := groupNames[s.GroupBy].en
	table := [][]string{{group, "Calls", "Input", "Output", "Cache R", "Cache W", "Total", "Cache %", "Cost", "Avg TPS"}}
	widths := make([]int, len(table[0]))
	var maxTokens int64
	for i := 0; i <= len(s.Rows); i++ {
		r := total
		name := "Total"
		if i < len(s.Rows) {
			r = s.Rows[i]
			name = cleanLabel(r.Name)
			maxTokens = max(maxTokens, r.Tokens)
		}
		table = append(table, []string{name, strconv.Itoa(r.Calls), formatNumber(r.Input), formatNumber(r.Output),
			formatNumber(r.CacheRead), formatNumber(r.CacheWrite), formatNumber(r.Tokens),
			fmt.Sprintf("%.1f%%", r.CacheHitRate*100), costLabel(r), formatTPS(r.AvgTPS)})
	}
	for _, cells := range table {
		for i, value := range cells {
			widths[i] = max(widths[i], labelWidth(value))
		}
	}
	for i, cells := range table {
		for j, value := range cells {
			space := strings.Repeat(" ", widths[j]-labelWidth(value))
			if j == 0 {
				cells[j] = value + space
			} else {
				cells[j] = space + value
			}
		}
		line := strings.Join(cells, "  ")
		switch i {
		case 0:
			line = paint("1;36", line)
		case len(table) - 1:
			line = paint("1;33", line)
		}
		fmt.Fprintln(&out, line)
	}
	durationLabel := "活跃时间"
	if s.GroupBy == "model" {
		durationLabel = "模型等待"
	}
	fmt.Fprintf(&out, "\n%s  ·  Token 分布 / 缓存预估节省 / %s\n", group, durationLabel)
	for i, r := range s.Rows {
		size := 0
		if r.Tokens > 0 {
			size = max(1, int(math.Round(18*float64(r.Tokens)/float64(maxTokens))))
		}
		bar := strings.Repeat("█", size) + strings.Repeat(" ", 18-size)
		seconds := r.ActiveSeconds
		if s.GroupBy == "model" {
			seconds = r.ModelWaitSeconds
		}
		fmt.Fprintf(&out, "%s  %s  %s   %s\n", table[i+1][0], paint("34", bar), cacheSavingsLabel(r), formatDuration(seconds))
	}
	return out.String() + "\n费用未经账单核对。缓存命中率按读取量占全部输入（含缓存读写）的比例计算。"
}
