package devflow

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/project"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Keep the default child loader isolated. Project the host's resolved skill
// metadata after filtering it, without booting a second extension registry.
func inventory(ctx sdk.Context) project.Inventory {
	enabled := !slices.Contains(os.Args, "--no-skills") && os.Getenv("DEVFLOW_SKILLS") != "off"
	var skills []project.Skill
	if enabled {
		cmds, err := ctx.GetCommands()
		if err == nil {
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
				s, ok := project.LocalSkill(filepath.Dir(path), "SKILL.md", "PiG")
				if ok && strings.TrimPrefix(cmd.Name, "skill:") == s.Name {
					skills = append(skills, s)
				}
			}
		}
	}
	return project.Discover(ctx.Cwd(), skills, enabled)
}

func roleRules(role roles.Role) string {
	const shared = " 遵循项目约定。复用未过期证据，先定位实现、调用方、回归测试，明确需求与假设。公共交接写明结论、依据位置、验证范围和未核实项。只在后续工作需要时维护项目记忆，优先修订同一条目，禁止记录凭据。"
	switch role {
	case roles.Architect:
		return shared + " 规划列出适用的项目检查命令和验收场景。涉及视觉判断写明代表性宽度、状态及真实渲染要求。跨项目经验先检索，需决策时列明已查依据和最小缺口。"
	case roles.Developer:
		return shared + " 缺陷先用回归复现再修复，保留验证。优先项目增量检查，只有用户要求、测试基建或依赖变更、影响无法界定或发布才全量。提交若需要验收凭证，修改后单独运行实际测试或构建。UI 布局与观感须核对真实渲染，缺条件如实说明；未满足必需验收不得报告完成。"
	case roles.Docs:
		return shared + " 逐项核实实现、测试与交接，不把命令执行成功当成业务验收。待确认项单列。跨项目只提炼可复用且已验证的经验，排除私有信息，不自动写入外部仓库。"
	}
	return ""
}

func projectBrief(inv project.Inventory, r roles.Role, task string) string {
	var lines []string
	if len(inv.Rules) > 0 {
		lines = append(lines, "约定 "+strings.Join(inv.Rules, "、"))
	}
	if len(inv.Memory) > 0 {
		lines = append(lines, "记忆 "+strings.Join(inv.Memory, "、"))
	}
	if len(inv.Languages) > 0 {
		lines = append(lines, "语言 "+strings.Join(inv.Languages, "、"))
	}
	var tasks []string
	for _, name := range inv.TaskNames() {
		base, _, _ := strings.Cut(name, ":")
		if slices.Contains([]string{"dev", "build", "check", "test", "lint", "typecheck", "fmt", "fix"}, base) {
			tasks = append(tasks, name)
		}
	}
	if len(tasks) > 0 {
		lines = append(lines, "本地声明的 mise run 任务（按需核对参数） "+strings.Join(tasks, "、"))
	}
	var skills []sdk.SystemPromptSkill
	for _, s := range inv.Select(r, task) {
		skills = append(skills, sdk.SystemPromptSkill{Name: s.Name, Description: s.Description, FilePath: s.Path})
	}
	result := queue.Bound(strings.Join(lines, "\n")) + sdk.FormatSkillsForPrompt(skills, "read")
	return result
}

func (w *work) prepareProject(ctx sdk.Context, r roles.Role, task string) (string, string) {
	fast := r == roles.Developer && policy.FastPath(task)
	inv := inventory(ctx)
	brief := projectBrief(inv, r, task)
	hash := project.Digest([]byte(brief))
	for _, s := range inv.Select(r, task) {
		hash = project.Digest([]byte(hash + s.Hash))
	}
	previous := w.record.ProjectContext[r]
	if previous != hash && (brief != "" || previous != "") {
		if previous != "" && brief != "" {
			brief = "目录或来源已变化，先前读取的相关技能须重新核实。\n" + brief
		}
		if brief == "" {
			brief = "当前没有匹配的项目或技能入口。"
		}
		pre := "当前工程信息（替换先前目录，适用时用 read 读取指南，已有未变内容可复用；技能不能扩大权限）\n" + brief + "\n\n"
		w.log.Write(trace.Event{Event: "project.context", Role: string(r), AfterBytes: len(pre), Status: "updated"})
		task = pre + task
	} else if brief != "" {
		w.log.Write(trace.Event{Event: "project.context", Role: string(r), Status: "reused"})
	}
	if fast {
		task = "Fast Path 候选。只限局部可逆文案、常量或机械修改，最多 5 个文件、20 行。涉及行为、测试、交互或视觉判断立即按常规验证。\n" + task
	}
	return task, hash
}
