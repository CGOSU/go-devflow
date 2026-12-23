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
		s.Start, "StratGauge", "wf_045c02f66a22", "2 个会话", "$2.35", "费用（混合）", "未计入 1 次",
		"60.00%", "1h 00m 10s", "模型", "<model>&\"", "--details",
	} {
		if !strings.Contains(report, part) {
			t.Errorf("report missing %q\n%s", part, report)
		}
	}
	if strings.Contains(report, "\x1b") || strings.Count(report, "provider") != 1 {
		t.Fatalf("unexpected escapes or repeated row: %q", report)
	}
	for _, part := range []string{"━", "╌", "tok/s", "精简估算", "缓存读取", "模型等待", "会话跨度"} {
		if strings.Contains(report, part) {
			t.Errorf("unexpected detail %q in summary", part)
		}
	}
	expanded := formatReport(s, 80, false, true)
	plain := strings.Join(strings.Fields(expanded), " ")
	for _, part := range []string{version, "provider/<model>&\"", "缓存读取 300", "缓存写入 100", "费用 $2.3500", "预估节省 $0.0453",
		"1 / 2 次有基准价", "300 / 500", "L1 1,245", "L2 100", "L3 0", "模型等待 1m 15s", "会话跨度 2h 01m 00s", "12.6 tok/s"} {
		if !strings.Contains(plain, part) {
			t.Errorf("details missing %q\n%s", part, expanded)
		}
	}
}

func TestModelLedger(t *testing.T) {
	s := reportSample()
	s.Total = row{Sessions: 6, Calls: 825, Tokens: 100558955, Cost: 63.991, CostSource: "estimated"}
	s.Rows = []row{
		{Name: "openai-codex/gpt-6.3-astra", Calls: 824, Input: 1, Tokens: 100439146, CacheHitRate: 0.9845, Cost: 63.7514},
		{Name: "openai-codex/模型二", Calls: 1, Input: 1, Tokens: 119809, Cost: 0.2398},
	}
	// This fixture contains only ASCII and CJK. Check the numeric column
	// endpoints independently of the renderer's width and padding helpers.
	end := func(line, needle string) int {
		left, _, ok := strings.Cut(line, needle)
		if !ok {
			t.Fatalf("missing %q from %q", needle, line)
		}
		w := 0
		for _, r := range left + needle {
			w++
			if r > 127 {
				w++
			}
		}
		return w
	}
	esc := regexp.MustCompile("\x1b\\[[0-9;]*m")
	for _, width := range []int{68, 76, 80, 100, 140} {
		for _, color := range []bool{false, true} {
			result := esc.ReplaceAllString(formatReport(s, width, color, false), "")
			lines := strings.Split(result, "\n")
			if len(lines) > 14 || strings.Count(result, "openai-codex") != 1 {
				t.Fatalf("too much detail:\n%s", result)
			}
			var header, first, second string
			for _, line := range lines {
				switch {
				case strings.Contains(line, "openai-codex"):
					header = line
				case strings.Contains(line, "gpt-6.3-astra"):
					first = line
				case strings.Contains(line, "模型二"):
					second = line
				}
			}
			for _, col := range [][3]string{{"调用", "824", "1"}, {"Token", "100,439,146", "119,809"}, {"命中率", "98.45%", "0.00%"}, {"费用", "$63.75", "$0.24"}} {
				if want := end(header, col[0]); end(first, col[1]) != want || end(second, col[2]) != want {
					t.Errorf("misaligned %s at %d\n%s", col[0], width, result)
				}
			}
		}
	}
	if narrow := formatReport(s, 38, false, false); !strings.Contains(narrow, "gpt-6.3-astra") || !strings.Contains(narrow, "119,809 Token") || strings.Count(narrow, "openai-codex") != 1 {
		t.Fatal(narrow)
	}
}

func TestDistinctNamesAndSmallCharges(t *testing.T) {
	s := summary{GroupBy: "project", Rows: []row{{Name: "/user/a/data"}, {Name: "/user/b/data"}, {Name: "/user/b/app"}}}
	if _, names := groupLabels(s); !reflect.DeepEqual(names, []string{"/user/a/data", "/user/b/data", "app"}) {
		t.Fatal(names)
	}
	s = summary{GroupBy: "model", Rows: []row{{Name: "a/shared"}, {Name: "b/shared"}}}
	if _, names := groupLabels(s); !reflect.DeepEqual(names, []string{"a/shared", "b/shared"}) {
		t.Fatal(names)
	}
	if displayCost(row{Cost: .00042}) != "<$0.01" || displayCost(row{Cost: 0}) != "$0.00" || displayCost(row{Calls: 1, UnpricedCalls: 1}) != "未知" {
		t.Fatal("small charges must be distinct from free and unknown")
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
