package devflow

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func TestPlainInputBoundary(t *testing.T) {
	for _, event := range []map[string]any{
		{"source": "rpc", "text": "实现"},
		{"source": "extension", "text": "实现"},
		{"source": "interactive", "text": "实现", "images": []any{"image"}},
		{"source": "interactive", "text": "实现", "streamingBehavior": "steer"},
		{"source": "interactive", "text": "实现", "streamingBehavior": "followUp"},
		{"source": "interactive", "text": " /devflow auto 实现"},
		{"source": "interactive", "text": "!echo test"},
	} {
		if text := plainInput(event); text != "" {
			t.Fatal(event, text)
		}
	}
	if text := plainInput(map[string]any{"source": "interactive", "text": " 修复错误\n保留格式  "}); text != "修复错误\n保留格式" {
		t.Fatal(text)
	}
}

func TestRoleEntryDisplay(t *testing.T) {
	lines, err := renderRouteEntry(sdk.Context{}, map[string]any{"data": "› 开发测试\n\n\x1b[2J多行答复测试"}, sdk.EntryRenderOptions{}, 10)
	if err != nil || len(lines) < 4 || lines[1] != "" {
		t.Fatal(lines, err)
	}
	for _, line := range lines {
		if strings.ContainsAny(line, "\x1b\n") || tui.VisibleWidth(line) > 10 {
			t.Fatalf("invalid line %q", line)
		}
	}
}
