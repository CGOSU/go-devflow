package devflow

import (
	"strings"
	"testing"
	"time"

	"devflow/internal/roles"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestClassifierBoundary(t *testing.T) {
	for _, s := range []string{"你好", "处理 https://host", "弄一下 password", "帮忙 " + strings.Repeat("x", 400)} {
		if routingHeading(s) != "" {
			t.Fatal(s)
		}
	}
	if routingHeading("那个接口也弄一下\n正文") != "那个接口也弄一下" {
		t.Fatal("heading")
	}
	for _, s := range []string{"developer-test", "docs-commit", "run", "plan and execute", "chat", ""} {
		if semanticIntent(s).Role != "" {
			t.Fatal(s)
		}
	}
	if !semanticIntent(" plan\n").Plan || semanticIntent("architect").Role != roles.Architect {
		t.Fatal("invalid classification")
	}
}

func TestParentToolFormats(t *testing.T) {
	for _, name := range []string{"bash", "write", "edit", "codemode", "mcp__example__change"} {
		if parentAllowed(name) {
			t.Fatal(name)
		}
	}
	payload := map[string]any{"tools": []any{
		map[string]any{"name": "write"},
		map[string]any{"name": "read"},
		map[string]any{"functionDeclarations": []any{map[string]any{"name": "edit"}, map[string]any{"name": dispatchTool}}},
	}}
	projectParent(sdk.Context{}, map[string]any{"payload": payload})
	out := payload["tools"].([]any)
	if len(out) != 2 || len(out[1].(map[string]any)["functionDeclarations"].([]any)) != 1 {
		t.Fatal(out)
	}
}

func TestAuthorizationWait(t *testing.T) {
	var a activity
	a.observe("authorization_start", nil, time.Now())
	if a.phase != "等待授权" {
		t.Fatal(a.phase)
	}
	a.observe("authorization_end", nil, time.Now())
	if a.phase == "等待授权" {
		t.Fatal(a.phase)
	}
	for _, s := range []string{"pig-devflow --mode rpc --no-session", "/opt/bin/devflow -e builtin:codemode --mode=rpc", "git commit -m foo", "git push"} {
		if !recursiveCommand.MatchString(s) {
			t.Fatal(s)
		}
	}
	if recursiveCommand.MatchString("go test ./devflow") {
		t.Fatal("false match")
	}
}
