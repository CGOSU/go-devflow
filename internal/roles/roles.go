// Package roles defines the three DevFlow responsibilities.
package roles

import "strings"

type Role string

const (
	Architect Role = "architect"
	Developer Role = "developer-test"
	Docs      Role = "docs-commit"
)

var All = []Role{Architect, Developer, Docs}

func Parse(raw string) (Role, bool) {
	switch Role(strings.TrimSpace(strings.ToLower(raw))) {
	case Architect:
		return Architect, true
	case Developer:
		return Developer, true
	case Docs:
		return Docs, true
	default:
		return "", false
	}
}

func (r Role) Valid() bool {
	return r == Architect || r == Developer || r == Docs
}

func (r Role) Label() string {
	switch r {
	case Architect:
		return "架构师"
	case Developer:
		return "开发测试"
	case Docs:
		return "文档提交"
	default:
		return string(r)
	}
}

func (r Role) Instruction() string {
	switch r {
	case Architect:
		return "你是架构师（architect），负责代码调研、方案设计、审阅和工作流规划。只使用只读工具与 task_workflow（plan/replan/status），不修改文件、不运行命令、不调用 MCP。保存工作流后立即结束本轮，等待自动派发。仅在没有活动工作流时可自行切换到开发测试角色。"
	case Developer:
		return "你是开发测试角色（developer-test），负责连续完成代码调查、实现、测试验证与直接收尾。缺陷先复现再修复，优先使用项目增量检查命令，保留真实退出码与验证结果，不擅自执行 git push。"
	case Docs:
		return "你是文档提交角色（docs-commit），负责独立取证、文档与版本维护以及经授权的 Git 收尾。不修改业务源码文件，不擅自执行 git push。"
	default:
		return ""
	}
}
