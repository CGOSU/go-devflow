package devflow

import (
	"testing"

	"devflow/internal/sol"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestDirectAccessRequiresCurrentTrustAndSources(t *testing.T) {
	tools := []string{"read", "grep", "bash", "write"}
	sources := directSources(tools, []string{"grep"})
	if !authorizedTools(true, []string{"read", "bash"}, sources) {
		t.Fatal("unrelated permission required")
	}
	if authorizedTools(false, tools, sources) || authorizedTools(true, []string{"bash"}, sources) || authorizedTools(true, []string{"read"}, sources) || authorizedTools(true, tools, nil) {
		t.Fatal("missing or revoked authority")
	}
}

func TestDirectActionRejectsMixedArguments(t *testing.T) {
	for _, args := range []map[string]any{
		{}, {"action": "other"}, {"action": "list", "id": "df_"}, {"action": "search", "id": "df_"}, {"action": "recall", "id": "df_", "query": "text"},
	} {
		if _, err := directAction(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestArchiveExclusions(t *testing.T) {
	good := sdk.AgentToolResult{Content: []sdk.ToolResultContent{{Type: "text", Text: "ok"}}}
	e := efficiency{preview: true, cfg: sol.Config{Excluded: []string{"find"}}}
	for _, tool := range []string{"find", sol.Direct, "flow_write", "flow_edit", "flow_bash", "obs_recall", "flow_commit_verified", "flow_git"} {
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
