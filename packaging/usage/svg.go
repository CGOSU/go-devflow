package main

import (
	"encoding/xml"
	"fmt"
	"strings"
	"time"
)

// Native SVG text stays selectable and the report has no external resources.
// Measure conservatively in terminal cells, preserving long originals in titles.
type bill struct{ strings.Builder }

func (b *bill) text(x, y int, class, value string, limit int) {
	value = cleanLabel(value)
	anchor := "start"
	if strings.HasSuffix(class, " right") {
		anchor = "end"
	}
	visible, fit := value, ""
	// Only names can be elided. Keep all digits of large readings.
	if class == "title" || class == "name" {
		visible = shorten(value, limit)
	} else if labelWidth(value) > limit {
		fit = fmt.Sprintf(` textLength="%d" lengthAdjust="spacingAndGlyphs"`, limit*10)
	}
	if visible != value {
		b.WriteString("<g><title>")
		xml.EscapeText(&b.Builder, []byte(value))
		b.WriteString("</title>")
	}
	fmt.Fprintf(b, "\n"+`<text x="%d" y="%d" class="%s" text-anchor="%s"%s>`, x, y, class, anchor, fit)
	xml.EscapeText(&b.Builder, []byte(visible))
	b.WriteString("</text>")
	if visible != value {
		b.WriteString("</g>")
	}
}

func (b *bill) rule(y int) {
	fmt.Fprintf(b, `<path d="M48 %dH912" stroke="#dce4e2"/>`, y)
}

func (b *bill) bar(x, y, width, height int, ratio float64) {
	fmt.Fprintf(b, `<rect x="%d" y="%d" width="%d" height="%d" fill="#dfeae7"/>`, x, y, width, height)
	if ratio > 0 {
		fmt.Fprintf(b, `<rect x="%d" y="%d" width="%.3f" height="%d" fill="#087961"/>`, x, y, float64(width)*min(1, ratio), height)
	}
}

