package devflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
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
	tabCount
)

func (c *controller) panelSnapshot(ctx sdk.Context) (*controlPanel, policy.Config, error) {
	p := &controlPanel{
		theme:   ctx.UITheme(),
		height:  ctx.Height,
		project: filepath.Base(ctx.Cwd()),
		phase:   "空闲",
	}
	p.empty[tasksTab] = "暂无活动工作流任务。复杂任务可由架构师调用 task_workflow(action=\"plan\") 创建。"
	p.empty[rolesTab] = "角色配置不可用"

	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return nil, policy.Config{}, err
	}
	cfg := policy.Defaults()
	if !trusted {
		p.warning = "请先在 PiG 信任当前项目"
	} else {
		cfg, err = policy.Load(ctx.Cwd())
		if err != nil {
			p.warning = "配置异常 · " + err.Error()
		}
	}

	c.mu.Lock()
	role := c.activeRole
	wf := c.wf.Clone()
	stopped := c.userStopRequested
	recovery := c.roleRecoveryPending
	idle := !c.agentActive
	hasHandoff := c.handoffPkg != nil
	c.mu.Unlock()

	p.info = c.statusSummary(ctx)
	if wf != nil {
		p.phase = wf.ProgressLabel(" ")
		p.goal = wf.Summary
		for _, t := range wf.Tasks {
			if t.Status == workflow.TaskSuperseded {
				continue
			}
			mark := "·"
			switch t.Status {
			case workflow.TaskCompleted:
				mark = "✓"
			case workflow.TaskInProgress:
				mark = "→"
			case workflow.TaskBlocked:
				mark = "!"
			}
			detail := fmt.Sprintf("%s · %s\n状态：%s\n任务：%s", t.ID, t.Role.Label(), t.Status, t.Task)
			if len(t.Acceptance) > 0 {
				detail += "\n验收：\n- " + strings.Join(t.Acceptance, "\n- ")
			}
			if t.Summary != "" {
				detail += "\n成果：" + t.Summary
			}
			if len(t.Verification) > 0 {
				detail += "\n验证：" + strings.Join(t.Verification, "；")
			}
			if t.BlockReason != "" {
				detail += "\n阻塞：" + t.BlockReason
			}
			p.add(tasksTab, panelItem{
				label:  fmt.Sprintf("%s %s · %s", mark, t.ID, t.Task),
				meta:   t.Role.Label(),
				hint:   t.Status,
				detail: detail,
			})
		}
	} else if role.Valid() {
		p.phase = role.Label()
	}

	if p.warning != "" {
		return p, cfg, nil
	}

	effective, err := c.effectiveConfig(ctx.Cwd())
	if err != nil {
		effective = cfg
	}
	info, _ := ctx.GetModelInfo()
	hostProvider, hostModel := "", ""
	if info != nil {
		hostProvider, hostModel = info.Provider, info.ID
	}
	hostThinking, _ := ctx.GetThinkingLevel()

	// Actions tab
	if hasHandoff {
		p.add(actionsTab, panelItem{label: "切换新会话（/devflow fresh）", meta: "交接已就绪", hint: "预览确认后将交接摘要带入新主会话", action: "fresh"})
	}
	if stopped && !wf.HasUnknownOutcome() {
		p.add(actionsTab, panelItem{label: "解除停止并继续", meta: "恢复执行", hint: "解除用户停止保护", action: "resume"})
	}
	if wf != nil && wf.Active() {
		if wf.HasUnknownOutcome() {
			p.add(actionsTab, panelItem{label: "确认核对后重试未知任务", meta: "需核对副作用", hint: "确认外部副作用无误后再重试", action: "retry", body: "--confirm-unknown", confirm: "确认已核对未知任务的副作用并重新排队？"})
		} else if !stopped && idle && (wf.Status == workflow.StatusPaused || wf.NextReadyTask() != nil || wf.Status == workflow.StatusReplanning) {
			p.add(actionsTab, panelItem{label: "恢复工作流", meta: wf.PhaseLabel(), hint: idleWorkflowHint(wf, false, recovery), action: "resume"})
		}
		p.add(actionsTab, panelItem{label: "停止自动执行", meta: "仅允许只读", hint: "激活停止保护", action: "stop"})
		p.add(actionsTab, panelItem{label: "取消当前工作流", meta: "结束队列", hint: "取消队列，不回滚已修改文件", action: "cancel", confirm: "确认取消当前工作流？"})
	}
	if _, err := os.Lstat(filepath.Join(ctx.Cwd(), policy.Filename)); errors.Is(err, os.ErrNotExist) {
		p.add(actionsTab, panelItem{label: "初始化 .devflow.json", meta: "可选", hint: "创建版本 2 配置文件（日常使用无需先初始化）", action: "init"})
	}
	if recovery {
		p.current = "职责恢复门已激活：请选择一个角色确认职责。"
	}
	statusMeta := effective.Mode()
	if badge := c.savings.label(); badge != "" {
		statusMeta = badge
	}
	p.add(actionsTab, panelItem{label: "运行状态与统计", meta: statusMeta, hint: "查看角色、工作流与省 Token 统计详情", detail: p.info})

	// Roles tab
	for _, r := range roles.All {
		prof := effective.Resolve(r, hostProvider, hostModel, hostThinking)
		raw := effective.Roles[r]
		saved := cfg.Roles[r]
		staged := raw.Model != saved.Model || raw.Thinking != saved.Thinking
		if staged {
			p.staged = true
		}
		meta := prof.Model
		if meta == "" {
			meta = "跟随宿主"
		}
		val := prof.Thinking
		if val == "" {
			val = "跟随宿主"
		}
		label := r.Label()
		if r == role {
			label += " ●"
		}
		p.add(rolesTab, panelItem{
			role:   r,
			label:  label,
			meta:   meta,
			value:  val,
			staged: staged,
			hint:   "Enter 切换到此角色 · m 配置模型与推理",
			detail: fmt.Sprintf("%s（%s）\n模型：%s\n推理：%s\n\n%s", r.Label(), r, meta, val, r.Instruction()),
			action: "role",
			body:   string(r),
		})
	}
	if p.staged {
		p.roleMessage = "* 仅当前会话生效，按 s 保存到 .devflow.json"
	} else if cfg.Model != "" {
		p.roleMessage = "项目统一模型：" + cfg.Model
	}

	p.resources(ctx.Cwd(), inventory(ctx), hostModel != "")
	return p, cfg, nil
}

