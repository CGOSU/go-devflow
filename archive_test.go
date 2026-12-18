package devflow

import (
	"devflow/internal/sol"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"testing"
)

func TestArchiveExclusions(t *testing.T) {
	good := sdk.AgentToolResult{Content: []sdk.ToolResultContent{{Type: "text", Text: "ok"}}}
	e := efficiency{preview: true, cfg: sol.Config{Excluded: []string{"find"}}}
	for _, tool := range []string{"find", "flow_write", "flow_edit", "flow_bash", "obs_recall", "flow_commit_verified", "flow_git"} {
		if _, ok := e.archiveText(tool, good, false); ok {
			t.Error(tool)
		}
	}
	for _, r := range []sdk.AgentToolResult{{IsError: true, Content: good.Content}, {Content: []sdk.ToolResultContent{{Type: "text", Text: "ok"}, {Type: "image"}}}, {Content: []sdk.ToolResultContent{{Type: "text", Text: sol.ReceiptPrefix}}}} {
		if _, ok := e.archiveText("read", r, false); ok {
			t.Error(r)
		}
	}
	good.StructuredContent = map[string]any{"exit_code": 1, "output": "failed"}
	if _, ok := e.archiveText("flow_bash", good, true); ok {
		t.Error("nonzero")
	}
	e.preview = false
	if _, ok := e.archiveText("read", good, true); ok {
		t.Error("disabled")
	}
}
