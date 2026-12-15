package devflow

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/state"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func gitAccess(cfg policy.Config, active []string, role roles.Role, p policy.Profile) (bool, bool) {
	enabled := slices.Contains(active, "bash") && (cfg.Persist || slices.Contains(p.Tools, "codemode"))
	read := enabled && role != roles.Developer && slices.Contains(p.Tools, "read")
	return read, enabled && slices.Contains(p.Tools, "bash") && (role == roles.Developer || read)
}

func gitRead(ctx sdk.Context, args ...string) (string, error) {
	limit := float64(32 << 10)
	flags := []string{"--no-pager", "--literal-pathspecs", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "color.ui=false"}
	res, err := ctx.ExecWithOptions("git", append(flags, args...), sdk.ExecOptions{Timeout: 10000, MaxBuffer: &limit})
	if err != nil {
		return "", err
	}
	if res.Truncated {
		return "", errors.New("输出超过 32 KiB，请缩小查询范围")
	}
	if res.ExitCode != 0 || res.Killed {
		return "", fmt.Errorf("Git 查询失败 %s", res.Stderr)
	}
	return res.Stdout, nil
}

func fileList(cwd string, args map[string]any) ([]string, error) {
	raw, ok := args["paths"].([]any)
	if !ok && args["paths"] != nil || len(raw) > 32 {
		return nil, errors.New("最多指定 32 个文件")
	}
	var names []string
	for _, v := range raw {
		name, _ := v.(string)
		if _, err := policy.Target(cwd, roles.Developer, name); err != nil || filepath.IsAbs(name) || slices.Contains(names, name) {
			return nil, errors.New("需要不重复的项目内相对文件路径")
		}
		names = append(names, name)
	}
	return names, nil
}

func pathSchema() sdk.Schema {
	return sdk.Schema{"type": "array", "items": sdk.Schema{"type": "string"}, "maxItems": 32}
}

func (e *efficiency) gitTool(cwd string) sdk.ToolDefinition {
	return sdk.ToolDefinition{Name: "flow_git", Label: "Git 查询", ExecutionMode: "sequential",
		Description: "只读查询 Git 状态、差异或最近提交。核对源码提交前用 diff 逐一列出 paths。不要读取 .git/index。",
		Parameters:  sdk.Schema{"type": "object", "properties": sdk.Schema{"action": sdk.Schema{"type": "string", "enum": []string{"status", "diff", "staged", "log"}}, "paths": pathSchema()}, "required": []string{"action"}, "additionalProperties": false},
		Execute: func(ctx sdk.Context, p map[string]any) (any, error) {
			if err := checkActive(ctx, cwd, "bash"); err != nil {
				return nil, err
			}
			if err := checkActive(ctx, cwd, "read"); err != nil {
				return nil, err
			}
			names, err := fileList(cwd, p)
			if err != nil {
				return nil, err
			}
			var args []string
			switch p["action"] {
			case "status":
				args = []string{"status", "--short", "--ignore-submodules=all"}
			case "log":
				args = []string{"log", "--no-show-signature", "--oneline", "-12"}
			case "staged", "diff":
				args = []string{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"}
				if p["action"] == "staged" {
					args = append(args, "--cached")
				}
			default:
				return nil, errors.New("仅支持 status、diff、staged、log")
			}
			if len(names) == 0 {
				names = []string{"."}
			}
			var review map[string]state.Proof
			if p["action"] == "diff" && e.files != nil && names[0] != "." {
				review = e.files.matching(ctx, names)
			}
			out, err := gitRead(ctx, append(append(args, "--"), names...)...)
			if err == nil && len(review) > 0 && out != "" {
				e.files.markReviewed(ctx, review)
			}
			return out, err
		}}
}

func (e *efficiency) verifiedCommit(cwd string) sdk.ToolDefinition {
	return sdk.ToolDefinition{Name: "flow_commit_verified", Label: "提交已验收文件", ExecutionMode: "sequential",
		Description: "仅提交当前工作流中已验收的已跟踪文件。先 flow_git diff 指定路径核对，每批单独授权。",
		Parameters:  sdk.Schema{"type": "object", "properties": sdk.Schema{"message": sdk.Schema{"type": "string"}, "paths": pathSchema()}, "required": []string{"message", "paths"}, "additionalProperties": false},
		Execute: func(ctx sdk.Context, p map[string]any) (any, error) {
			if err := checkActive(ctx, cwd, "bash"); err != nil {
				return nil, err
			}
			paths, err := fileList(cwd, p)
			msg, _ := p["message"].(string)
			if err != nil || len(paths) == 0 || strings.TrimSpace(msg) == "" {
				return nil, errors.New("需要说明和明确的文件列表")
			}
			f := e.files
			if !f.ready(ctx, paths) {
				return nil, errors.New("文件未验收、已变化或未逐项核对 diff，拒绝提交")
			}
			args := append([]string{"--literal-pathspecs", "commit", "--only", "-m", msg, "--"}, paths...)
			if err := e.authorize(ctx, "commit_verified", "提交这批已核对的文件？", fmt.Sprintf("%s\ngit %q", cwd, args)); err != nil {
				return nil, err
			}
			if err := checkActive(ctx, cwd, "bash"); err != nil {
				return nil, err
			}
			if !f.ready(ctx, paths) {
				return nil, errors.New("批准期间文件或暂存区发生变化")
			}
			res, err := ctx.Exec("git", args)
			if err != nil {
				return nil, err
			}
			if res.ExitCode != 0 {
				return nil, fmt.Errorf("git commit: %s", res.Stderr)
			}
			for _, p := range paths {
				delete(f.record.Verified, p)
			}
			return res.Stdout, nil
		}}
}