func (p *controlPanel) add(tab int, item panelItem) {
	p.tabs[tab] = append(p.tabs[tab], item)
}

func (c *controller) openPanel(ctx sdk.Context) (string, string, error) {
	var tab int
	var selected [tabCount]int
	for {
		p, cfg, err := c.panelSnapshot(ctx)
		if err != nil {
			return "", "", err
		}
		p.tab = tab
		for i := range tabCount {
			if len(p.tabs[i]) > 0 {
				p.selected[i] = min(selected[i], len(p.tabs[i])-1)
			}
		}
		raw, err := ctx.Custom(p, nil)
		if err != nil {
			return "", "", err
		}
		tab, selected = p.tab, p.selected
		choice, _ := raw.(string)
		if choice == "" {
			return "", "", nil
		}
		if choice == "m" {
			item := p.tabs[rolesTab][p.selected[rolesTab]]
			if err := c.configureRole(ctx, p, cfg, item.role); err != nil {
				ctx.Notify("DevFlow · "+err.Error(), "error")
			}
			continue
		}
		if choice == "s" {
			if err := c.saveDraft(ctx, cfg); err != nil {
				ctx.Notify("DevFlow · "+err.Error(), "error")
			}
			continue
		}
		a, b, ok := strings.Cut(choice, "/")
		if !ok {
			return "", "", nil
		}
		ti, err1 := strconv.Atoi(a)
		ii, err2 := strconv.Atoi(b)
		if err1 != nil || err2 != nil || ti < 0 || ti >= tabCount || ii < 0 || ii >= len(p.tabs[ti]) {
			return "", "", nil
		}
		item := p.tabs[ti][ii]
		body := item.body
		if item.prompt != "" {
			val, ok, err := ctx.Input(item.prompt, "")
			text, _ := val.(string)
			if err != nil || !ok || strings.TrimSpace(text) == "" {
				continue
			}
			body = strings.TrimSpace(text)
		}
		if item.confirm != "" {
			ok, err := ctx.Confirm("DevFlow 确认", item.confirm)
			if err != nil || ok != true {
				continue
			}
		}
		return item.action, body, nil
	}
}

func (c *controller) configureRole(ctx sdk.Context, p *controlPanel, cfg policy.Config, r roles.Role) error {
	models, err := availableModels(ctx, cfg.Model)
	if err != nil {
		return err
	}
	effective, err := c.effectiveConfig(ctx.Cwd())
	if err != nil {
		return err
	}
	host := c.statusModelLabel(ctx)
	picker, err := newPicker(p, r.Label(), models, effective.Roles[r], host, cfg.Model)
	if err != nil {
		return err
	}
	raw, err := ctx.Custom(picker, nil)
	if err != nil || raw == nil {
		return err
	}
	mode, _ := raw.(string)
	if mode != "session" && mode != "save" {
		return nil
	}
	chosenLevel := ""
	if picker.levelIndex >= 0 && picker.levelIndex < len(picker.levels) {
		chosenLevel = picker.levels[picker.levelIndex]
	}
	choice := policy.Profile{Model: picker.chosen.id, Thinking: chosenLevel}
	if err := validateChoice(models, choice, host); err != nil {
		return err
	}
	next := effective
	next.Roles = make(map[roles.Role]policy.Profile, len(effective.Roles))
	for k, v := range effective.Roles {
		next.Roles[k] = v
	}
	next.Roles[r] = choice

	c.mu.Lock()
	c.draft = &roleDraft{cwd: ctx.Cwd(), fingerprint: cfg.Fingerprint(), config: next}
	c.mu.Unlock()

	if mode == "save" {
		return c.saveDraft(ctx, cfg)
	}
	ctx.Notify(fmt.Sprintf("已暂存 %s 模型设置（仅当前会话生效，按 s 保存到项目）", r.Label()), "info")
	return nil
}

func (c *controller) saveDraft(ctx sdk.Context, cfg policy.Config) error {
	c.mu.Lock()
	draft := c.draft
	c.mu.Unlock()
	if draft == nil {
		return errors.New("没有待保存的暂存修改")
	}
	if err := policy.SaveRoles(ctx.Cwd(), draft.fingerprint, draft.config); err != nil {
		return err
	}
	c.mu.Lock()
	c.draft = nil
	c.mu.Unlock()
	ctx.Notify("已保存角色配置到 .devflow.json", "info")
	return nil
}
