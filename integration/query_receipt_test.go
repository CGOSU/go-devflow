package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReadOnlyScriptReceipt(t *testing.T) {
	if os.Getenv("PIG_BIN") == "" {
		t.Skip("set PIG_BIN")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("READ_OK"), 0600); err != nil {
		t.Fatal(err)
	}
	scripts := []string{
		`text(await tools.read({path:"note.md"}))`,
		`text({calls:[{name:"read",status:"ok"}]})`,
		`text(await tools.devflow_obs_list({}))`,
		`await tools.read({path:"note.md"}); throw Error("failed parent")`,
		`text(await tools.read({path:"note.md"}))`,
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := int(requests.Add(1)) - 1
		if n/2 >= len(scripts) {
			t.Error("extra turn")
			say(w, "unexpected")
			return
		}
		if n%2 == 0 {
			invoke(w, "docs_codemode", map[string]string{"code": scripts[n/2]})
			return
		}
		if (n == 1 || n == 9) && !strings.Contains(fmt.Sprint(req.Messages[len(req.Messages)-1].Content), "READ_OK") {
			t.Error("missing read")
		}
		say(w, `{"status":"complete","summary":"checked","pending":[]}`)
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL)
	run("init", "init", "已创建")
	run("queue", `queue [{"role":"docs-commit","task":"read","check":"note","require":["read"]},{"role":"docs-commit","task":"read again","check":"another read","require":["read"]}]`, "核对")
	run("one", "next", "1/2")
	run("fake", "continue", "缺少 read 回执")
	run("history", "continue", "缺少 read 回执")
	run("failed", "continue", "缺少成功工具回执")
	run("valid", "continue", "2/2")
	if requests.Load() != 10 {
		t.Fatal(requests.Load())
	}
}
