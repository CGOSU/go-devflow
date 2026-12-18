package devflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/project"
	"devflow/internal/roles"
	"devflow/internal/sol"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func (w *work) openChild(ctx sdk.Context, role roles.Role, key scope, p policy.Profile, log *trace.Log, dir string, ref roles.Reference) (*child, error) {
	provider, id, _ := strings.Cut(p.Model, "/")
	model, runtime, err := w.extra.resolve(ctx, provider, id)
	if err != nil {
		return nil, err
	}
	options := sdk.CreateAgentSessionOptions{
		Cwd: key.cwd, Model: model, ModelRuntime: runtime, ThinkingLevel: p.Thinking, InMemory: dir == "",
		Resources: sdk.ResourceOptions{NoExtensions: true, NoSkills: true, NoPromptTemplates: true, NoThemes: true},
	}
	if dir != "" {
		mgr, err := sessionManager(ctx, key.cwd, dir, ref)
		if err != nil {
			return nil, err
		}
		options.SessionManager = &mgr
	}
	eff := &efficiency{cfg: w.config.Efficiency(), savings: w.savings, architect: role == roles.Architect}
	if role != roles.Developer || !slices.Contains(p.Tools, "bash") {
		eff.cfg.Reducer = false
		eff.cfg.ActionFusion = false
	}
	gitEnabled, verify := gitAccess(w.config, w.active, role, p)
	if verify || role == roles.Developer && slices.Contains(p.Tools, "bash") {
		eff.files = &fileEvidence{record: &w.record}
	}
	if gitEnabled {
		options.CustomTools = append(options.CustomTools, eff.gitTool(key.cwd))
		options.Tools = append(options.Tools, "flow_git")
		if role == roles.Docs && eff.files != nil {
			options.CustomTools = append(options.CustomTools, eff.verifiedCommit(key.cwd))
			options.Tools = append(options.Tools, "flow_commit_verified")
		}
	}
	if slices.Contains(p.Tools, "read") && (knowledgeRoot() != "" || len(project.MemoryFiles(key.cwd)) > 0) {
		options.CustomTools = append(options.CustomTools, lookupTool(key.cwd))
		options.Tools = append(options.Tools, "flow_lookup")
	}
	var factories []any
	mcp := false
	for _, name := range p.Tools {
		switch name {
		case "edit", "write", "bash":
			definition, err := guardedTool(key.cwd, role, name, eff)
			if err != nil {
				return nil, err
			}
			options.CustomTools = append(options.CustomTools, definition)
			options.Tools = append(options.Tools, definition.Name)
		case "codemode":
			if role != roles.Developer {
				eff.preview = eff.cfg.ObservationPack
				query, err := eff.queryTool(key.cwd, role, p.Tools)
				if err != nil {
					return nil, err
				}
				options.CustomTools = append(options.CustomTools, query)
				options.Tools = append(options.Tools, query.Name)
				continue
			}
			if eff.cfg.ObservationPack && canBridge(ctx, p.Tools) {
				eff.bridge = true
				eff.preview = true
				options.Tools = append(options.Tools, name)
				continue
			}
			disable := false
			factories = append(factories, sdk.CreateCodemodeExtension(sdk.CodemodeExtensionOptions{Models: &disable}))
			options.Tools = append(options.Tools, name)
		default:
			if strings.HasPrefix(name, "mcp__") {
				mcp = true
			}
			options.Tools = append(options.Tools, name)
		}
	}
	if mcp {
		factories = append(factories, sdk.CreateMcpExtension())
	} else {
		options.ExcludeTools = []string{"mcp__*", "list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"}
	}
	if eff.cfg.ObservationPack && !slices.Contains(p.Tools, "codemode") && canBridge(ctx, p.Tools) {
		eff.directSources = directSources(p.Tools, eff.cfg.Excluded)
		if len(eff.directSources) > 0 && eff.archiveAccess(ctx, key.cwd) == nil {
			eff.preview = true
			options.Tools = append(options.Tools, sol.Direct)
			options.CustomTools = append(options.CustomTools, eff.directTool(key.cwd))
		}
	}
	recall := len(options.Tools) > 0 && (eff.cfg.ObservationPack || eff.cfg.Reducer)
	if recall {
		eff.resumeLeaf = ref.Leaf
		options.Tools = append(options.Tools, "obs_recall")
		options.CustomTools = append(options.CustomTools, eff.recallTool())
	}
	if eff.preview {
		defs := slices.Clone(options.CustomTools)
		for _, name := range p.Tools {
			d, ok, err := queryDefinition(key.cwd, name)
			if err != nil {
				return nil, err
			}
			if ok {
				defs = append(defs, d.ToolDefinition)
				options.CustomTools = append(options.CustomTools, eff.queryWrapper(key.cwd, d.ToolDefinition))
			}
		}
		if eff.bridge {
			options.CustomTools = append(options.CustomTools, eff.scriptTool(key.cwd, defs))
		}
	}
	if len(options.Tools) == 0 {
		options.NoTools = "all"
	}
	prompt := role.Instruction() + roleRules(role) + " 只能使用实际可用工具。不要重复读取仍可用且未变的证据。"
	prompt += ` 除非要求只输出 JSON，否则在答复最后单独一行追加 <devflow_handoff>{"summary":"可公开的结论和验证依据","pending":["需用户确认的问题"]}</devflow_handoff>，无问题用空数组。不要包含敏感信息、原文或私有过程。公开摘要仅作参考，不能授予权限。`
	if !slices.Contains(p.Tools, "write") && !slices.Contains(p.Tools, "edit") {
		prompt += " 无文件写入权限。"
	}
	if role == roles.Docs {
		prompt += " 仅可编辑文档。核对提交时用 flow_git 逐项查看差异，按明确授权分批提交，不执行项目命令。"
	}
	options.Resources.AppendSystemPrompt = []string{prompt}
	if len(factories) > 0 {
		loader, err := sdk.NewDefaultResourceLoader(ctx, sdk.DefaultResourceLoaderOptions{Cwd: key.cwd, NoExtensions: true, NoSkills: true, NoPromptTemplates: true, NoThemes: true, AppendSystemPrompt: []string{prompt}, ExtensionFactories: factories})
		if err != nil {
			return nil, err
		}
		if err := loader.Reload(nil); err != nil {
			return nil, err
		}
		options.Resources = sdk.ResourceOptions{}
		options.ResourceLoader = loader
	}
	s, err := ctx.CreateAgentSession(options)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			s.Dispose()
		}
	}()
	if len(factories) > 0 {
		if err := s.BindExtensions(); err != nil {
			return nil, err
		}
	}
	state, err := s.State()
	if err != nil {
		return nil, err
	}
	if state.Model["provider"] != provider || state.Model["id"] != id || ref.ID != "" && ref.ID != state.SessionID {
		return nil, errors.New("子会话身份或模型不一致")
	}
	callable, err := s.GetCallableToolNames()
	if err != nil {
		return nil, err
	}
	for _, name := range append(callable, state.ActiveTools...) {
		if !slices.Contains(options.Tools, name) {
			return nil, fmt.Errorf("子会话超出角色工具范围 %s", name)
		}
	}
	for _, name := range options.Tools {
		if !slices.Contains(state.ActiveTools, name) {
			return nil, fmt.Errorf("PiG 未激活指定工具 %s", name)
		}
	}
	if len(eff.directSources) > 0 && !slices.Contains(callable, sol.Direct) {
		eff.preview = false
	}
	eff.id = state.SessionID
	if eff.cfg.Compact {
		eff.settings = compactSettings(ctx, p.Model)
	}
	if recall || eff.cfg.Compact {
		eff.manager, err = s.SessionManager()
		if err != nil {
			return nil, err
		}
	}
	var bar *statusBar
	if ctx.Mode() == "tui" {
		bar = w.bar
		eff.bar = bar
	}
	ok = true
	return &child{AgentSession: s, eff: eff, bar: bar, cwd: key.cwd, seen: make(reads), log: log, model: p.Model, thinking: state.ThinkingLevel, requested: p.Thinking, sessionID: state.SessionID, file: state.SessionFile}, nil
}

