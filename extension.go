// Package devflow is a PiG extension. Only explicit /devflow commands dispatch work.
package devflow

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"devflow/internal/roles"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const help = "/devflow <architect|developer-test|docs-commit> <任务> · /devflow share <公共信息> · /devflow status · /devflow reset"

type scope struct{ parent, cwd, provider, model, thinking, tools string }

type controller struct {
	mu      sync.Mutex
	runtime string
	scope   scope
	flow    *roles.Workflow
}

func Extension() *sdk.Extension {
	e := sdk.New("devflow")
	c := &controller{runtime: rand.Text()}
	e.Command("devflow", "按角色复用只读会话和公共信息", c.command)
	for _, event := range []string{"session_start", "session_tree", "session_shutdown"} {
		e.OnEvent(event, func(_ sdk.Context, _ map[string]any) (any, error) { c.reset(); return nil, nil })
	}
	return e
}

func (c *controller) reset() {
	c.mu.Lock()
	old := c.flow
	c.flow = nil
	c.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

func (c *controller) workflow(key scope) (*roles.Workflow, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flow == nil {
		dir := os.Getenv("DEVFLOW_TRACE_DIR")
		if !filepath.IsAbs(dir) {
			dir = ""
		}
		c.scope = key
		c.flow = roles.New(trace.New(dir, c.runtime))
	} else if c.scope != key {
		return nil, errors.New("父会话、模型或工具范围已变化，请先 /devflow reset")
	}
	return c.flow, nil
}

func (c *controller) command(ctx sdk.Context, args string) error {
	action, body, _ := strings.Cut(strings.TrimSpace(args), " ")
	body = strings.TrimSpace(body)
	role := roles.Role(action)
	switch action {
	case "reset":
		c.reset()
		ctx.Notify("DevFlow 已清空角色会话和共享内容", "info")
		return nil
	case "status", "":
		c.mu.Lock()
		flow := c.flow
		c.mu.Unlock()
		msg := help
		if flow != nil {
			msg = flow.Status() + "\n" + help
		}
		ctx.Notify(msg, "info")
		return nil
	case "share":
	default:
		if role.Instruction() == "" {
			return errors.New(help)
		}
	}
	if body == "" {
		return errors.New(help)
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return err
	}
	if !trusted {
		return errors.New("DevFlow 仅在已信任的项目运行")
	}
	parent, err := ctx.GetSessionID()
	if err != nil {
		return err
	}
	info, err := ctx.GetModelInfo()
	if err != nil {
		return err
	}
	if info == nil || info.ID == "" || parent == "" {
		return errors.New("请先选择 PiG 模型并打开会话")
	}
	level, err := ctx.GetThinkingLevel()
	if err != nil {
		return err
	}
	active, err := ctx.GetActiveTools()
	if err != nil {
		return err
	}
	allowed := readTools(active)
	key := scope{parent, ctx.Cwd(), info.Provider, info.ID, level, strings.Join(allowed, ",")}
	flow, err := c.workflow(key)
	if err != nil {
		return err
	}
	if action == "share" {
		if err := flow.Share(body); err != nil {
			return err
		}
		ctx.Notify("公共信息已追加，各角色将在下次执行时收到增量", "info")
		return nil
	}
	run, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-run.Done():
		}
	}()
	answer, err := flow.Run(run, role, body, func(r roles.Role, log *trace.Log) (roles.Session, error) {
		model, err := ctx.ModelRegistry().Find(key.provider, key.model)
		if err != nil {
			return nil, err
		}
		if model == nil {
			return nil, errors.New("当前模型不可用")
		}
		return openChild(ctx, r, key, model, allowed, log)
	})
	if err != nil {
		return err
	}
	ctx.Notify(fmt.Sprintf("[%s] %s", role, answer), "info")
	return nil
}

func readTools(active []string) []string {
	tools := []string{}
	for _, name := range []string{"read", "grep", "find", "ls"} {
		if slices.Contains(active, name) {
			tools = append(tools, name)
		}
	}
	return tools
}

func openChild(ctx sdk.Context, role roles.Role, key scope, model map[string]any, tools []string, log *trace.Log) (roles.Session, error) {
	options := sdk.CreateAgentSessionOptions{
		Cwd: key.cwd, Model: model, ThinkingLevel: key.thinking, InMemory: true,
		Tools: tools, ExcludeTools: []string{"mcp__*", "list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"},
		Resources: sdk.ResourceOptions{NoExtensions: true, NoSkills: true, NoPromptTemplates: true, NoThemes: true,
			AppendSystemPrompt: []string{role.Instruction() + " 当前是只读试验，不能修改文件或执行命令。"}},
	}
	if len(tools) == 0 {
		options.NoTools = "all"
		options.Tools = nil
	}
	s, err := ctx.CreateAgentSession(options)
	if err != nil {
		return nil, err
	}
	state, err := s.State()
	if err != nil {
		s.Dispose()
		return nil, err
	}
	if state.Model["provider"] != key.provider || state.Model["id"] != key.model {
		s.Dispose()
		return nil, errors.New("子会话模型与父会话不一致")
	}
	for _, name := range state.ActiveTools {
		if !slices.Contains(tools, name) {
			s.Dispose()
			return nil, errors.New("子会话超出只读工具范围")
		}
	}
	return &child{AgentSession: s, log: log, model: key.provider + "/" + key.model, thinking: state.ThinkingLevel}, nil
}
