package devflow

import (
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
	if !policy.Allowed(role, name) {
		return sdk.ToolDefinition{}, errors.New("角色不允许该工具")
	}
	if role == roles.Docs && name == "bash" {
		return docsCommit(cwd), nil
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
	d.Name = "flow_" + name
	d.ExecutionMode = "sequential"
	d.PromptGuidelines = nil
	d.Execute = func(ctx sdk.Context, args map[string]any) (any, error) {
		if err := checkActive(ctx, cwd, name); err != nil {
			return nil, err
		}
		if name == "bash" {
			command, _ := args["command"].(string)
			if err := approveShell(ctx, cwd, command); err != nil {
				return nil, err
			}
			result, err := original(ctx, args)
			if r, ok := result.(sdk.AgentToolResult); ok && err == nil {
				return eff.reduce(ctx, command, r), nil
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
			if !fuse || strings.TrimSpace(command) == "" || strings.Contains(ctx.ToolCallID(), "/") {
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
		result, err := original(ctx, args)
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

func checkActive(ctx sdk.Context, cwd, name string) error {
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
	if !trusted || !slices.Contains(active, name) {
		return errors.New("宿主已撤销授权")
	}
	return ctx.Err()
}

// The documentation role receives no general shell. Git only sees explicit
// literal document paths, never the user's unrelated staging area.
func docsCommit(cwd string) sdk.ToolDefinition {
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
			if err := confirm(ctx, "确认提交所列文档？", fmt.Sprintf("git %q", args)); err != nil {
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
