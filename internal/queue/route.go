package queue

import (
	"regexp"
	"strings"

	"devflow/internal/roles"
)

// Explicit /devflow auto always dispatches. Ordinary conversation requires
// a positive match, so an unrecognised prompt stays in the host session.
func Route(task string) roles.Role {
	if r := DetectRole(task, ""); r != "" {
		return r
	}
	return roles.Developer
}

var (
	leadIn  = regexp.MustCompile(`^((请你?|麻烦你?|帮我|你?给我|你来|你能|能不能|可以|先|再|然后|直接|please\s+|(can|could|would) you\s+)[，,\s]*)+`)
	inspect = regexp.MustCompile(`^(分析|规划|设计|调查|排查|审查|审阅|评审|检查|解释|调研|看看|看一下|看下|梳理|对比|比较|怎么|为什么|如何|有没有|改了啥|改了什么|` +
		`(review|plan|explain|investigate|analy[sz]e|design|check)\b)`)
	question = regexp.MustCompile(`^.{1,48}(为什么|怎么|如何|什么原因|了吗|了没|了什么|了哪些|了啥|是否支持|有没有实现)`)
	docs     = regexp.MustCompile(`^(提交|撰写|写个?提交|(git commit|commit)\b|` +
		`(更新|整理|写|编写|补充?|完善|修改|改|修订|生成|同步|添加|修复|重写|update|edit|write|add|fix|把|将)?\s*(一下|下|项目|这个|the )?\s*` +
		`(文档|说明文档|使用说明|变更日志|(readme|docs?|documentation|changelog)\b))`)
	implement = regexp.MustCompile(`^(实现|开发|修复|修正|修一下|改|修改|调整|重构|优化|适配|添加|新增|增加|加个|加上|补|完善|编写|写个|写一|创建|新建|删除|移除|替换|` +
		`升级|更新|运行|执行|跑|测试|验证|构建|打包|安装|接入|做个|做一|按.{0,24}(实现|开发|修改)|` +
		`(把|将).{1,48}(改|加|补|更新|修|删|换|调|重构|移|实现|优化|做|放)|` +
		`(fix|implement|build|refactor|add|change|update|modify|test|run|remove|create|write|debug)\b)`)
)

// Use only the task heading for intent. Never route on an example or code
// snippet in the body. Explicit verbs override a previous role.
func DetectRole(text string, previous roles.Role) roles.Role {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	task := leadIn.ReplaceAllString(strings.ToLower(strings.TrimSpace(first)), "")
	switch strings.TrimRight(task, "。.!！ ") {
	case "继续", "继续吧", "继续做", "接着做", "接着来", "continue", "go on", "keep going":
		return previous
	}
	task = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(task, "继续"), "接着"))
	switch {
	case inspect.MatchString(task), question.MatchString(task):
		return roles.Architect
	case docs.MatchString(task):
		return roles.Docs
	case implement.MatchString(task):
		return roles.Developer
	}
	return ""
}
