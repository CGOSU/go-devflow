package main

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func reportSample() summary {
	r := row{
		Name: "provider/<model>&\"\n\x1b", Sessions: 2, Calls: 3,
		Input: 100, Output: 10, CacheRead: 300, CacheWrite: 100,
		Tokens: 510, CacheHitRate: 0.6, Cost: 2.35, CostSource: "mixed", UnpricedCalls: 1,
		CacheCalls: 2, PricedCacheCalls: 1, CacheSavings: 0.0453,
		AvgTPS: 12.56, L1Saved: 1_245, L2Saved: 100, L3Saved: 0, MeasuredRuns: 1,
		ActiveSeconds: 3610, ModelWaitSeconds: 75, SessionSpanSeconds: 7260,
	}
	return summary{Start: "2026-09-22", End: "2026-09-22", GroupBy: "model", Total: r, Rows: []row{r}}
}

func TestFormatReport(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	s := reportSample()
	report := formatReport(s)
	for _, part := range []string{
		version, s.Start, "会话 2", "$2.3500（混合来源）", "未计入 1 次", "$0.0453", "仅 1/2 次可估算",
		"60.0%（300 / 500）", "L1 1,245", "L2 100", "L3 0", "1h 0m", "1m 15s", "2h 1m",
		"Model", "Avg TPS", "12.6", "provider/<model>&\"", "Total", "缓存预估节省 / 模型等待",
	} {
		if !strings.Contains(report, part) {
			t.Errorf("report missing %q\n%s", part, report)
		}
	}
	if strings.Contains(report, "\x1b") {
		t.Error("terminal escape character in report")
	}
}

func TestReportDistinguishesMissingData(t *testing.T) {
	s := reportSample()
	s.GroupBy = "workflow"
	s.Total = row{Name: "交接任务", Calls: 1, CacheCalls: 1, UnpricedCalls: 1, L1Saved: 300}
	s.Rows = []row{s.Total}
	report := formatReport(s)
	for _, part := range []string{"Workflow", "交接任务", "费用 未知", "缓存预估节省 未知", "L1 300", "L2 --", "L3 --", "缓存预估节省 / 活跃时间"} {
		if !strings.Contains(report, part) {
			t.Errorf("report missing %q\n%s", part, report)
		}
	}
	if strings.Contains(report, "$0.0000") {
		t.Error("unpriced call counted as free")
	}
}

func TestBillSVG(t *testing.T) {
	s := reportSample()
	s.Rows = append(s.Rows, row{Name: strings.Repeat("项目", 40) + "</text><script/>", Tokens: 2_566_300})
	generated := time.Date(2026, 9, 22, 20, 18, 0, 0, time.UTC)
	bill := billSVG(s, generated)
	var root struct {
		XMLName xml.Name `xml:"svg"`
	}
	if err := xml.Unmarshal([]byte(bill), &root); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"每日 AI 对账单", "2026年9月22日", "20:18", "US$2.35", "&lt;model&gt;&amp;", "256.63万", "60.0%", "会话数", "L1 1,245", "1/2"} {
		if !strings.Contains(bill, part) {
			t.Errorf("bill missing %q", part)
		}
	}
	if strings.Contains(bill, "<script") || strings.Contains(bill, "<model>") {
		t.Error("unescaped model text")
	}
	s.Rows = nil
	s.Total = row{}
	s.Start = "2026-09-01"
	bill = billSVG(s, generated)
	for _, part := range []string{"暂无模型用量记录", "2026-09-01 至 2026-09-22", "US$0.00"} {
		if !strings.Contains(bill, part) {
			t.Errorf("empty bill missing %q", part)
		}
	}
}