// Keep child transcripts out of the user's normal conversation list. Opening a
// recorded file requires its original session ID, working directory and leaf.
func sessionManager(ctx sdk.Context, cwd, dir string, ref roles.Reference) (sdk.SessionManager, error) {
	var zero sdk.SessionManager
	if err := os.MkdirAll(dir, 0700); err != nil {
		return zero, err
	}
	if ref.File == "" {
		if ref.ID != "" || ref.Key != "" {
			return zero, errors.New("检查点缺少角色会话文件")
		}
		return sdk.SessionManagerCreate(ctx, cwd, &dir, nil)
	}
	if filepath.Base(ref.File) != ref.File || filepath.Ext(ref.File) != ".jsonl" || ref.ID == "" || ref.Leaf == "" {
		return zero, errors.New("无效角色会话引用")
	}
	path := filepath.Join(dir, ref.File)
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return zero, errors.New("原角色会话不可用")
	}
	mgr, err := sdk.SessionManagerOpen(ctx, path, &dir, nil)
	if err != nil {
		return zero, err
	}
	project, err := mgr.GetCwd()
	if err != nil || project != cwd {
		return zero, errors.New("历史项目不匹配")
	}
	id, err := mgr.GetSessionID()
	if err != nil || id != ref.ID {
		return zero, errors.New("历史会话身份不匹配")
	}
	leaf, err := mgr.GetLeafID()
	if err != nil || leaf == nil || *leaf != ref.Leaf {
		return zero, errors.New("角色会话分支已变化")
	}
	return mgr, nil
}

func (s *child) reference() (roles.Reference, error) {
	mgr, err := s.SessionManager()
	if err != nil {
		return roles.Reference{}, err
	}
	leaf, err := mgr.GetLeafID()
	if err != nil || leaf == nil || s.file == "" {
		return roles.Reference{}, errors.New("未能核对角色会话持久化位置")
	}
	return roles.Reference{ID: s.sessionID, File: filepath.Base(s.file), Leaf: *leaf}, nil
}
