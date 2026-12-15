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
	value, meta                   string
	staged                        bool
	role                          roles.Role
	label, hint, detail           string
	action, body, prompt, confirm string
}

const (
	actionsTab = iota
	tasksTab
	rolesTab
	projectTab
	skillsTab
	resumeTab
	tabCount
)

// Build controls from the same snapshot used by dispatch. Only read state here.
func (c *controller) panelSnapshot(ctx sdk.Context) (*controlPanel, policy.Config, error) {
	p := &controlPanel{theme: ctx.UITheme(), height: ctx.Height, project: filepath.Base(ctx.Cwd()), phase: queue.Phase("").Label()}
	p.empty[tasksTab] = "还没有任务。去操作页规划或派发任务。"
	p.empty[rolesTab] = "角色配置不可用"
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return nil, policy.Config{}, err
	}
	var cfg policy.Config
	var recent []state.RecentWorkflow
	if c.work != nil {
		p.setPlan(c.work.record.Plan)
		p.phase = c.work.phaseLabel()
		p.info = c.work.summary()
		if p.goal != "" {
			p.info += "\n目标  " + p.goal
		}
	}
	if !trusted {
		p.warning = "请先在 PiG 信任当前项目"
	} else {
		cfg, err = policy.Load(ctx.Cwd())
		if err != nil {
			p.warning = "配置异常 · " + err.Error()
		}
	}
	if p.warning == "" {
		if c.work == nil {
			if _, err := os.Lstat(filepath.Join(ctx.Cwd(), policy.Filename)); errors.Is(err, os.ErrNotExist) {
				p.add(actionsTab, panelItem{label: "初始化项目", hint: "创建配置，开启写入和进度保存", action: "init", confirm: "在当前项目创建配置并开放开发与文档写入？Shell 和提交仍需逐次确认。"})
			}
			if cfg.Persist {
				recent, err = state.RecentFor(ctx.Cwd())
				if err != nil {
					p.add(resumeTab, panelItem{label: "检查点读取失败", detail: err.Error()})
				}
			}
		}
		var key scope
		var active []string
		if c.work != nil {
			key, _, active, err = hostScope(ctx)
			if err != nil || !c.matches(key) || key.config != cfg.Fingerprint() {
				p.warning = "项目或宿主设置已变化。请恢复原设置或结束工作流。"
			}
			if c.work.broken {
				p.warning = "检查点异常，请重新打开项目并核对进度。"
			}
		} else {
			key = scope{cwd: ctx.Cwd(), config: cfg.Fingerprint(), provider: ctx.ModelProvider(), model: ctx.Model()}
			key.parent, err = ctx.GetSessionID()
			if err != nil {
				return nil, cfg, err
			}
			active, err = ctx.GetActiveTools()
			if err != nil {
				return nil, cfg, err
			}
		}
		if p.warning == "" {
			effective := c.effectiveConfig(key, cfg)
			if c.work != nil {
				effective = c.work.config
			}
			if key.model == "" {
				p.pending = true
				p.current = "请先在 PiG 选择模型，再派发任务。"
			} else {
				p.actions(c.work)
			}
			p.setRoles(effective, active, key.provider, key.model)
			p.resources(ctx.Cwd(), inventory(ctx), key.model != "")
			for i, item := range p.tabs[rolesTab] {
				before, after := cfg.Roles[item.role], effective.Roles[item.role]
				if before.Model != after.Model || before.Thinking != after.Thinking {
					p.tabs[rolesTab][i].staged = true
					p.tabs[rolesTab][i].detail += "\n保存范围  仅当前会话，尚未写入项目"
					p.staged = true
				}
			}
			if p.staged {
				p.roleMessage = "* 仅当前会话生效"
			}
			if cfg.Model != "" {
				p.roleMessage = "项目统一使用 " + cfg.Model
			}
		}
	}
	if p.warning != "" {
		p.info = p.warning + "\n" + p.info
		p.empty[rolesTab] = "暂时无法读取有效的角色设置"
	}
	if c.work != nil {
		notice := "结束当前工作流？关闭后无法再恢复这个检查点。"
		hint := "关闭后无法恢复此工作流"
		if c.work.broken {
			notice = "检查点异常。确认释放本次内存会话并保留上次磁盘记录？"
			hint = "释放会话，保留上次磁盘记录"
		}
		p.add(actionsTab, panelItem{label: "结束工作流", hint: hint, action: "reset", confirm: notice})
	}
	p.add(actionsTab, panelItem{label: "运行详情", hint: "查看 SoL 节省量、会话与日志位置", detail: p.diagnostics()})
	p.setRecent(recent, c.work != nil, cfg.Persist)
	if p.warning != "" && c.work == nil {
		p.empty[resumeTab] = "暂时无法读取检查点"
	}
	return p, cfg, nil
}

