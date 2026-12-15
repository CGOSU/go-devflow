package devflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/project"
	"devflow/internal/roles"
	"devflow/internal/state"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

type skillReport struct {
	inv     project.Inventory
	lines   []string
	digest  string
	entries map[string]string
	problem error
}

func inspectSkills(cwd string, inv project.Inventory) skillReport {
	r := skillReport{inv: inv, entries: inv.Entries()}
	if inv.Problem != "" {
		r.problem = errors.New(inv.Problem)
		return r
	}
	old, err := state.PreviousSkills(cwd)
	if err != nil {
		r.problem = err
		return r
	}
	for _, item := range inv.Catalog.Resources {
		if !item.Matches(inv.Project) {
			continue
		}
		status := "扩展待核验"
		if item.Kind == "skill" {
			var matches []string
			for _, s := range inv.Skills {
				if item.Contains(s.Name) {
					matches = append(matches, s.Name)
				}
			}
			status = "未发现匹配技能"
			if len(matches) > 0 {
				status = strings.Join(matches, "、")
			}
		} else {
			switch item.ID {
			case "pi-token-speed", "pi-devflow", "sol-pi":
				status = "Go 版提供对应能力，按实际配置启用"
			case "pi-mcp-adapter":
				status = "按宿主 MCP 配置核对"
			}
		}
		kind := "可选"
		if item.Required {
			kind = "必需"
		}
		r.lines = append(r.lines, fmt.Sprintf("%s · %s · %s", item.ID, kind, status))
	}
	if old == nil {
		r.lines = append(r.lines, "首次比对，尚未确认基准")
	}
	var delta []string
	for k, v := range r.entries {
		if prev, ok := old[k]; !ok {
			delta = append(delta, "新增 "+k)
		} else if prev != v {
			delta = append(delta, "变更 "+k+"  "+versionLabel(prev)+" → "+versionLabel(v))
		}
	}
	for k := range old {
		if _, ok := r.entries[k]; !ok {
			delta = append(delta, "不再列出 "+k+"（保留本地资源）")
		}
	}
	slices.Sort(delta)
	if len(delta) == 0 {
		delta = append(delta, "与已确认基准一致")
	}
	r.lines = append(r.lines, delta...)
	raw, _ := json.Marshal([]any{cwd, old, r.entries})
	r.digest = project.Digest(raw)
	return r
}

func versionLabel(value string) string {
	parts := strings.Fields(value)
	for i, s := range parts {
		if len(s) == 64 {
			parts[i] = s[:8]
		}
	}
	return strings.Join(parts, " ")
}

func (r skillReport) text() string {
	lines := []string{"本地技能 · 未查询远程版本"}
	for _, s := range r.inv.Skills {
		lines = append(lines, s.Name+" · "+s.Source)
	}
	if r.problem != nil {
		return strings.Join(append(lines, r.problem.Error()), "\n")
	}
	lines = append(lines, r.inv.Warnings...)
	lines = append(lines, r.lines...)
	return strings.Join(lines, "\n")
}

func (c *controller) resources(ctx sdk.Context, action, body string, reply func(string)) error {
	inv := inventory(ctx)
	if action == "project" && body == "" {
		reply(projectStatus(inv))
		return nil
	}
	report := inspectSkills(ctx.Cwd(), inv)
	if action == "skills" && body == "" {
		c.skillPreview = report.digest
		reply(report.text())
		return nil
	}
	if report.problem != nil {
		return report.problem
	}
	switch {
	case action == "skills" && body == "ack":
		if c.skillPreview == "" || c.skillPreview != report.digest {
			return errors.New("先用 /devflow skills 查看当前差异，变更后须重新查看")
		}
		if err := state.SaveSkills(ctx.Cwd(), report.entries); err != nil {
			return err
		}
		c.skillPreview = ""
		reply("已记录当前目录的比对基准，未安装或移除资源")
		return nil
	case action == "skills" && body == "sync":
		guide := filepath.Join(filepath.Dir(inv.Guide), "references/sync.md")
		if _, err := project.Read(filepath.Dir(inv.Guide), "references/sync.md", 256<<10); err != nil {
			return errors.New("未找到同步指南")
		}
		goal := "只读核对本地项目和技能差异。先读取 " + inv.Guide + " 和 " + guide + "，分清已有、待核验、排除、可复用和缺失项。仅报告建议、来源、范围与副作用，不联网、不安装、不代用户确认。\n" + report.text()
		return c.dispatch(ctx, string(roles.Architect), goal, trace.Event{Status: "sync"}, reply)
	case action == "project" && body == "configure":
		goal := "配置当前项目。先用 read 阅读用户级 " + inv.Guide + " 和相关项目、语言指南，核实已有入口和调用方。按范围规划 mise 任务、手填配置、协作约定与匹配技能。每个执行步骤写明指南位置、验证和权限限制。保留已有设置与筛选，不输出配置值，不安装扩展、不更改全局资源。涉及外部来源或写入受保护文件须列出待确认项。\n" + projectStatus(inv)
		return c.dispatch(ctx, "plan", goal, trace.Event{Status: "configure"}, reply)
	default:
		return errors.New("使用 /devflow project [configure] 或 /devflow skills [sync|ack]")
	}
}

