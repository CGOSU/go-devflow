package devflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/state"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

type panelItem struct {
	role                          roles.Role
	label, hint, detail           string
	action, body, prompt, confirm string
}

const (
	actionsTab = iota
	tasksTab
	rolesTab
	resumeTab
	tabCount
)

// The controller holds its dispatch gate while a panel is open. The overlay only
// selects a command. All mutations still go through the ordinary command path.
func (c *controller) openPanel(ctx sdk.Context) (string, string, error) {
	tab, index, message := actionsTab, 0, ""
	for {
		p := &controlPanel{tab: tab, theme: ctx.UITheme(), height: ctx.Height, project: filepath.Base(ctx.Cwd()), phase: "空闲", current: "选择操作开始工作流"}
		p.selected[rolesTab] = index
		trusted, err := ctx.IsProjectTrusted()
		if err != nil {
			return "", "", err
		}
		cfg := policy.Defaults()
		var recent []string
		if trusted {
			cfg, err = policy.Load(ctx.Cwd())
			if err != nil {
				p.current = "配置异常 · " + err.Error()
				p.info = p.current
				if c.work == nil {
					p.info += "\n请检查 .devflow.json"
				}
			} else {
				_, statErr := os.Lstat(filepath.Join(ctx.Cwd(), policy.Filename))
				if c.work == nil && errors.Is(statErr, os.ErrNotExist) {
					p.add(actionsTab, panelItem{label: "初始化项目", hint: "创建 .devflow.json，启用写入权限与持久化", action: "init", confirm: "在当前项目创建配置并开放开发与文档写入？Shell 和提交仍需逐次确认。"})
				}
				if cfg.Persist && c.work == nil {
					var readErr error
					recent, readErr = state.RecentFor(ctx.Cwd())
					if readErr != nil {
						p.add(resumeTab, panelItem{label: "检查点读取失败", detail: readErr.Error()})
					}
				}
			}
		} else {
			p.current = "请先在 PiG 信任当前项目"
		}
		if c.work != nil {
			p.info = c.work.flow.Status() + "\n" + c.work.record.ID
			if goal := c.work.record.Plan.Goal; goal != "" {
				p.info += "\n目标  " + goal
			}
			p.setPlan(c.work.record.Plan)
		}
		if trusted && err == nil {
			active, e := ctx.GetActiveTools()
			if e != nil {
				return "", "", e
			}
			if c.work != nil && c.work.broken {
				p.pending = true
			}
			parent, e := ctx.GetSessionID()
			if e != nil {
				return "", "", e
			}
			key := scope{parent: parent, cwd: ctx.Cwd(), config: cfg.Fingerprint()}
			effective := c.effectiveConfig(key, cfg)
			p.staged = effective.Fingerprint() != key.config
			if p.staged {
				p.roleMessage = "角色设置已暂存 · 按 s 保存到项目"
			}
			if message != "" {
				p.roleMessage = message
			}
			p.setRoles(effective, active, ctx.ModelProvider(), ctx.Model())
			for i, item := range p.tabs[rolesTab] {
				before, after := cfg.Roles[item.role], effective.Roles[item.role]
				if before.Model != after.Model || before.Thinking != after.Thinking {
					p.tabs[rolesTab][i].label = "* " + item.label
				}
			}
			p.actions(c.work)
		}
		if c.work != nil {
			notice := "结束当前工作流？关闭后无法再恢复这个检查点。"
			if c.work.broken {
				notice = "检查点异常。确认释放本次内存会话并保留上次磁盘记录？"
			}
			p.add(actionsTab, panelItem{label: "结束工作流", hint: "释放当前角色会话，保留磁盘记录", action: "reset", confirm: notice})
		}
		p.add(actionsTab, panelItem{label: "运行详情", hint: "查看角色游标、日志位置与工作流编号", detail: p.diagnostics()})
		p.setRecent(recent, c.work != nil, cfg.Persist)
		width := sdk.OverlayPercent(90)
		if ctx.Width() > 105 {
			width = sdk.OverlayCells(94)
		}
		options := sdk.RemoteOverlayOptions{Title: "DevFlow", Overlay: true, OverlayOptions: &sdk.OverlayOptions{Width: width, Anchor: "center"}}
		choice, err := ctx.Custom(p, options)
		if err != nil || choice == nil {
			return "", "", err
		}
		if choice == "m" || choice == "s" {
			tab, index = rolesTab, p.selected[rolesTab]
			message, err = c.editRole(ctx, p, options, cfg, p.tabs[rolesTab][index].role, choice == "s")
			if err != nil {
				return "", "", err
			}
			continue
		}
		item, ok := p.command(choice)
		if !ok {
			return "", "", errors.New("面板选择无效")
		}
		if item.confirm != "" {
			yes, e := ctx.Confirm(item.label, item.confirm)
			if e != nil || yes != true {
				return "", "", e
			}
		}
		if item.prompt != "" {
			input, ok, e := ctx.Input(item.prompt, "")
			if e != nil || !ok {
				return "", "", e
			}
			value, _ := input.(string)
			item.body = strings.TrimSpace(value)
			if item.body == "" {
				return "", "", nil
			}
		}
		return item.action, item.body, nil
	}
}

func (p *controlPanel) command(choice any) (panelItem, bool) {
	for tab, items := range p.tabs {
		for i, item := range items {
			if item.action != "" && choice == fmt.Sprintf("%d/%d", tab, i) {
				return item, true
			}
		}
	}
	return panelItem{}, false
}

func (p *controlPanel) add(tab int, item panelItem) { p.tabs[tab] = append(p.tabs[tab], item) }

