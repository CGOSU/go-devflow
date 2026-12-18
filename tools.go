package devflow

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/roles"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Wrap PiG's own tools rather than implementing file replacement or shell execution.
func guardedTool(cwd string, role roles.Role, name string, eff *efficiency) (sdk.ToolDefinition, error) {
	return scopedTool(cwd, role, name, eff, "", nil)
}

func scopedTool(cwd string, role roles.Role, name string, eff *efficiency, id string, signal context.Context) (sdk.ToolDefinition, error) {
	if !policy.Allowed(role, name) {
		return sdk.ToolDefinition{}, errors.New("角色不允许该工具")
	}
	if role == roles.Docs && name == "bash" {
		return docsCommit(cwd, eff), nil
	}
	var d sdk.BuiltinToolDefinition
	var err error
	switch name {
	case "edit":
		d, err = sdk.CreateEditToolDefinition(cwd, nil)
	case "write":
		d, err = sdk.CreateWriteToolDefinition(cwd, nil)
	case "bash":
		d, err = sdk.CreateBashToolDefinition(cwd, nil)
	default:
		return sdk.ToolDefinition{}, errors.New("不支持的写入工具")
	}
	if err != nil {
		return sdk.ToolDefinition{}, err
	}
	fuse := eff.cfg.ActionFusion && role == roles.Developer && name != "bash"
	if fuse {
		props, ok := d.Parameters["properties"].(map[string]any)
		if !ok {
			return sdk.ToolDefinition{}, errors.New("无法读取 PiG 工具参数")
		}
		props["then_run"] = sdk.Schema{"type": "object", "description": "可选，写入后确认并验证。失败保留改动。脚本内请分开调用。", "properties": sdk.Schema{"command": sdk.Schema{"type": "string", "minLength": 1}}, "required": []string{"command"}, "additionalProperties": false}
	}
	original := d.Execute
	if signal != nil {
		original = func(ctx sdk.Context, p map[string]any) (any, error) {
			if err := signal.Err(); err != nil {
				return nil, err
			}
			return d.ExecuteWith(ctx, id, p, signal, nil)
		}
	}
	d.Name = "flow_" + name
	d.ExecutionMode = "sequential"
	d.PromptGuidelines = nil
	d.Execute = func(ctx sdk.Context, args map[string]any) (any, error) {
		if err := checkActive(ctx, cwd, name); err != nil {
			return nil, err
		}
		if name == "bash" {
			command, _ := args["command"].(string)
			if err := eff.approveShell(ctx, cwd, command); err != nil {
				return nil, err
			}
			if eff.files != nil {
				eff.files.mu.Lock()
				defer eff.files.mu.Unlock()
			}
			archive := eff.archive.Load()
			result, err := original(ctx, args)
			if r, ok := result.(sdk.AgentToolResult); ok && err == nil {
				if code, known := exitCode(r.StructuredContent); known && code == 0 && !r.IsError {
					eff.files.validate(ctx, command)
				}
				if signal != nil {
					return r, nil
				}
				return eff.project(ctx, archive, "flow_bash", eff.reduce(ctx, command, r), nil), nil
			}
			return result, err
		}
		path, _ := args["path"].(string)
		target, err := policy.Target(cwd, role, path)
		if err != nil {
			return nil, err
		}
		args["path"] = target
		command := ""
		if spec, present := args["then_run"]; present {
			argsRun, _ := spec.(map[string]any)
			command, _ = argsRun["command"].(string)
			if signal != nil || !fuse || strings.TrimSpace(command) == "" || strings.Contains(ctx.ToolCallID(), "/") {
				return nil, errors.New("当前调用不允许 then_run，请分开执行")
			}
			if err := checkActive(ctx, cwd, "bash"); err != nil {
				return nil, err
			}
			delete(args, "then_run")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var finish func(bool)
		if eff.files != nil && eff.files.developerStep() {
			finish = eff.files.before(ctx, target)
		}
		result, err := original(ctx, args)
		if finish != nil {
			r, ok := result.(sdk.AgentToolResult)
			finish(err == nil && ok && !r.IsError)
		}
		if command == "" || err != nil {
			return result, err
		}
		mutation, ok := result.(sdk.AgentToolResult)
		if !ok || mutation.IsError {
			return result, nil
		}
		return eff.validateMutation(ctx, cwd, target, command, mutation), nil
	}
	return d.ToolDefinition, nil
}

func confirm(ctx sdk.Context, title, text string) error {
	ok, err := ctx.Confirm(title, text)
	if err != nil {
		return err
	}
	if ok != true {
		return errors.New("未获用户批准")
	}
	return ctx.Err()
}

func checkActive(ctx sdk.Context, cwd string, names ...string) error {
	if ctx.Cwd() != cwd {
		return errors.New("工作目录已改变")
	}
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return err
	}
	active, err := ctx.GetActiveTools()
	if err != nil {
		return err
	}
	if !authorizedTools(trusted, active, names) {
		return errors.New("宿主已撤销授权")
	}
	return ctx.Err()
}

func authorizedTools(trusted bool, active, names []string) bool {
	if !trusted || len(names) == 0 {
		return false
	}
	for _, name := range names {
		if !slices.Contains(active, name) {
			return false
		}
	}
	return true
}

// The documentation role receives no general shell. Git only sees explicit
// literal document paths, never the user's unrelated staging area.
func docsCommit(cwd string, eff *efficiency) sdk.ToolDefinition {
	return sdk.ToolDefinition{Name: "flow_commit_docs", Label: "提交文档", Description: "只提交列出的已跟踪文档，每次需要用户批准。", ExecutionMode: "sequential",
		Parameters: sdk.Schema{"type": "object", "properties": map[string]any{"message": map[string]any{"type": "string"}, "paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "required": []string{"message", "paths"}},
		Execute: func(ctx sdk.Context, p map[string]any) (any, error) {
			if err := checkActive(ctx, cwd, "bash"); err != nil {
				return nil, err
			}
			msg, _ := p["message"].(string)
			paths, _ := p["paths"].([]any)
			if len(paths) == 0 || strings.TrimSpace(msg) == "" {
				return nil, errors.New("需要提交说明和文档路径")
			}
			args := []string{"--literal-pathspecs", "commit", "--only", "-m", msg, "--"}
			for _, v := range paths {
				f, _ := v.(string)
				path, err := policy.Target(cwd, roles.Docs, f)
				if err != nil {
					return nil, err
				}
				rel, err := filepath.Rel(cwd, path)
				if err != nil {
					return nil, err
				}
				args = append(args, rel)
			}
			if err := eff.authorize(ctx, "commit_docs", "确认提交所列文档？", fmt.Sprintf("git %q", args)); err != nil {
				return nil, err
			}
			res, err := ctx.Exec("git", args)
			if err != nil {
				return nil, err
			}
			if res.ExitCode != 0 {
				return nil, fmt.Errorf("git commit: %s", res.Stderr)
			}
			return res.Stdout, nil
		}}
}
