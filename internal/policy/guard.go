package policy

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"devflow/internal/roles"
)

const (
	ToolSwitchRole     = "switch_role"
	ToolTaskWorkflow   = "task_workflow"
	ToolObs            = "devflow_obs"
	ToolSessionHandoff = "session_handoff"
	ToolResearch       = "devflow_research"
)

var (
	blockedBash = regexp.MustCompile(`(?i)(^|[\s/;&|"'(])(pig-devflow|devflow|pig)\s+[^\n]*--mode[= ]+rpc|(^|[\s;&|"'(])git\s+push\b`)
	sourceExt   = regexp.MustCompile(`(?i)\.(?:[cm]?[jt]sx?|vue|svelte|astro|css|scss|sass|less|html?|wxml|wxss|wxs|go|rs|pyi?|rb|php|java|kts?|swift|cs|c|h|cc|cpp|cxx|hpp|mm?|dart|lua|sql|sh|bash|zsh|fish|ps1|bat|cmd|gradle|cmake)$`)
	buildFiles  = map[string]bool{
		"makefile":       true,
		"dockerfile":     true,
		"cmakelists.txt": true,
		"rakefile":       true,
	}
	architectWorkflowActions = map[string]bool{
		"plan":           true,
		"replan":         true,
		"status":         true,
		"request-replan": true,
	}
)

// IsCoreReadOnlyTool reports whether toolName is a local read-only inspection tool.
func IsCoreReadOnlyTool(toolName string) bool {
	switch toolName {
	case "read", "grep", "find", "ls", "ffgrep", ToolObs, ToolResearch:
		return true
	}
	return false
}

// IsWorkflowReadOnlyCall reports whether a tool call is permitted during read-only stops or recovery.
func IsWorkflowReadOnlyCall(toolName string, input map[string]any) bool {
	if IsCoreReadOnlyTool(toolName) {
		return true
	}
	if toolName == ToolTaskWorkflow {
		action, _ := input["action"].(string)
		return action == "status"
	}
	return false
}

// IsBlockedBashCommand blocks git push and nested RPC agent launches.
func IsBlockedBashCommand(command string) (bool, string) {
	if blockedBash.MatchString(command) {
		return true, "禁止直接执行 git push 或嵌套启动代理进程；推送须由用户明确手动执行。"
	}
	return false, ""
}

// IsSourceFile reports whether path (or its symlink target) is a source or build file.
// Regular documentation, config, and hidden repo files (.gitignore, .github/*) are allowed.
func IsSourceFile(cwd, raw string) (bool, error) {
	target := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if strings.HasPrefix(target, "file://") {
		u, err := url.Parse(target)
		if err != nil {
			return true, err
		}
		target = u.Path
	} else if strings.HasPrefix(target, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			target = filepath.Join(home, target[2:])
		}
	}
	abs := target
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, target)
	}
	if matchesSourceName(abs) {
		return true, nil
	}
	if info, err := os.Lstat(abs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return true, err
		}
		return matchesSourceName(real), nil
	}
	return false, nil
}

func matchesSourceName(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return sourceExt.MatchString(name) || buildFiles[name]
}

// GuardToolCall enforces hard role boundaries on native and DevFlow tools.
func GuardToolCall(cwd string, role roles.Role, toolName string, input map[string]any) (blocked bool, reason string) {
	if toolName == ToolSwitchRole {
		return false, ""
	}
	if toolName == "bash" {
		cmd, _ := input["command"].(string)
		if bad, msg := IsBlockedBashCommand(cmd); bad {
			return true, "[devflow-guard] " + msg
		}
	}
	switch role {
	case roles.Architect:
		if IsCoreReadOnlyTool(toolName) || toolName == ToolSessionHandoff {
			return false, ""
		}
		if toolName == ToolTaskWorkflow {
			action, _ := input["action"].(string)
			if architectWorkflowActions[action] {
				return false, ""
			}
			return true, "[devflow-architect] 架构师仅可调用 task_workflow 的 plan、replan、status、request-replan；执行任务请切换至 developer-test 或 docs-commit。"
		}
		return true, "[devflow-architect] 架构师为只读角色，禁止修改文件、运行命令、调用原生 codemode 或 MCP。需要执行时请先调用 switch_role 切换角色。"

	case roles.Docs:
		if toolName == ToolTaskWorkflow {
			action, _ := input["action"].(string)
			if action == "plan" || action == "replan" {
				return true, "[devflow-role] 只有 architect 可以调用 task_workflow 的 plan/replan；请先调用 switch_role(role=\"architect\")。"
			}
		}
		if toolName == "edit" || toolName == "write" {
			path, _ := input["path"].(string)
			if strings.TrimSpace(path) == "" {
				return true, "[devflow-docs] 缺少文件路径，无法核对写入边界。"
			}
			isSrc, err := IsSourceFile(cwd, path)
			if err != nil {
				return true, "[devflow-docs] 无法核实写入目标链接，请先检查文件路径。"
			}
			if isSrc {
				return true, "[devflow-docs] 文档提交角色不可修改业务源码或构建文件，源码改动请交给 developer-test。"
			}
		}
		return false, ""

	case roles.Developer:
		if toolName == ToolTaskWorkflow {
			action, _ := input["action"].(string)
			if action == "plan" || action == "replan" {
				return true, "[devflow-role] 只有 architect 可以调用 task_workflow 的 plan/replan；请先调用 switch_role(role=\"architect\")。"
			}
		}
		return false, ""

	default:
		// No role explicitly confirmed yet: still prevent non-architects from plan/replan.
		if toolName == ToolTaskWorkflow {
			action, _ := input["action"].(string)
			if action == "plan" || action == "replan" {
				return true, "[devflow-role] 创建或重排工作流前，请先调用 switch_role(role=\"architect\")。"
			}
		}
		return false, ""
	}
}
