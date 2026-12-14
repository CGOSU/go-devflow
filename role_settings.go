package devflow

import (
	"errors"
	"maps"
	"os"
	"path/filepath"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// A session draft never broadens tools or follows the user into another project.
type roleDraft struct {
	parent, dir, base string
	cfg               policy.Config
}

func (c *controller) effectiveConfig(k scope, disk policy.Config) policy.Config {
	d := c.draft
	if d != nil && d.parent == k.parent && d.dir == k.cwd && d.base == k.config {
		return d.cfg
	}
	return disk
}

func (c *controller) editRole(ctx sdk.Context, p *controlPanel, options sdk.RemoteOverlayOptions, disk policy.Config, role roles.Role, save bool) (string, error) {
	if c.work != nil && (c.work.broken || c.work.record.Plan.Phase == queue.Unknown) {
		return "请先核对异常或未知结果，再调整角色配置", nil
	}
	parent, err := ctx.GetSessionID()
	if err != nil {
		return "", err
	}
	key := scope{cwd: ctx.Cwd(), parent: parent, config: disk.Fingerprint()}
	cfg := c.effectiveConfig(key, disk)
	cfg.Roles = maps.Clone(cfg.Roles)
	host := ctx.ModelProvider() + "/" + ctx.Model()
	if !save {
		models, err := availableModels(ctx, cfg.Model)
		if err != nil {
			return "", err
		}
		picker, err := newPicker(p, roleLabels[role], models, cfg.Roles[role], host, cfg.Model)
		if err != nil {
			return "", err
		}
		choice, err := ctx.Custom(picker, options)
		if err != nil || choice == nil {
			return "", err
		}
		if choice != "session" && choice != "save" {
			return "", errors.New("无效角色配置操作")
		}
		cfg.Roles[role] = picker.selection()
		save = choice == "save"
	}
	if save {
		text := "将角色模型和推理等级写入 .devflow.json。"
		if cfg.Model != "" {
			text += "\n项目固定模型 " + cleanLine(cfg.Model) + " 仍优先，角色模型映射仅保留。"
		}
		if _, err := os.Lstat(filepath.Join(key.cwd, policy.Filename)); errors.Is(err, os.ErrNotExist) {
			text += "\n将创建只读、内存模式的项目配置。需要写入和持久化时，请先取消并初始化项目。"
		}
		for _, r := range []roles.Role{roles.Architect, roles.Developer, roles.Docs} {
			from, to := disk.Roles[r], cfg.Roles[r]
			if from.Model == to.Model && from.Thinking == to.Thinking {
				continue
			}
			label := to.Model
			if label == "" {
				label = "跟随宿主"
			}
			text += "\n" + roleLabels[r] + " · " + cleanLine(label) + " · " + thinkingLabel(to.Thinking)
		}
		ok, err := ctx.Confirm("保存角色设置到项目？", text)
		if err != nil || ok != true {
			return "", err
		}
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return "", err
	}
	current, err := ctx.GetSessionID()
	if err != nil {
		return "", err
	}
	if !trusted || current != parent || ctx.Cwd() != key.cwd || host != ctx.ModelProvider()+"/"+ctx.Model() {
		return "", errors.New("宿主范围已改变，请重新打开面板")
	}
	fresh, err := policy.Load(key.cwd)
	if err != nil {
		return "", err
	}
	if fresh.Fingerprint() != key.config {
		return "", errors.New("项目配置已变化，请重新打开面板")
	}
	if c.work != nil {
		k, _, _, err := hostScope(ctx)
		if err != nil {
			return "", err
		}
		if !c.matches(k) || k.config != key.config {
			return "", errors.New("当前工作流与宿主或项目配置不匹配")
		}
	}
	models, err := availableModels(ctx, cfg.Model)
	if err != nil {
		return "", err
	}
	for r, next := range cfg.Roles {
		prev := disk.Roles[r]
		if next.Model != prev.Model || next.Thinking != prev.Thinking {
			if err := validateChoice(models, next, host); err != nil {
				return "", err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	message := "角色设置已暂存 · 按 s 保存到项目"
	if save {
		if err := policy.SaveRoles(key.cwd, key.config, cfg); err != nil {
			return "", err
		}
		key.config = cfg.Fingerprint()
		message = "已保存角色设置 · 下次派发生效"
	}
	c.draft = nil
	if !save {
		if cfg.Fingerprint() != key.config {
			c.draft = &roleDraft{parent, key.cwd, key.config, cfg}
		} else {
			message = "已恢复项目配置"
		}
	}
	if c.work != nil {
		w := c.work
		w.updateProfiles(cfg, key.config)
		c.scope = w.key
		if err := w.save(ctx); err != nil {
			return "", err
		}
		w.log.Write(trace.Event{Event: "workflow.profile_changed", Profile: w.record.Scope})
	}
	if cfg.Model != "" {
		message += " · 项目固定模型仍优先"
	}
	return message, nil
}

func (w *work) updateProfiles(next policy.Config, diskHash string) {
	for r := range next.Roles {
		model := func(cfg policy.Config) string {
			return cfg.Resolve(r, w.active, w.key.provider, w.key.model, w.key.thinking).Model
		}
		// Never forward the previous model's private transcript to a new model.
		if model(next) != model(w.config) {
			w.forget(r)
		}
	}
	w.config = next
	w.key.config = diskHash
	w.record.Scope = w.key.signature()
}
