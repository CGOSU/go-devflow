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

func TestProjectResources(t *testing.T) {
	dir := t.TempDir()
	put := func(file, data string) {
		t.Helper()
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("guide/SKILL.md", "---\nname: skill-config\ndescription: test\n---\n")
	put("guide/references/catalog.json", `{"version":1,"resources":[{"id":"go-skills","kind":"skill","language":"go","names":["golang-*"],"source":"git:github.com/example/gopack"}]}`)
	put("guide/references/sync.md", "Review only")
	put("api/go.mod", "module example")
	put("mise.toml", "[task_config]\nincludes=['scripts/tasks.toml']")
	put("scripts/tasks.toml", "['check:changed']\nhide=true\nrun='echo PRIVATE_TASK_BODY'")
	put("docs/decisions.md", "USE_CASE fixture")
	put("kb/.git/config", "[remote \"origin\"]\n url = git@github.com:CGOSU/knowledge.git\n")
	put("kb/skills/example/SKILL.md", "EXTERNAL_RESULT")
	const rev = "aabbccddaabbccddaabbccddaabbccddaabbccdd"
	put(".pi/settings.json", `{"packages":[{"source":"git:github.com/example/gopack@`+rev+`","skills":["skills/golang-testing/SKILL.md"]}]}`)
	put(".pi/git/github.com/example/gopack/.git/HEAD", rev)
	skill := ".pi/git/github.com/example/gopack/skills/golang-testing/SKILL.md"
	const first = "---\nname: golang-testing\ndescription: SAMPLE_GUIDE\n---\nPRIVATE_BODY"
	put(skill, first)
	put(".agents/skills/postgres-helper/SKILL.md", "---\nname: postgres-helper\ndescription: SQL_GUIDE\n---\n")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := fmt.Sprint(req.Messages[len(req.Messages)-1].Content)
		if strings.Contains(last, "PRIVATE_") {
			t.Error("leaked task or skill body")
		}
		switch calls.Add(1) {
		case 1:
			for _, term := range []string{"SAMPLE_GUIDE", "SQL_GUIDE", "check:changed"} {
				if !strings.Contains(last, term) {
					t.Errorf("missing %s %s", term, last)
				}
			}
			if !strings.Contains(fmt.Sprint(req.Tools), "flow_lookup") {
				t.Error("no lookup")
			}
			invoke(w, "flow_lookup", map[string]string{"scope": "memory", "query": "USE_CASE"})
		case 2:
			if !strings.Contains(last, "USE_CASE fixture") {
				t.Error(last)
			}
			say(w, "first")
		case 3:
			if strings.Contains(last, "SAMPLE_GUIDE") || strings.Contains(last, "check:changed") {
				t.Error("repeated metadata")
			}
			say(w, "reused")
		case 4:
			if !strings.Contains(last, "UPDATED_GUIDE") {
				t.Error(last)
			}
			say(w, "changed")
		case 5:
			if strings.Contains(fmt.Sprint(req.Messages), "UPDATED_GUIDE") {
				t.Error("role leak")
			}
			say(w, "docs")
		case 6:
			if !strings.Contains(last, "sync.md") {
				t.Error(last)
			}
			say(w, "review-only")
		case 7:
			if !strings.Contains(last, "配置当前项目") {
				t.Error(last)
			}
			say(w, `[{"role":"developer-test","task":"configure","check":"test"}]`)
		default:
			t.Error("extra call")
			say(w, "stop")
		}
	}))
	defer server.Close()
	run, _ := host(t, dir, server.URL, true)
	run("project", "project", "check:changed")
	run("memory", "memory USE_CASE", "fixture")
	run("kb", "knowledge EXTERNAL", "EXTERNAL_RESULT")
	run("first-ack", "skills ack", "先用")
	run("list", "skills", "golang-testing")
	if calls.Load() != 0 {
		t.Fatal("inventory called model")
	}
	run("ack", "skills ack", "已记录")
	run("stable", "skills", "与已确认基准一致")
	run("d1", "developer-test Go 数据库测试", "first")
	run("d2", "developer-test Go 数据库测试", "reused")
	put(skill, strings.Replace(first, "SAMPLE_GUIDE", "UPDATED_GUIDE", 1))
	run("ack-stale", "skills ack", "重新查看")
	run("diff", "skills", "变更 skill/golang-testing")
	run("d3", "developer-test Go 数据库测试", "changed")
	run("docs", "docs-commit write docs", "docs")
	run("sync", "skills sync", "review-only")
	run("plan", "project configure", "核对")
	if calls.Load() != 7 {
		t.Error(calls.Load())
	}
}
