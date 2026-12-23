package main

import (
	"encoding/xml"
	"fmt"
	"strings"
	"time"
)

func compactNumber(n int64) string {
	switch {
	case n >= 100_000_000:
		return fmt.Sprintf("%.2f亿", float64(n)/100_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.2f万", float64(n)/10_000)
	default:
		return formatNumber(n)
	}
}

func billCost(r row) string {
	if r.UnpricedCalls > 0 && r.UnpricedCalls == r.Calls {
		return "未知"
	}
	if r.Cost > 0 && r.Cost < 1 {
		return fmt.Sprintf("US$%.4f", r.Cost)
	}
	return fmt.Sprintf("US$%.2f", r.Cost)
}

func billSVG(s summary, generatedAt time.Time) string {
	total := s.Total
	title, date := "AI 用量对账单", strings.ReplaceAll(dateLabel(s), " → ", " 至 ")
	if day, err := time.Parse(time.DateOnly, date); err == nil {
		title, date = "每日 AI 对账单", day.Format("2006年1月2日")
	}
	costTitle, source := "API 总费用", costSourceLabel(total.CostSource)
	if total.UnpricedCalls > 0 {
		costTitle = "已知 API 费用"
		source += fmt.Sprintf(" · 缺少 %d 次调用的费用", total.UnpricedCalls)
	}
	group := groupNames[s.GroupBy].zh
	stats := [][2]string{
		{"会话数 / 调用次数", fmt.Sprintf("%d / %d", total.Sessions, total.Calls)},
		{"总 Token 数", formatNumber(total.Tokens)},
		{"输入 / 输出", formatNumber(total.Input) + " / " + formatNumber(total.Output)},
		{"缓存读取 / 写入", formatNumber(total.CacheRead) + " / " + formatNumber(total.CacheWrite)},
		{"缓存命中率", fmt.Sprintf("%.1f%%", total.CacheHitRate*100)},
		{"缓存预估节省", cacheSavingsLabel(total)},
		{"精简预估节省 Token", savingsLabel(total)},
		{"活跃 / 模型等待 / 会话跨度", formatDuration(total.ActiveSeconds) + " / " + formatDuration(total.ModelWaitSeconds) + " / " + formatDuration(total.SessionSpanSeconds)},
	}
	const rowHeight = 86
	statsY := 370 + max(1, len(s.Rows))*rowHeight
	height := statsY + 40*len(stats) + 102
	var out strings.Builder
	fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" width="820" height="%d" viewBox="0 0 820 %d">`, height, height)
	out.WriteString(`
<rect width="100%" height="100%" fill="#f8f5ef"/>
<rect width="820" height="9" fill="#106858"/>
<style>
text { font: 19px -apple-system, "PingFang SC", sans-serif; fill:#242c2b }
.title { font-size:34px; font-weight:750 }
.amount { font-size:60px; font-weight:800; fill:#106858 }
.detail { font-size:17px; fill:#5a6965 }
.strong { font-size:21px; font-weight:650 }
.number { font-variant-numeric:tabular-nums; font-weight:550; white-space:pre }
</style>`)
	// The label may come directly from a session. Only static class names
	// and numeric coordinates are used as attributes.
	text := func(x, y int, class, value string) {
		anchor := "start"
		if x == 770 {
			anchor = "end"
		} else if x == 410 {
			anchor = "middle"
		}
		fmt.Fprintf(&out, "\n"+`<text x="%d" y="%d" class="%s" text-anchor="%s">`, x, y, class, anchor)
		xml.EscapeText(&out, []byte(value))
		out.WriteString("</text>")
	}
	rule := func(y int) {
		fmt.Fprintf(&out, "\n"+`<path d="M50 %d H770" stroke="#95a29b" stroke-dasharray="7 6"/>`, y)
	}
	text(50, 77, "title", title)
	text(770, 77, "strong", date)
	rule(110)
	text(410, 151, "detail", costTitle)
	text(410, 218, "amount", billCost(total))
	text(410, 255, "detail", source+" · 未经账单核对")
	rule(287)
	text(50, 324, "detail", group)
	text(770, 324, "detail", "费用")
	if len(s.Rows) == 0 {
		text(50, 380, "detail", "暂无"+group+"用量记录")
	}
	for i, r := range s.Rows {
		y := 368 + i*rowHeight
		name := cleanLabel(r.Name)
		if labelWidth(name) > 42 {
			out.WriteString("<g><title>")
			xml.EscapeText(&out, []byte(name))
			out.WriteString("</title>")
			runes := []rune(name)
			name = string(runes[:8]) + "…" + string(runes[len(runes)-12:])
			text(50, y, "strong", name)
			out.WriteString("</g>")
		} else {
			text(50, y, "strong", name)
		}
		text(770, y, "number", billCost(r))
		text(50, y+31, "detail", fmt.Sprintf("总 Token %s   ·   %d 次调用   ·   %s TPS", compactNumber(r.Tokens), r.Calls, formatTPS(r.AvgTPS)))
		text(770, y+31, "detail", fmt.Sprintf("缓存命中率 %.1f%%", 100*r.CacheHitRate))
	}
	rule(statsY - 38)
	for i, pair := range stats {
		y := statsY + 40*i
		text(50, y, "body", pair[0])
		text(770, y, "number", pair[1])
	}
	rule(height - 86)
	text(50, height-36, "detail", "DevFlow  /  pi-usage "+version)
	text(770, height-36, "detail", "出单时间  "+generatedAt.Format("2006-01-02 15:04"))
	out.WriteString("\n</svg>\n")
	return out.String()
}
