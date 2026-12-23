package main

import (
	"os"
	"testing"
)

func TestTerminalColumns(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	for _, tc := range []struct {
		env  string
		want int
	}{
		{"", 100}, {"0", 100}, {"-1", 100}, {"invalid", 100},
		{"9999999999999999999999999", 100},
		{"1", 1}, {"42", 42}, {"138", 138}, {"999999", 512},
	} {
		t.Setenv("COLUMNS", tc.env)
		for _, out := range []*os.File{writer, nil} {
			if got := terminalColumns(out); got != tc.want {
				t.Errorf("COLUMNS=%q: got %d, want %d", tc.env, got, tc.want)
			}
		}
	}
}
