package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const helpText = `pi-usage [日期范围] [选项]

按本地日期汇总 PiG 会话的 Token、费用、缓存和耗时。
省略日期默认为今天。可用 today、yesterday、7d（含今天的最近 7 天）、
YYYY-MM、YYYY-MM-DD、两个 YYYY-MM-DD（含首尾）或 all。

  --group-by <维度>  按 model（默认）、date、project 或 workflow 分组
  --project <项目>   按项目目录路径或目录名筛选
  --model <模型>     按 provider/model 或模型名筛选
  --workflow <ID>    按完整工作流 ID 筛选
  --update           立即校验所有文件指纹（每次查询已自动增量刷新）
  --details          展开读写量、缓存节省、耗时、三级精简及各组费用
  --db <路径>        指定 JSON 统计缓存文件
  --output <路径>    导出 SVG 对账单
  --json             输出 JSON
  -v, --version      显示版本
  -h, --help         显示帮助

默认会话目录为 ~/.pig/agent/sessions，可通过 PIG_CODING_AGENT_DIR 改变 agent 目录。
PIG_CODING_AGENT_SESSION_DIR 和 PI_USAGE_DB 可分别覆盖该目录下的
sessions 会话目录和 pi-usage.json 统计缓存。

  pi-usage 7d --group-by date
  pi-usage 2026-12 --project my-app --output bill.svg
  pi-usage all --group-by workflow --json`

var groupNames = map[string]string{
	"model": "模型", "date": "日期", "project": "项目", "workflow": "工作流",
}

// The legacy CLI accepts flags interleaved with the two positional dates.
func parseArgs(args []string, now time.Time) (options, error) {
	o := options{GroupBy: "model"}
	values := map[string]*string{
		"--db": &o.DB, "--output": &o.Output, "--group-by": &o.GroupBy,
		"--project": &o.Project, "--model": &o.Model, "--workflow": &o.Workflow,
	}
	var dates []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "-h", "--help":
			o.Help = true
		case "-v", "--version":
			o.Version = true
		case "--update":
			o.Update = true
		case "--details":
			o.Details = true
		case "--json":
			o.JSON = true
		default:
			if !strings.HasPrefix(arg, "-") {
				dates = append(dates, arg)
				continue
			}
			name, value, hasValue := strings.Cut(arg, "=")
			dest, ok := values[name]
			if !ok {
				return o, fmt.Errorf("未知参数 %q", arg)
			}
			if !hasValue && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
				value, args = args[0], args[1:]
			}
			if strings.TrimSpace(value) == "" {
				switch name {
				case "--output":
					return o, errors.New("--output 需要输出路径")
				case "--db":
					return o, errors.New("--db 需要统计缓存路径")
				}
				return o, fmt.Errorf("%s 需要参数值", name)
			}
			*dest = value
		}
	}
	if o.Output != "" && !strings.EqualFold(filepath.Ext(o.Output), ".svg") {
		return o, errors.New("--output 目前仅支持 .svg 文件")
	}
	if o.Output != "" && o.JSON {
		return o, errors.New("--output 和 --json 只能选择一项")
	}
	if o.Details && (o.Output != "" || o.JSON) {
		return o, errors.New("--details 仅适用于终端报表")
	}
	if _, ok := groupNames[o.GroupBy]; !ok {
		return o, errors.New("--group-by 只支持 model、date、project 或 workflow")
	}
	var err error
	o.Start, o.End, err = parseDates(dates, now)
	return o, err
}

// Work with civil dates throughout. Using elapsed 24h intervals here would
// skip or repeat a local date across a daylight-saving transition.
func parseDates(args []string, now time.Time) (string, string, error) {
	now = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	today := now.Format(time.DateOnly)
	switch len(args) {
	case 0:
		return today, today, nil
	case 1:
		value := strings.ToLower(args[0])
		switch value {
		case "all":
			return "", "", nil
		case "today":
			return today, today, nil
		case "yesterday":
			day := now.AddDate(0, 0, -1).Format(time.DateOnly)
			return day, day, nil
		}
		if days, ok := strings.CutSuffix(value, "d"); ok {
			n, err := strconv.ParseUint(days, 10, 31)
			if err != nil || n == 0 {
				return "", "", errors.New("天数必须是正整数，例如 7d")
			}
			start := now.AddDate(0, 0, 1-int(n))
			if start.Year() < 1 {
				return "", "", errors.New("日期范围过大")
			}
			return start.Format(time.DateOnly), today, nil
		}
		if len(value) == len("2006-01") {
			month, err := time.Parse("2006-01", value)
			if err != nil || month.Year() == 0 {
				return "", "", errors.New("月份必须是 YYYY-MM")
			}
			return month.Format(time.DateOnly), month.AddDate(0, 1, -1).Format(time.DateOnly), nil
		}
	case 2:
	default:
		return "", "", errors.New("最多指定两个日期")
	}
	for _, value := range args {
		if day, err := time.Parse(time.DateOnly, value); err != nil || day.Year() == 0 {
			return "", "", errors.New("日期必须是 YYYY-MM-DD")
		}
	}
	start, end := args[0], args[len(args)-1]
	if start > end {
		return "", "", errors.New("开始日期不能晚于结束日期")
	}
	return start, end, nil
}
