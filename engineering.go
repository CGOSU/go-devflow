package devflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"devflow/internal/project"
	"devflow/internal/roles"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// A source extension runs in a subprocess. Its own argv omits the PiG
// switches, so check the original arguments provided by the host too.
var skillsEnabled = sync.OnceValue(func() bool {
	if os.Getenv("DEVFLOW_SKILLS") == "off" || skillsDisabled(os.Args[1:]) {
		return false
	}
	path := os.Getenv("PIG_HARNESS_ARGV_FILE")
	if path == "" {
		return true
	}
	b, err := project.Read(filepath.Dir(path), filepath.Base(path), 4<<20)
	var args []string
	return err == nil && json.Unmarshal(b, &args) == nil && !skillsDisabled(args)
})

func skillsDisabled(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "-ns", "--no-skills":
			return true
		}
	}
	return false
}

// Register concrete files at startup and reload. PiG owns /skill: commands,
// prompt formatting and the expansion of an explicitly invoked skill.
func (c *controller) discoverSkills(ctx sdk.Context, _ map[string]any) (any, error) {
	if !skillsEnabled() {
		return nil, nil
	}
	if trusted, err := ctx.IsProjectTrusted(); err != nil || !trusted {
		return nil, nil
	}
	options, err := ctx.GetSystemPromptOptions()
	if err != nil {
		return nil, err
	}
	loaded := make(map[string]bool, len(options.Skills))
	for _, s := range options.Skills {
		loaded[s.Name] = true
	}
	inv := project.Discover(ctx.Cwd(), nil, true)
	c.mu.Lock()
	c.skillCatalog = inv.Catalog
	c.mu.Unlock()
	var paths []string
	for _, s := range inv.Skills {
		if !loaded[s.Name] && s.Description != "" {
			paths = append(paths, s.Path)
		}
	}
	return map[string]any{"skillPaths": paths}, nil
}

func inventory(ctx sdk.Context) project.Inventory {
	if !skillsEnabled() {
		return project.Discover(ctx.Cwd(), nil, false)
	}
	var skills []project.Skill
	if opts, err := ctx.GetSystemPromptOptions(); err == nil {
		for _, item := range opts.Skills {
			if item.DisableModelInvocation || !filepath.IsAbs(item.FilePath) {
				continue
			}
			if s, ok := project.LocalSkill(filepath.Dir(item.FilePath), filepath.Base(item.FilePath), "PiG"); ok && s.Name == item.Name {
				skills = append(skills, s)
			}
		}
	}
	return project.Discover(ctx.Cwd(), skills, true)
}

// Only recommend skills the host actually exposes for this turn. Avoid a
// second directory scan or adding the host's skill descriptions twice.
func promptSkills(options map[string]any) []project.Skill {
	if !skillsEnabled() {
		return nil
	}
	var skills []project.Skill
	items, _ := options["skills"].([]any)
	for _, item := range items {
		meta, _ := item.(map[string]any)
		name, _ := meta["name"].(string)
		if meta["disableModelInvocation"] != true {
			skills = append(skills, project.Skill{Name: name})
		}
	}
	return skills
}

func projectContextBrief(inv project.Inventory, role roles.Role, task string) string {
	var lines []string
	if len(inv.Rules) > 0 {
		lines = append(lines, "项目协作约定："+strings.Join(inv.Rules, "、"))
	}
	if len(inv.Memory) > 0 {
		lines = append(lines, "项目记忆："+strings.Join(inv.Memory, "、"))
	}
	if len(inv.Languages) > 0 {
		lines = append(lines, "技术栈："+strings.Join(inv.Languages, "、"))
	}
	var tasks []string
	for _, name := range inv.TaskNames() {
		base, _, _ := strings.Cut(name, ":")
		if slices.Contains([]string{"dev", "build", "check", "test", "lint", "typecheck", "fmt", "fix"}, base) {
			tasks = append(tasks, name)
		}
	}
	if len(tasks) > 0 {
		lines = append(lines, "本地声明的 mise run 任务（按影响范围优先使用增量检查）："+strings.Join(tasks, "、"))
	}
	r := role
	if !r.Valid() {
		r = roles.Developer
	}
	var skills []string
	for _, s := range inv.Select(r, task) {
		skills = append(skills, s.Name)
	}
	if len(skills) > 0 {
		lines = append(lines, "本轮建议按需查阅的技能："+strings.Join(skills, "、"))
	}
	if len(lines) == 0 {
		return ""
	}
	return "【项目工程信息（按需 read 核实，不扩大权限）】\n" + strings.Join(lines, "\n")
}
