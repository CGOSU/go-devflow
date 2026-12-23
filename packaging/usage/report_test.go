package main

import (
	"encoding/xml"
	"reflect"
	"regexp"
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
	s := reportSample()
	s.selection = selectionLabel(options{Project: "StratGauge", Workflow: "wf_045c02f66a22"})
	report := formatReport(s, 100, false, false)
	for _, part := range []string{
		version, s.Start, "StratGauge", "wf_045c02f66a22", "2 个会话", "$2.35", "费用（混合）", "未计入 1 次", "$0.0453", "1 / 2 次有基准价",
		"60.00%", "300 / 500", "L1 1,245", "L2 100", "L3 0", "1h 00m 10s", "1m 15s", "2h 01m 00s",
		"模型", "tok/s", "12.6", "provider/<model>&\"", "--details", "模型等待",
	} {
		if !strings.Contains(report, part) {
			t.Errorf("report missing %q\n%s", part, report)
		}
	}
	if strings.Contains(report, "\x1b") || strings.Count(report, "provider/") != 1 {
		t.Fatalf("unexpected escapes or repeated row: %q", report)
	}
	expanded := formatReport(s, 80, false, true)
	for _, part := range []string{"缓存读 300", "缓存写 100", "费用 $2.3500", "预估节省 $0.0453"} {
		if !strings.Contains(expanded, part) {
			t.Errorf("details missing %q\n%s", part, expanded)
		}
	}
}

func TestReportDistinguishesMissingData(t *testing.T) {
	s := reportSample()
	s.GroupBy = "workflow"
	s.Total = row{Name: "交接任务", Calls: 1, CacheCalls: 1, UnpricedCalls: 1, L1Saved: 300}
	s.Rows = []row{s.Total}
	for _, report := range []string{formatReport(s, 100, false, true), billSVG(s, time.Now())} {
		for _, part := range []string{"工作流", "交接任务", "未知", "缺少基准价", "300", "旧日志仅记录 L1", "估算执行时间"} {
			if !strings.Contains(report, part) {
				t.Errorf("report missing %q", part)
			}
		}
		if strings.Contains(report, "$0.00") || strings.Contains(report, "0.00%") {
			t.Error("unknown price or denominator shown as zero")
		}
	}
	if hitRate(row{Input: 1}) != "0.00%" || hitRate(row{}) != "—" || costLabel(row{Calls: 1}) != "$0.00" || savingsCost(row{CacheSavings: -.025}) != "-$0.0250" {
		t.Fatal("zero and missing data must be distinct")
	}
}

func TestTerminalWidthsAndColor(t *testing.T) {
	s := reportSample()
	s.selection = selectionLabel(options{Project: "StratGauge", Workflow: "wf_045c02f66a22"})
	long := s.Total
	long.Name = "/用户/很长的中文项目名/\x1b[31m" + strings.Repeat("模型", 24) + "-a\u0301-017"
	long.Input = 999999999
	long.Tokens = 1234567891234
	s.Rows = append(s.Rows, long)
	before := append([]row(nil), s.Rows...)
	esc := regexp.MustCompile("\x1b\\[[0-9;]*m")
	for _, details := range []bool{false, true} {
		for width := 24; width <= 152; width++ {
			white := formatReport(s, width, false, details)
			color := formatReport(s, width, true, details)
			if !strings.Contains(color, "\x1b[") || esc.ReplaceAllString(color, "") != white {
				t.Fatalf("color changed layout at %d", width)
			}
			for _, line := range strings.Split(white, "\n") {
				if labelWidth(line) > width {
					t.Fatalf("width %d: %d %q", width, labelWidth(line), line)
				}
			}
			if !strings.Contains(white, "wf_045c02f66a22") || !strings.Contains(white, "StratGauge") || !strings.Contains(white, "-017") || !strings.Contains(white, "1,234,567,891,234") {
				t.Fatalf("lost identity or count at %d\n%s", width, white)
			}
		}
	}
	if !reflect.DeepEqual(s.Rows, before) {
		t.Fatal("mutated report data")
	}
	if labelWidth("项目，e\u0301") != 7 {
		t.Error("bad display width")
	}
}

func TestBillSVG(t *testing.T) {
	s := reportSample()
	s.selection = selectionLabel(options{Project: "A&B", Workflow: "wf_123"})
	s.Rows = append(s.Rows, row{Name: strings.Repeat("项目", 40) + "</text><script/>", Tokens: 2566300})
	generated := time.Date(2026, 9, 22, 20, 18, 0, 0, time.UTC)
	bill := billSVG(s, generated)
	var root struct {
		XMLName xml.Name `xml:"svg"`
	}
	if err := xml.Unmarshal([]byte(bill), &root); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"A&amp;B", "wf_123", "2026-09-22", "20:18", "$2.35", "&lt;model&gt;&amp;", "2,566,300", "60.00%", "2 个会话", "1,245", "1 / 2", "300 / 500", "1h 00m 10s"} {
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
	for _, empty := range []string{billSVG(s, generated), formatReport(s, 80, false, false)} {
		for _, part := range []string{"暂无", "2026-09-01 至 2026-09-22", "pi-usage --update"} {
			if !strings.Contains(empty, part) {
				t.Errorf("empty report missing %q", part)
			}
		}
		if strings.Contains(empty, "$0.00") {
			t.Error("empty result reported as a free run")
		}
	}
}