func projectStatus(inv project.Inventory) string {
	lines := []string{"工程检查 · 仅核对本地文件", inv.Summary()}
	if len(inv.Rules) == 0 {
		lines = append(lines, "未发现根目录协作指南")
	}
	if len(inv.Tasks) == 0 {
		lines = append(lines, "未识别到本地 mise 任务，需核对上级配置和文件任务")
	}
	if len(inv.Tasks) > 0 {
		var missing, public []string
		for _, task := range []string{"fmt", "lint", "fix", "test"} {
			if _, ok := inv.Tasks[task]; !ok {
				missing = append(missing, task)
			}
		}
		for _, task := range inv.TaskNames() {
			if !inv.Tasks[task].Hide && task != "dev" && task != "build" {
				public = append(public, task)
			}
		}
		if len(missing) > 0 {
			lines = append(lines, "未识别的标准检查入口  "+strings.Join(missing, "、"))
		}
		if len(public) > 0 {
			lines = append(lines, "其他公开任务，核对项目例外  "+strings.Join(public, "、"))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(inv.Modules)) {
		lines = append(lines, name+" · "+inv.Modules[name])
	}
	if inv.Problem != "" {
		lines = append(lines, inv.Problem)
	}
	return strings.Join(lines, "\n")
}

func (p *controlPanel) resources(cwd string, inv project.Inventory, model bool) {
	report := inspectSkills(cwd, inv)
	p.add(projectTab, panelItem{label: "工程检查", meta: strings.Join(inv.Languages, " · "), hint: "只读查看工程入口和项目约定", detail: projectStatus(inv)})
	p.add(projectTab, panelItem{label: "项目记忆", meta: fmt.Sprintf("%d 份", len(inv.Memory)), hint: "按关键词查阅本地记忆", detail: strings.Join(inv.Memory, "\n"), action: "memory", prompt: "输入项目记忆关键词"})
	p.add(projectTab, panelItem{label: "知识库", meta: knowledgeStatus(), hint: "只读查询已核实来源的本地条目", action: "knowledge", prompt: "输入知识库关键词"})
	if model && !p.pending && inv.Guide != "" {
		p.add(projectTab, panelItem{label: "配置项目", meta: "生成待审计划", hint: "调用架构师，待确认后执行", action: "project", body: "configure", confirm: "读取 skill-config 并调用架构师规划项目配置？"})
	}
	for _, name := range inv.TaskNames() {
		t := inv.Tasks[name]
		label := "公开"
		if t.Hide {
			label = "隐藏"
		}
		p.add(projectTab, panelItem{label: "mise run " + name, meta: label, hint: "仅显示本地定义，不执行任务", detail: "mise run " + name + "\n" + label + "任务，运行前核对项目参数和授权。"})
	}
	p.add(skillsTab, panelItem{label: "清单差异", meta: fmt.Sprintf("%d 个入口", len(inv.Skills)), hint: "Enter 查看比对结果，d 预览", action: "skills", detail: report.text()})
	if report.problem == nil {
		if model && !p.pending {
			p.add(skillsTab, panelItem{label: "同步检查", meta: "只读调查", hint: "派发架构师核对差异和适用范围", action: "skills", body: "sync", confirm: "调用架构师进行只读核查？不会安装或卸载。"})
		}
		p.add(skillsTab, panelItem{label: "确认基准", meta: "本机记录", hint: "先执行清单差异，再确认已查看", action: "skills", body: "ack", confirm: "仅记录已查看的比对基准？"})
	} else {
		p.add(skillsTab, panelItem{label: "清单不可用", meta: "查看原因", detail: report.problem.Error(), hint: report.problem.Error()})
	}
	for _, s := range inv.Skills {
		var names []string
		for _, r := range []roles.Role{roles.Architect, roles.Developer, roles.Docs} {
			if inv.Allowed(s, r) {
				names = append(names, roleLabels[r])
			}
		}
		label := strings.Join(names, "、")
		if label == "" {
			label = "当前不匹配"
		}
		p.add(skillsTab, panelItem{label: s.Name, meta: s.Source, hint: label, detail: s.Name + "\n候选角色  " + label + "\n" + s.Description + "\n" + s.Path})
	}
}