func (p *controlPanel) actions(w *work) {
	if w != nil && w.broken {
		p.current = "检查点异常，请重新打开项目并核对持久状态"
		return
	}
	var plan queue.Plan
	if w != nil {
		plan = w.record.Plan
	}
	if plan.Current() == nil {
		p.add(actionsTab, panelItem{label: "规划任务", hint: "由架构师拆分步骤，核对后再执行", action: "plan", prompt: "输入本次工作流的目标"})
		p.add(actionsTab, panelItem{label: "直接派发", hint: "按任务内容选择角色并立即执行", action: "auto", prompt: "输入一项任务"})
	} else {
		switch plan.Phase {
		case queue.Ready, queue.Paused:
			p.add(actionsTab, panelItem{label: "执行下一步", hint: "完成当前任务后暂停", action: "next"})
			p.add(actionsTab, panelItem{label: "执行剩余任务", hint: "执行至结束或出现阻塞", action: "run"})
		case queue.Blocked:
			p.add(actionsTab, panelItem{label: "重试阻塞步骤", hint: "重试后继续执行剩余任务", action: "continue", confirm: "已核对这一步产生的改动，确认重试并继续队列？"})
		case queue.Unknown:
			p.add(actionsTab, panelItem{label: "核对后重试", hint: "结果未知，先确认之前的操作是否生效", action: "retry", body: "--confirm-unknown", confirm: "上次操作可能已生效。已核对工作树和外部系统，确认清除该角色的会话、重试并继续队列？"})
			return
		}
		p.add(actionsTab, panelItem{label: "重新规划", hint: "保留已完成步骤，调整剩余任务", action: "replan", prompt: "输入新的目标或限制"})
	}
	p.add(actionsTab, panelItem{label: "追加公共信息", hint: "各角色下次派发时接收新增内容", action: "share", prompt: "输入需要共享的事实或约束"})
}

var roleLabels = map[roles.Role]string{roles.Architect: "架构师", roles.Developer: "开发测试", roles.Docs: "文档提交"}

func (p *controlPanel) setRoles(cfg policy.Config, active []string, provider, model string) {
	for _, r := range []roles.Role{roles.Architect, roles.Developer, roles.Docs} {
		profile := cfg.Resolve(r, active, provider, model, "跟随宿主")
		if model == "" && profile.Model == provider+"/" {
			profile.Model = "未选择模型"
		}
		tools := strings.Join(profile.Tools, " · ")
		if tools == "" {
			tools = "无工具"
		}
		info := fmt.Sprintf("%s  %s\n%s\n模型  %s\n推理  %s\n工具  %s", roleLabels[r], r, r.Instruction(), profile.Model, profile.Thinking, tools)
		if cfg.Model != "" {
			mapped := cfg.Roles[r].Model
			if mapped == "" {
				mapped = "跟随宿主"
			}
			info += "\n项目固定模型优先。已保留的角色模型  " + mapped
		}
		if r == roles.Docs {
			info += "\n该角色的 bash 权限仅用于经确认的文档提交。"
		}
		item := panelItem{role: r, label: roleLabels[r] + "   " + profile.Thinking + "   " + profile.Model, hint: tools, detail: info}
		if !p.pending {
			item.action = string(r)
			item.prompt = "输入任务并派发给" + roleLabels[r]
		}
		p.add(rolesTab, item)
	}
}

func (p *controlPanel) setPlan(plan queue.Plan) {
	p.total, p.completed = len(plan.Tasks), plan.Index
	if p.total == 0 {
		return
	}
	p.phase = map[queue.Phase]string{queue.Ready: "待执行", queue.Paused: "已暂停", queue.Done: "已完成", queue.Blocked: "受阻", queue.Unknown: "结果未知", queue.Running: "执行中"}[plan.Phase]
	p.pending = plan.Current() != nil
	p.current = plan.Goal
	if p.pending {
		p.current = "当前  " + plan.Current().Task
	}
	if p.current == "" {
		p.current = plan.Tasks[p.total-1].Task
	}
	p.selected[tasksTab] = min(plan.Index, p.total-1)
	for i, t := range plan.Tasks {
		mark := "·"
		if i < plan.Index {
			mark = "✓"
		} else if i == plan.Index {
			mark = "→"
		}
		label := fmt.Sprintf("%s %02d  %s  %s", mark, i+1, roleLabels[t.Role], t.Task)
		detail := fmt.Sprintf("任务 %d  ·  %s  ·  已尝试 %d 次\n%s", i+1, roleLabels[t.Role], t.Attempt, t.Task)
		for _, field := range [][2]string{{"验收", t.Check}, {"要求回执", strings.Join(t.Require, ", ")}, {"执行回执", strings.Join(t.Evidence, ", ")}, {"摘要", t.Summary}} {
			if field[1] != "" {
				detail += "\n\n" + field[0] + "  " + field[1]
			}
		}
		p.add(tasksTab, panelItem{label: label, hint: t.Check, detail: detail})
	}
}

func (p *controlPanel) setRecent(rows []string, busy, persist bool) {
	p.empty[resumeTab] = "当前项目没有可恢复的工作流"
	if !persist {
		p.empty[resumeTab] = "项目未开启持久化"
	}
	if busy {
		p.empty[resumeTab] = "已有活动工作流，请在新会话中恢复其他记录"
		return
	}
	for _, row := range rows {
		id, summary, ok := strings.Cut(row, "  ")
		if ok {
			p.add(resumeTab, panelItem{label: summary + "  ·  " + id[:min(len(id), 8)], hint: id, action: "resume", body: id})
		}
	}
}