func (c *controller) openPanel(ctx sdk.Context) (string, string, error) {
	tab, index, message := actionsTab, -1, ""
	for {
		p, cfg, err := c.panelSnapshot(ctx)
		if err != nil {
			return "", "", err
		}
		p.tab = tab
		if index >= 0 {
			p.selected[tab] = max(0, min(index, len(p.tabs[tab])-1))
		}
		if message != "" {
			p.roleMessage = message
		}
		message = ""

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
			tab, index = p.tab, p.selected[p.tab]
			if tab != rolesTab || index >= len(p.tabs[rolesTab]) || p.locked || (choice == "s" && !p.staged) {
				return "", "", errors.New("角色选择无效")
			}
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
		tab, index = p.tab, p.selected[p.tab]
		if item.confirm != "" {
			yes, e := ctx.Confirm(item.label, item.confirm)
			if e != nil {
				return "", "", e
			}
			if yes != true {
				continue
			}
		}
		if item.prompt != "" {
			input, ok, e := ctx.Input(item.prompt, "")
			if e != nil {
				return "", "", e
			}
			if !ok {
				continue
			}
			value, _ := input.(string)
			item.body = strings.TrimSpace(value)
			if item.body == "" {
				continue
			}
		}
		return item.action, item.body, nil
	}
}

func (p *controlPanel) command(choice any) (panelItem, bool) {
	index := p.selected[p.tab]
	if index >= len(p.tabs[p.tab]) || choice != fmt.Sprintf("%d/%d", p.tab, index) {
		return panelItem{}, false
	}
	item := p.tabs[p.tab][index]
	return item, item.action != ""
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
		p.add(actionsTab, panelItem{label: "规划任务", hint: "先查看计划，再决定是否执行", action: "plan", prompt: "输入本次工作流的目标"})
		p.add(actionsTab, panelItem{label: "直接派发", hint: "自动选角，提交任务后立即执行", action: "auto", prompt: "输入一项任务"})
	} else {
		switch plan.Phase {
		case queue.Ready, queue.Paused:
			p.add(actionsTab, panelItem{label: "执行下一步", hint: "只执行当前步骤", action: "next"})
			p.add(actionsTab, panelItem{label: "执行剩余任务", hint: "连续执行，遇到阻塞时停止", action: "run"})
		case queue.Blocked:
			p.add(actionsTab, panelItem{label: "重试阻塞步骤", hint: "重试后继续执行剩余任务", action: "continue", confirm: "已核对这一步产生的改动，确认重试并继续队列？"})
		case queue.Unknown:
			p.add(actionsTab, panelItem{label: "核对后重试", hint: "结果未知，先确认之前的操作是否生效", action: "retry", body: "--confirm-unknown", confirm: "上次操作可能已生效。已核对工作树和外部系统，确认清除该角色的会话、重试并继续队列？"})
			return
		}
		p.add(actionsTab, panelItem{label: "重新规划", hint: "保留已完成步骤，调整剩余任务", action: "replan", prompt: "输入新的目标或限制"})
	}
	p.add(actionsTab, panelItem{label: "追加公共信息", hint: "各角色下次执行时接收", action: "share", prompt: "输入需要共享的事实或约束"})
}

var roleLabels = map[roles.Role]string{roles.Architect: "架构师", roles.Developer: "开发测试", roles.Docs: "文档提交"}