func billSVG(s summary, generatedAt time.Time) string {
	r := s.Total
	const rowHeight = 76
	bottom := 510 + len(s.Rows)*rowHeight
	height := bottom + 270
	if len(s.Rows) == 0 {
		height = 318
	}
	title := "用量账单"
	if s.selection != "" {
		title = s.selection
	}
	var b bill
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="960" height="%d" viewBox="0 0 960 %d" role="img" aria-labelledby="title">
<title id="title">`, height, height)
	xml.EscapeText(&b.Builder, []byte(title+" · "+dateLabel(s)))
	b.WriteString(`</title>
<rect width="100%" height="100%" fill="#ffffff"/>
<style>
text { font: 18px -apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei",sans-serif; fill:#142b30; font-variant-numeric:tabular-nums; white-space:pre }
.brand { font-size:21px; font-weight:730; fill:#08715d }
.title { font-size:26px; font-weight:650 }
.label { font-size:17px; fill:#506569 }
.small { font-size:16px; fill:#506569 }
.strong, .name { font-weight:620 }
.amount { font-size:58px; font-weight:680; letter-spacing:-1.7px; fill:#006956 }
.metric { font-size:31px; font-weight:620; letter-spacing:-.5px }
.rate { font-size:26px; font-weight:650; fill:#006956 }
.mono { font: 17px "SF Mono",Menlo,Consolas,monospace }
</style>`)
	b.text(48, 48, "brand", "pi-usage", 30)
	b.text(912, 48, "label right", dateLabel(s), 65)
	b.text(48, 98, "title", title, 39)
	b.text(912, 98, "label right", fmt.Sprintf("%d 个会话    %s 次调用", r.Sessions, formatNumber(int64(r.Calls))), 30)
	b.rule(125)
	group := groupNames[s.GroupBy]
	if len(s.Rows) == 0 {
		b.text(48, 192, "title", "暂无"+group+"用量记录", 35)
		b.text(48, 233, "label", "调整筛选范围，或运行 pi-usage --update 刷新。", 60)
		b.text(912, 284, "small right", generatedAt.Format("2006-01-02 15:04"), 32)
		b.WriteString("\n</svg>\n")
		return b.String()
	}
	b.text(48, 168, "label", costTitle(r)+" (USD)", 26)
	amount := costLabel(r)
	amountStyle := "amount"
	if labelWidth(amount) > 10 {
		amountStyle = "metric"
	}
	b.text(48, 229, amountStyle, amount, 17)
	b.text(408, 168, "label", "总 Token", 22)
	b.text(408, 219, "metric", formatNumber(r.Tokens), 14)
	elapsed := "执行时间"
	if r.MeasuredRuns == 0 || r.PendingRuns > 0 {
		elapsed = "估算执行时间"
	}
	b.text(912, 168, "label right", elapsed, 22)
	b.text(912, 219, "metric right", duration(r.ActiveSeconds), 14)
	b.text(48, 304, "rate", hitRate(r), 12)
	b.text(166, 302, "strong", "输入缓存命中率", 18)
	b.text(912, 302, "label right", fmt.Sprintf("读取 %s / %s 输入 Token", formatNumber(r.CacheRead), formatNumber(inputTotal(r))), 54)
	b.bar(48, 322, 864, 12, r.CacheHitRate)
	b.text(48, 368, "label", "普通输入  "+formatNumber(r.Input), 28)
	b.text(370, 368, "label", "缓存写入  "+formatNumber(r.CacheWrite), 28)
	b.text(912, 368, "label right", "输出  "+formatNumber(r.Output), 28)
	b.text(48, 410, "strong", "缓存预估节省   "+savingsCost(r), 38)
	b.text(912, 410, "label right", priceCoverage(r), 39)
	b.text(48, 480, "label", group, 16)
	b.text(595, 480, "label right", "Token", 15)
	b.text(752, 480, "label right", "命中率", 14)
	b.text(912, 480, "label right", "费用", 14)
	b.rule(497)
	for i, v := range s.Rows {
		y := 530 + i*rowHeight
		b.text(48, y, "name", v.Name, 34)
		b.text(48, y+26, "small", fmt.Sprintf("%s 次调用    %s tok/s", formatNumber(int64(v.Calls)), formatTPS(v.AvgTPS)), 36)
		b.text(595, y, "mono right", formatNumber(v.Tokens), 17)
		b.bar(429, y+16, 166, 5, float64(v.Tokens)/float64(max(1, r.Tokens)))
		b.text(752, y, "mono right", hitRate(v), 12)
		b.text(912, y, "strong right", costLabel(v), 14)
		b.rule(y + 44)
	}
	b.text(48, bottom+37, "strong", "精简估算 (Token)", 25)
	b.text(912, bottom+37, "label right", runNote(r), 45)
	for i, n := range levels(r) {
		b.text([]int{48, 370, 912}[i], bottom+75, []string{"mono", "mono", "mono right"}[i], fmt.Sprintf("L%d  %s", i+1, n), 24)
	}
	b.text(48, bottom+119, "label", "模型等待  "+duration(r.ModelWaitSeconds), 30)
	b.text(370, bottom+119, "label", "会话跨度  "+duration(r.SessionSpanSeconds), 30)
	b.text(912, bottom+119, "label right", "平均  "+formatTPS(r.AvgTPS)+" tok/s", 25)
	b.rule(bottom + 155)
	note := "费用以服务商账单为准"
	if r.UnpricedCalls > 0 {
		note = fmt.Sprintf("有 %d 次调用缺少价格，费用仅含已知部分", r.UnpricedCalls)
	}
	b.text(48, bottom+194, "small", note, 66)
	b.text(912, bottom+194, "small right", "DevFlow   /   "+version, 26)
	updated, err := time.Parse(time.RFC3339, s.UpdatedAt)
	if err == nil {
		b.text(48, bottom+229, "small", "数据更新于  "+updated.Local().Format("2006-01-02 15:04"), 48)
	}
	b.text(912, bottom+229, "small right", "导出于  "+generatedAt.Format("2006-01-02 15:04"), 43)
	b.WriteString("\n</svg>\n")
	return b.String()
}
