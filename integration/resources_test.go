package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func preparePiResources(t *testing.T, dir string) {
	t.Helper()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const (
		guide     = ".pi/agent/git/github.com/CGOSU/pi-skill-config/"
		knowledge = ".pi/agent/git/github.com/CGOSU/knowledge/"
		project   = ".pi/git/github.com/example/go-skills/"
		pin       = "0123456789abcdef0123456789abcdef01234567"
	)
	write(".pi/agent/settings.json", `{"packages":["git:git@github.com:CGOSU/knowledge.git","git:github.com/CGOSU/pi-skill-config"]}`)
	write(knowledge+".git/config", "[remote \"origin\"]\nurl = git@github.com:CGOSU/knowledge.git\n")
	write(knowledge+"package.json", `{"pi":{"extensions":["./extensions/knowledge-index.ts"],"skills":[]}}`)
	write(knowledge+"extensions/knowledge-index.ts", "// local fixture")
	write(knowledge+"skills/go/fixture/SKILL.md", "---\nname: private-knowledge\ndescription: Private entry\n---\nKNOWLEDGE_BODY")
	write(guide+"package.json", `{"pi":{"skills":["./SKILL.md"]}}`)
	write(guide+"SKILL.md", "---\nname: skill-config\ndescription: Configure skills\n---\nGUIDE_BODY")
	write(guide+"references/catalog.json", `{"version":1,"resources":[{"id":"go-skills","kind":"skill","source":"git:github.com/example/go-skills","language":"go","names":["golang-*"]}]}`)
	write("go.mod", "module example\n")
	write(".pi/settings.json", `{"packages":[{"source":"git:github.com/example/go-skills@`+pin+`","skills":["skills/golang-testing/SKILL.md"]}]}`)
	write(project+".git/HEAD", pin+"\n")
	write(project+"skills/golang-testing/SKILL.md", "---\nname: golang-testing\ndescription: Run Go tests\n---\nGO_TESTING_BODY")
	write(".agents/skills/fixture-shared/SKILL.md", "---\nname: fixture-shared\ndescription: Shared skill\n---\nSHARED_BODY")
}

func TestPiResources(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("skills=%t", enabled), func(t *testing.T) {
			dir := t.TempDir()
			preparePiResources(t, dir)
			srv := startMockLLM(t, func(step int, req mockReq) sseReply {
				var system, user string
				for _, m := range req.Messages {
					switch m.Role {
					case "system", "developer":
						system += fmt.Sprint(m.Content)
					case "user":
						user = fmt.Sprint(m.Content)
					}
				}
				if strings.Count(system, "go/fixture/SKILL.md") != 1 {
					t.Error("expected one knowledge index entry in the system prompt")
				}
				for _, marker := range []string{"private-knowledge", "KNOWLEDGE_BODY", "GUIDE_BODY", "SHARED_BODY", "GO_TESTING_BODY"} {
					if strings.Contains(system, marker) {
						t.Errorf("unexpected content in the system prompt: %s", marker)
					}
				}
				want := 0
				if enabled {
					want = 1
				}
				for _, name := range []string{"skill-config", "fixture-shared", "golang-testing"} {
					if got := strings.Count(system, "<name>"+name+"</name>"); got != want {
						t.Errorf("%s metadata appeared %d times, want %d", name, got, want)
					}
				}
				if step == 1 && strings.Contains(system, "本轮建议按需查阅的技能：golang-testing") != enabled {
					t.Error("Go test recommendation did not match the current request")
				}
				if step == 2 && strings.Contains(user, "GO_TESTING_BODY") != enabled {
					t.Errorf("unexpected skill expansion with skills=%t: %q", enabled, user)
				}
				return sseReply{Text: "done"}
			})
			h := startHost(t, dir, srv.URL, hostOptions{enableSkills: enabled})
			h.promptAndWaitRuns("first", "检查 Go 测试", 1)
			h.promptAndWaitRuns("invoke", "/skill:golang-testing 核对用例", 1)
			h.sendCommand("index", "/devflow knowledge", "go/fixture/SKILL.md")
		})
	}
}

func TestUntrustedProjectSkipsPiResources(t *testing.T) {
	dir := t.TempDir()
	preparePiResources(t, dir)
	srv := startMockLLM(t, func(_ int, req mockReq) sseReply {
		for _, name := range []string{"go/fixture/SKILL.md", "skill-config", "golang-testing"} {
			if strings.Contains(fmt.Sprint(req.Messages), name) {
				t.Errorf("untrusted project exposed %q", name)
			}
		}
		return sseReply{Text: "done"}
	})
	h := startHost(t, dir, srv.URL, hostOptions{enableSkills: true, untrusted: true})
	h.promptAndWaitRuns("untrusted", "检查 Go 测试", 1)
	h.sendCommand("blocked", "/devflow knowledge", "信任当前项目")
}