func (p *controlPanel) setRoles(cfg policy.Config, active []string, provider, model string) {
	for _, r := range []roles.Role{roles.Architect, roles.Developer, roles.Docs} {
		profile := cfg.Resolve(r, active, provider, model, "跟随宿主")
		if profile.Model == provider+"/" {
			profile.Model = "未选择模型"
		}
		source := "按角色配置"
		if cfg.Model != "" {
			source = "项目固定"
		} else if cfg.Roles[r].Model == "" {
			source = "跟随宿主"
		}
		gitEnabled, verify := gitAccess(cfg, active, r, profile)
		if gitEnabled {
			profile.Tools = append(profile.Tools, "flow_git")
		}
		if verify && r == roles.Docs {
			profile.Tools = append(profile.Tools, "flow_commit_verified")
		}
		tools := strings.Join(profile.Tools, " · ")
		if tools == "" {
			tools = "无工具"
		}
		info := fmt.Sprintf("%s  %s\n%s\n\n生效模型  %s\n模型来源  %s\n推理策略  %s\n可用工具  %s", roleLabels[r], r, r.Instruction(), profile.Model, source, thinkingLabel(cfg.Roles[r].Thinking), tools)
		if cfg.Model != "" {
			mapped := cfg.Roles[r].Model
			if mapped == "" {
				mapped = "跟随宿主"
			}
			info += "\n保留的角色模型  " + mapped
		}
		if r == roles.Docs && strings.Contains(tools, "bash") {
			scope := "指定文档"
			if verify {
				scope += "或当前工作流验收并核对的已跟踪文件"
			}
			info += "\n逐批确认后可提交" + scope + "。禁用通用命令。"
		}
		item := panelItem{role: r, label: roleLabels[r], value: profile.Model, meta: profile.Thinking, detail: info, hint: source}
		if !p.pending {
			item.action = string(r)
			item.prompt = "输入任务并派发给" + roleLabels[r]
		}
		p.add(rolesTab, item)
	}
}

func (p *controlPanel) setPlan(plan queue.Plan) {
	p.phase = plan.Phase.Label()
	p.goal = plan.Goal
	p.completed, p.total = plan.Index, len(plan.Tasks)
	p.pending = plan.Current() != nil
	p.locked = plan.Phase == queue.Unknown
	if p.total == 0 {
		return
	}
	if p.pending {
		p.current = fmt.Sprintf("第 %d 步  %s", plan.Index+1, plan.Current().Task)
	} else {
		p.current = plan.Goal
	}
	p.selected[tasksTab] = min(plan.Index, p.total-1)
	for i, t := range plan.Tasks {
		status := "未开始"
		switch {
		case plan.Phase == queue.Review:
			status = p.phase
		case i < plan.Index:
			status = queue.Done.Label()
		case i == plan.Index:
			status = p.phase
		}
		label := fmt.Sprintf("%02d  %s", i+1, roleLabels[t.Role])
		detail := fmt.Sprintf("第 %d 步  %s  ·  %s\n%s\n\n尝试次数  %d", i+1, roleLabels[t.Role], status, t.Task, t.Attempt)
		for _, field := range [][2]string{{"验收条件", t.Check}, {"要求回执", strings.Join(t.Require, ", ")}, {"执行回执", strings.Join(t.Evidence, ", ")}, {"结果摘要", t.Summary}} {
			if field[1] != "" {
				detail += "\n" + field[0] + "  " + field[1]
			}
		}
		if i == plan.Index && plan.Phase == queue.Ready {
			status = "下一步"
		}
		p.add(tasksTab, panelItem{role: t.Role, label: label, value: t.Task, meta: status, detail: detail, hint: t.Check})
	}
}

func (p *controlPanel) setRecent(rows []state.RecentWorkflow, busy, persist bool) {
	p.empty[resumeTab] = "当前项目没有可恢复的工作流"
	if !persist {
		p.empty[resumeTab] = "项目未开启进度保存"
	}
	if busy {
		p.empty[resumeTab] = "已有活动工作流。请在新会话里恢复其他记录。"
		return
	}
	for _, r := range rows {
		title := r.Title
		if title == "" {
			title = "未命名工作流"
		}
		phase := r.Phase.Label()
		if r.Total > 0 {
			phase += fmt.Sprintf(" %d/%d", r.Completed, r.Total)
		}
		detail := fmt.Sprintf("%s\n%s\n\n更新时间  %s\n恢复编号  %s", phase, title, r.Updated.Format("2006-01-02 15:04"), r.ID)
		p.add(resumeTab, panelItem{label: r.Updated.Format("01-02 15:04"), value: title, meta: phase, detail: detail, hint: r.ID, action: "resume", body: r.ID})
	}
}
