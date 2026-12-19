package devflow

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/project"
	"devflow/internal/roles"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func inventory(ctx sdk.Context) project.Inventory {
	enabled := !slices.Contains(os.Args, "--no-skills") && os.Getenv("DEVFLOW_SKILLS") != "off"
	var skills []project.Skill
	if enabled {
		if cmds, err := ctx.GetCommands(); err == nil {
			for _, cmd := range cmds {
				if cmd.Source != "skill" {
					continue
				}
				path := cmd.SourceInfo.Path
				if filepath.Base(path) != "SKILL.md" {
					path = filepath.Join(cmd.SourceInfo.BaseDir, "SKILL.md")
				}
				if !filepath.IsAbs(path) {
					continue
				}
				if s, ok := project.LocalSkill(filepath.Dir(path), "SKILL.md", "PiG"); ok && strings.TrimPrefix(cmd.Name, "skill:") == s.Name {
					skills = append(skills, s)
				}
			}
		}
	}
	return project.Discover(ctx.Cwd(), skills, enabled)
}

func (c *controller) projectContextBrief(ctx sdk.Context, role roles.Role) string {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return ""
	}
	inv := inventory(ctx)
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
	var skills []sdk.SystemPromptSkill
	for _, s := range inv.Select(r, "") {
		skills = append(skills, sdk.SystemPromptSkill{Name: s.Name, Description: s.Description, FilePath: s.Path})
	}
	body := strings.Join(lines, "\n") + sdk.FormatSkillsForPrompt(skills, "read")
	if strings.TrimSpace(body) == "" {
		return ""
	}
	return "【项目工程信息（按需 read 核实，不扩大权限）】\n" + strings.TrimSpace(body)
}
