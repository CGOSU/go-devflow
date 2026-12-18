package queue

import (
	"regexp"
	"strings"

	"devflow/internal/roles"
)

var (
	leadIn  = regexp.MustCompile(`^((嗯+|好(的|啊|吧)?|行吧|那就|那|接下来|请你?|麻烦你?|帮我|你?给我|你来|你能|能不能|可以|先|再|然后|直接|please\s+|(can|could|would) you\s+)[，,\s]*)+`)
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

// Intent separates a read-only handoff plan from an ordinary role prompt.
// Continue is kept even when there is no single-role follow-up: a pending
// queue must not leak a bare "continue" to the parent chat.
type Intent struct {
	Role     roles.Role
	Plan     bool
	Continue bool
}

var (
	// An explicit port request may follow background context. It is a
	// read-only planning intent, never authorization to change either project.
	portRequest  = regexp.MustCompile(`(^|[，,。；;]\s*(你?看(一下)?(之)?后|然后|再)?(请你?|麻烦你?)?帮我)(把[^，,。；;？?]{1,32})?移植(一下)?到\s*[^，,。；;？?\s]`)
	choice       = regexp.MustCompile(`^(选(择)?\s*([a-z]|[1-9]|第[一二三四五六七八九]个)|第[一二三四五六七八九1-9]个(方案|建议|选项)?呢[？?]?)$`)
	planAndBuild = regexp.MustCompile(`^(规划|设计)(一下|下)?[、,， ]*(然后|之后|并且|并|再|后|且|后再)?[、,， ]*(实现|开发|落地|实施|执行)|^plan\s+(and|then)\s+(implement|build)\b`)
	byAdvice     = regexp.MustCompile(`^(按(照)?|照着?)(你(的)?|上面(的)?|刚才(的)?|之前(的)?|架构师(的)?|这个|该)*(建议|方案|计划)`)
	proceed      = regexp.MustCompile(`^(啦|来|做|开始|继续|推进|来做|办|走|来执行)?吧?$|^.{0,36}(实现|实施|落地|开发|修改|修复|调整|对接|完成|处理|推进|执行|改掉|改一下|做完|做了|开工)`)
	planOnly     = regexp.MustCompile(`^(规划|设计)(一下|下)?实现(的)?(方案|思路|细节|流程|路径|步骤|方式|原理)|[?？]|(不|别|无需|禁止)(要|用|再|急着|需要)?(实现|写|改|修改|开发|执行|动)|只(看|分析|规划|设计|讨论|出方案)`)
)

// Require both a reference to the previous work and a question. This
// fallback is only for an already delivered queue, never a request to run it.
var resultQuestion = regexp.MustCompile(
	`^(刚才|刚刚|上面|之前|前面|最后|这|那|上次)(的|那|这)?(个|次|份|种|一步)?(方案|设计|建议|实现|改动|修改|结果|任务|计划|步骤|做法)` +
		`[^。！？?;；\n]{0,48}(有没有|能否|是否|有何|有啥|哪个|哪些|什么|吗|呢)[^。！？?;；\n]{0,32}[？?]?$`,
)

func ResultQuestion(text string) bool {
	return resultQuestion.MatchString(strings.TrimSpace(text))
}

// Only consider the heading, never an example or code snippet in the body.
func Detect(text string, previous roles.Role) Intent {
	first, _, multiline := strings.Cut(strings.TrimSpace(text), "\n")
	task := leadIn.ReplaceAllString(strings.ToLower(strings.TrimSpace(first)), "")
	task = strings.TrimRight(task, "。.!！ ")
	switch task {
	case "继续", "继续吧", "继续做", "接着做", "接着来", "continue", "go on", "keep going":
		return Intent{Role: previous, Continue: true}
	}
	task = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(task, "继续"), "接着"))
	if previous == roles.Architect && !multiline && choice.MatchString(task) {
		return Intent{Role: roles.Architect}
	}
	if question.MatchString(task) {
		return Intent{Role: roles.Architect}
	}
	if prefix := byAdvice.FindString(task); prefix != "" {
		tail := strings.TrimLeft(strings.TrimPrefix(task, prefix), " ，,")
		return Intent{Role: roles.Architect, Plan: proceed.MatchString(tail) && !planOnly.MatchString(task)}
	}
	switch {
	case portRequest.MatchString(task):
		review := !planOnly.MatchString(task) && !strings.ContainsAny(task, "「」“”\"‘’") && !strings.Contains(task, "不要")
		return Intent{Role: roles.Architect, Plan: review}
	case planAndBuild.MatchString(task) && !planOnly.MatchString(task):
		return Intent{Role: roles.Architect, Plan: true}
	case inspect.MatchString(task):
		return Intent{Role: roles.Architect}
	case docs.MatchString(task):
		return Intent{Role: roles.Docs}
	case implement.MatchString(task):
		return Intent{Role: roles.Developer}
	}
	return Intent{}
}

// Explicit /devflow auto retains the developer fallback for unclassified work.
func Route(task string) Intent {
	intent := Detect(task, "")
	if intent.Role == "" && !intent.Continue {
		intent.Role = roles.Developer
	}
	return intent
}
