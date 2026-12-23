package main

import (
	"testing"
	"time"
)

func TestParseDates(t *testing.T) {
	now := time.Date(2024, 3, 1, 0, 15, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, tc := range []struct {
		args       []string
		start, end string
	}{
		{nil, "2024-03-01", "2024-03-01"},
		{[]string{"all"}, "", ""},
		{[]string{"today"}, "2024-03-01", "2024-03-01"},
		{[]string{"YESTERDAY"}, "2024-02-29", "2024-02-29"},
		{[]string{"7d"}, "2024-02-24", "2024-03-01"},
		{[]string{"1D"}, "2024-03-01", "2024-03-01"},
		{[]string{"2024-02"}, "2024-02-01", "2024-02-29"},
		{[]string{"2023-12"}, "2023-12-01", "2023-12-31"},
		{[]string{"2024-02-18"}, "2024-02-18", "2024-02-18"},
		{[]string{"2023-12-31", "2024-03-01"}, "2023-12-31", "2024-03-01"},
	} {
		start, end, err := parseDates(tc.args, now)
		if err != nil || start != tc.start || end != tc.end {
			t.Errorf("%q: got %q to %q, %v", tc.args, start, end, err)
		}
	}
	for _, args := range [][]string{
		{"0d"}, {"-1d"}, {"999999999999d"}, {"2024-00"}, {"2024-02-30"}, {"2023-02-29"},
		{"2024-01-02", "2024-01-01"}, {"7d", "2024-01-01"}, {"2024-02", "2024-03"},
		{"2024-01-01", "2024-01-02", "2024-01-03"},
	} {
		if _, _, err := parseDates(args, now); err == nil {
			t.Errorf("%q should have failed", args)
		}
	}
}

func TestParseArgs(t *testing.T) {
	now := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		args []string
		want options
	}{
		{[]string{"2024-01-01", "--update", "--db", "my usage.json", "2024-02-01", "--output", "bill.SVG"},
			options{Start: "2024-01-01", End: "2024-02-01", GroupBy: "model", Update: true, DB: "my usage.json", Output: "bill.SVG"}},
		{[]string{"--group-by=workflow", "all", "--project", "/path with spaces", "--model=p/m", "--workflow", "w1", "--json"},
			options{GroupBy: "workflow", Project: "/path with spaces", Model: "p/m", Workflow: "w1", JSON: true}},
		{[]string{"--version"}, options{Start: "2024-03-01", End: "2024-03-01", GroupBy: "model", Version: true}},
		{[]string{"--help"}, options{Start: "2024-03-01", End: "2024-03-01", GroupBy: "model", Help: true}},
		{[]string{"all", "--details"}, options{GroupBy: "model", Details: true}},
	} {
		got, err := parseArgs(tc.args, now)
		if err != nil || got != tc.want {
			t.Errorf("%q: got %+v, %v, want %+v", tc.args, got, err, tc.want)
		}
	}
	for _, args := range [][]string{
		{"--unknown"}, {"-x"}, {"--group-by", "year"}, {"--db", "--update"},
		{"--project="}, {"--workflow", " "}, {"--output"}, {"--output", "a.png"},
		{"--output=a.svg", "--json"}, {"--details", "--json"}, {"--details", "--output=a.svg"},
	} {
		if _, err := parseArgs(args, now); err == nil {
			t.Errorf("%q should have failed", args)
		}
	}
}
