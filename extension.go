// Package devflow is the PiG extension entry point. PiG owns model calls and transcripts.
package devflow

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/state"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const help = `DevFlow · /devflow init | panel | list | status | reset | stop
/devflow auto <任务> | architect <调查> | developer-test <开发> | docs-commit <文档>
/devflow project [configure] | skills [sync|ack] | memory <关键词> | knowledge <关键词>
/devflow share <公共信息> | plan <目标> | queue <JSON 数组> | run | next
/devflow resume <编号> | continue | retry --confirm-unknown | replan <新约束>`

type scope struct{ parent, cwd, provider, model, thinking, tools, config string }

type controller struct {
	bar          statusBar
	gate         sync.Mutex
	mu           sync.Mutex
	cancel       context.CancelFunc
	runtime      string
	scope        scope
	flow         *roles.Workflow
	work         *work
	draft        *roleDraft
	follow       roles.Role
	delegated    bool
	routeLog     *trace.Log
	skillPreview string
}

func Extension() *sdk.Extension {
	e := sdk.New("devflow")
	c := &controller{runtime: rand.Text()}
	c.bar.register(e)
	c.registerCoordinator(e)
	e.OnEvent("input", c.input)
	e.EntryRenderer(routeEntry, renderRouteEntry)
	e.Command("devflow", "角色会话、任务编排和检查点", func(ctx sdk.Context, args string) error {
		if err := c.command(ctx, args); err != nil {
			ctx.Notify("DevFlow · "+err.Error(), "error")
		}
		return nil
	})
	for _, event := range []string{"session_start", "session_tree", "session_shutdown"} {
		e.OnEvent(event, func(ctx sdk.Context, _ map[string]any) (any, error) {
			c.stop()
			c.gate.Lock()
			defer c.gate.Unlock()
			c.reset()
			c.draft = nil
			c.bar.reset(ctx)
			return nil, nil
		})
	}
	return e
}

func (c *controller) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
}

func (c *controller) reset() {
	if c.flow != nil {
		c.flow.Close()
	}
	if c.work != nil {
		c.work.release()
	}
	c.follow = ""
	c.skillPreview = ""
	c.flow = nil
	c.work = nil
}

func traceDir() string {
	dir := os.Getenv("DEVFLOW_TRACE_DIR")
	if filepath.IsAbs(dir) {
		return dir
	}
	return ""
}

func (c *controller) command(ctx sdk.Context, args string) error {
	action, body, _ := strings.Cut(strings.TrimSpace(args), " ")
	body = strings.TrimSpace(body)
	if action == "stop" || action == "pause" {
		c.stop()
		ctx.Notify("已请求停止，进行中的任务需核对结果", "info")
		return nil
	}
	if !c.gate.TryLock() {
		return roles.ErrBusy
	}
	defer c.gate.Unlock()
	return c.dispatch(ctx, action, body, trace.Event{Status: "command"}, func(answer string) { ctx.Notify(answer, "info") })
}

func (c *controller) dispatch(ctx sdk.Context, action, body string, route trace.Event, reply func(string)) error {
	if (action == "" || action == "panel") && ctx.Mode() == "tui" && ctx.HasUI() {
		var err error
		action, body, err = c.openPanel(ctx)
		if err != nil || action == "" {
			return err
		}
	} else if action == "panel" && ctx.Mode() == "rpc" {
		commands := []string{"status", "list"}
		if c.work != nil {
			switch c.work.record.Plan.Phase {
			case queue.Paused, queue.Ready:
				commands = append(commands, "next", "run")
			case queue.Blocked:
				commands = append(commands, "continue")
			}
		} else {
			commands = append(commands, "init")
		}
		val, ok, err := ctx.Select("DevFlow · 工作流", commands)
		if err != nil || !ok {
			return err
		}
		action, _ = val.(string)
		if !slices.Contains(commands, action) {
			return errors.New("未识别的面板操作")
		}
	}
	switch action {
	case "", "status", "panel":
		msg := help
		if c.work != nil {
			msg = c.work.status() + "\n" + help
		}
		ctx.Notify(msg, "info")
		return nil
	case "reset":
		message := "DevFlow 已清空当前工作流，旧检查点不再可恢复"
		if c.work != nil {
			if c.work.broken {
				message = "DevFlow 已清空当前工作流，请核对上次磁盘记录"
			}
			if err := c.work.retire(); err != nil {
				return err
			}
		}
		c.reset()
		c.bar.reset(ctx)
		ctx.Notify(message, "info")
		return nil
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return err
	}
	if !trusted {
		return errors.New("请先在 PiG 信任当前项目")
	}
	if action == "memory" || action == "knowledge" {
		return c.memoryCommand(ctx, action, body, reply)
	}
	if action == "skills" || action == "project" {
		return c.resources(ctx, action, body, reply)
	}
	if action == "list" {
		recent, err := state.RecentFor(ctx.Cwd())
		if err != nil {
			return err
		}
		rows := make([]string, 0, len(recent))
		for _, row := range recent {
			rows = append(rows, row.String())
		}
		if len(rows) == 0 {
			rows = []string{"没有可用检查点"}
		}
		ctx.Notify(strings.Join(rows, "\n")+"\n/devflow resume <编号>", "info")
		return nil
	}
	if action == "init" {
		if c.work != nil {
			if c.work.record.Plan.Current() == nil && !c.work.config.Persist && !c.work.broken {
				return errors.New("当前是内存会话。请先保留所需结论，用 /devflow reset 结束角色会话，再用 /devflow init 初始化。")
			}
			return errors.New("初始化前请先用 /devflow status 核对并结束当前工作流")
		}
		if err := policy.Init(ctx.Cwd()); err != nil {
			return err
		}
		ctx.Notify("已创建 .devflow.json，开发和文档按配置开放文件写入，Shell 和提交须逐次确认", "info")
		return nil
	}
	switch action {
	case "resume", "continue", "retry", "run", "next", "plan", "queue", "replan", "auto", "share":
	default:
		if roles.Role(action).Instruction() == "" {
			return errors.New(help)
		}
	}
	if body == "" && action != "run" && action != "next" && action != "continue" {
		return errors.New(help)
	}
	key, config, active, err := hostScope(ctx)
	if err != nil {
		return err
	}
	if action == "resume" && c.work != nil {
		return errors.New("已有活动工作流，不能覆盖")
	}
	if c.work == nil {
		id := ""
		if action == "resume" {
			id = body
		}
		w, err := newWork(ctx, key, c.effectiveConfig(key, config), active, c.runtime, id)
		if err != nil {
			return err
		}
		c.bar.attach(w)
		c.work = w
		c.flow = w.flow
		c.scope = key
	} else if !c.matches(key) {
		return errors.New("宿主范围或配置已变化，核对后使用 /devflow reset")
	} else {
		c.recordRoute(trace.Event{Event: "workflow.reused"})
	}
	w := c.work
	if action == "resume" {
		c.bar.update(ctx, w)
		ctx.Notify(w.status(), "info")
		return nil
	}
	run, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.cancel = cancel
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		c.cancel = nil
		c.mu.Unlock()
		c.bar.update(ctx, w)
	}()
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-run.Done():
		}
	}()
	if action == "plan" || action == "replan" || action == "auto" || roles.Role(action).Instruction() != "" {
		route.Event = "route.decision"
		route.Role = action
		w.log.Write(route)
	}
	err = w.handle(run, ctx, action, body, reply)
	if action != "share" {
		c.follow = ""
		p := w.record.Plan
		if err == nil && len(p.Tasks) == 1 && p.Tasks[0].Check == "" {
			role := p.Tasks[0].Role
			// Only the read-only architect may receive a short clarification.
			if p.Phase == queue.Done || (p.Phase == queue.Review && role == roles.Architect && w.children[role] != nil && !w.children[role].failedTool) {
				c.follow = role
			}
		}
	}
	return err
}

func hostScope(ctx sdk.Context) (scope, policy.Config, []string, error) {
	k := scope{cwd: ctx.Cwd()}
	config, err := policy.Load(k.cwd)
	if err != nil {
		return k, config, nil, err
	}
	k.config = config.Fingerprint()
	if k.parent, err = ctx.GetSessionID(); err != nil {
		return k, config, nil, err
	}
	info, err := ctx.GetModelInfo()
	if err != nil {
		return k, config, nil, err
	}
	if info == nil || info.ID == "" || k.parent == "" {
		return k, config, nil, errors.New("请先选择 PiG 模型并打开会话")
	}
	k.provider, k.model = info.Provider, info.ID
	if k.thinking, err = ctx.GetThinkingLevel(); err != nil {
		return k, config, nil, err
	}
	tools, err := ctx.GetActiveTools()
	if err != nil {
		return k, config, nil, err
	}
	active := slices.DeleteFunc(slices.Clone(tools), func(name string) bool { return name == dispatchTool })
	slices.Sort(active)
	k.tools = strings.Join(active, ",")
	return k, config, active, nil
}

func (w *work) handle(run context.Context, ctx sdk.Context, action, body string, reply func(string)) error {
	if w.broken {
		return errors.New("检查点异常，已停止。请重新打开项目核对持久状态")
	}
	plan := &w.record.Plan
	if action == "auto" {
		intent := queue.Route(body)
		switch {
		case intent.Continue:
			return errors.New("请用 /devflow status 核对队列后指定 run、next 或角色")
		case intent.Plan:
			action = "plan"
		default:
			action = string(intent.Role)
		}
	}
	switch action {
	case "share":
		if plan.Current() != nil && plan.Current().Check != "" {
			if err := w.flow.CheckSpace(len(body) + handoffBudget*(len(plan.Tasks)-plan.Index)); err != nil {
				return err
			}
		}
		if err := w.flow.Share(body); err != nil {
			return err
		}
		if err := w.save(ctx); err != nil {
			return err
		}
		ctx.Notify("公共信息已追加，各角色将收到增量", "info")
		return nil
	case "run", "next":
		if plan.Phase == queue.Paused {
			if err := plan.Continue(false); err != nil {
				return err
			}
		}
		if plan.Phase != queue.Ready {
			return errors.New("没有就绪任务，请查看 status")
		}
	case "continue", "retry":
		unknown := plan.Phase == queue.Unknown
		if action == "retry" && (!unknown || body != "--confirm-unknown") {
			return errors.New("仅未知结果使用 retry --confirm-unknown")
		}
		if err := plan.Continue(unknown && action == "retry"); err != nil {
			return err
		}
		if unknown {
			w.forget(plan.Current().Role)
		}
	case "plan", "replan", "queue":
		if plan.Current() != nil && (action != "replan" || plan.Phase == queue.Unknown) {
			return errors.New("当前队列尚未完成，请先处理或核对未知结果")
		}
		if action == "queue" {
			proposed, err := queue.Decode("", body)
			if err != nil {
				return err
			}
			if err := w.flow.CheckSpace(handoffBudget * len(proposed.Tasks)); err != nil {
				return err
			}
			*plan = proposed
			w.clarification = ""
			w.record.Brief = ""
		} else {
			if err := w.propose(run, ctx, body); err != nil {
				// Even a rejected proposal may have advanced the architect transcript.
				if saveErr := w.save(ctx); saveErr != nil {
					return saveErr
				}
				return err
			}
		}
		if err := w.save(ctx); err != nil {
			return err
		}
		reply(plan.Display() + "\n核对后用 /devflow next 执行一步，或用 /devflow run 执行剩余步骤。")
		return nil
	default:
		if plan.Current() != nil {
			return errors.New("当前工作流尚未完成，请查看 status")
		}
		role := roles.Role(action)
		if err := w.flow.CheckSpace(handoffBudget); err != nil {
			return err
		}
		one, err := queue.New("", []queue.Step{{Role: role, Task: body}})
		if err != nil {
			return err
		}
		*plan = one
	}
	answer, err := w.execute(run, ctx, action == "next")
	if answer != "" {
		reply(answer)
	}
	return err
}

func (c *controller) matches(key scope) bool { return c.flow != nil && c.scope == key }
