package devflow

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/policy"
	"devflow/internal/queue"
	"devflow/internal/roles"
	"devflow/internal/state"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// A handoff includes the 1536-byte result plus a short role and step label.
const handoffBudget = 1600

type work struct {
	bar           *statusBar
	savings       *savingsMeter
	extra         supplementalRuntime
	key           scope
	config        policy.Config
	active        []string
	record        state.Record
	store         state.Store
	release       func()
	dir           string
	flow          *roles.Workflow
	log           *trace.Log
	children      map[roles.Role]*child
	broken        bool
	clarification string // outstanding plan command, never a replay token
}

func (k scope) signature() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{k.provider, k.model, k.thinking, k.tools, k.config}, "\x00"))))
}

func newWork(ctx sdk.Context, k scope, c policy.Config, active []string, runtime, resume string) (*work, error) {
	w := &work{key: k, config: c, active: active, children: map[roles.Role]*child{}, release: func() {}}
	signature := k.signature()
	w.record = state.Record{ID: state.ID(), Project: k.cwd, Parent: k.parent, Scope: signature}
	if !c.Persist && resume != "" {
		return nil, errors.New("当前项目未启用检查点")
	}
	if c.Persist {
		store, err := state.Open(k.cwd)
		if err != nil {
			return nil, err
		}
		w.store = store
		if resume != "" {
			w.record.ID = resume
		}
		w.release, err = store.Claim(w.record.ID)
		if err != nil {
			return nil, err
		}
		ok := false
		defer func() {
			if !ok {
				w.release()
			}
		}()
		if resume != "" {
			r, err := store.Load(resume)
			if err != nil {
				return nil, err
			}
			if r.Closed || r.Project != k.cwd || r.Scope != signature {
				return nil, errors.New("检查点已关闭，或项目、权限、模型与原记录不一致")
			}
			if r.Parent != k.parent {
				if err := confirm(ctx, "跨会话恢复工作流？", "将载入原任务与公共信息，不会自动执行。编号 "+resume); err != nil {
					return nil, err
				}
				r.Parent = k.parent
				r.Leaf = ""
			} else if r.Leaf != "" {
				branch, err := ctx.GetBranch()
				if err != nil {
					return nil, err
				}
				found := false
				for _, entry := range branch {
					if entry.ID == r.Leaf {
						found = true
						break
					}
				}
				if !found {
					return nil, errors.New("父会话分支不匹配")
				}
			}
			if r.Plan.Phase == queue.Running {
				r.Plan.Phase = queue.Unknown
			}
			// A session-only model override may have expired since this checkpoint.
			for role, ref := range r.Snapshot.Slots {
				if ref.Model != "" && ref.Model != c.Resolve(role, active, k.provider, k.model, k.thinking).Model {
					delete(r.Snapshot.Slots, role)
					delete(r.ProjectContext, role)
				}
			}
			w.record = r
		}
		w.dir = filepath.Join(store.Dir, w.record.ID)
		ok = true
	}
	w.savings = newSavingsMeter(c.Efficiency(), w.record.Savings)
	w.log = trace.ForWorkflow(traceDir(), runtime, w.record.ID)
	flow, err := roles.Restore(w.log, w.record.Snapshot)
	if err != nil {
		w.release()
		return nil, err
	}
	w.flow = flow
	w.log.Write(trace.Event{Event: "workflow.open", Profile: signature})
	if resume != "" {
		if err = w.save(ctx); err != nil {
			w.release()
			return nil, err
		}
		w.log.Write(trace.Event{Event: "workflow.restored", Status: string(w.record.Plan.Phase)})
	}
	return w, nil
}

func (w *work) phaseLabel() string {
	if w.broken {
		return "检查点异常"
	}
	return w.record.Plan.Phase.Label()
}

func (w *work) shortID() string {
	return w.record.ID[:min(8, len(w.record.ID))]
}

func (w *work) lastHandoff() roles.Handoff {
	if w.flow == nil {
		return roles.Handoff{}
	}
	return w.flow.LastHandoff()
}

func handoffLabel(h roles.Handoff) string {
	from, to := roleLabels[h.From], roleLabels[h.To]
	if from != "" && to != "" && from != to {
		return from + " → " + to
	}
	return to
}

func (w *work) roleSummary() string {
	var parts []string
	if label := handoffLabel(w.lastHandoff()); label != "" {
		parts = append(parts, "最近派发  "+label)
	}
	p := &w.record.Plan
	if t := p.Current(); t != nil && (p.Phase == queue.Ready || p.Phase == queue.Paused) {
		parts = append(parts, "下一步  "+roleLabels[t.Role])
	}
	return strings.Join(parts, " · ")
}

func (w *work) badge() string {
	return statusLine(0, w.progressBadge(w.phaseLabel()), w.roleSummary(), w.savings.label(), w.shortID())
}

func (w *work) progressBadge(label string) string {
	p := w.record.Plan
	if len(p.Tasks) == 0 {
		return "DevFlow · " + label
	}
	return fmt.Sprintf("DevFlow · %s · %d/%d", label, p.Index, len(p.Tasks))
}

func (w *work) summary() string {
	id := "内存模式"
	if w.config.Persist {
		id = "恢复编号 " + w.record.ID
	}
	summary := w.flow.Status(w.phaseLabel())
	if route := w.roleSummary(); route != "" {
		summary += "\n" + route
	}
	if w.record.Brief != "" {
		summary += "\n交接 · " + w.record.Brief
	}
	return summary + "\n" + id + "\n" + w.savings.detail()
}

func (w *work) completedQueue() bool {
	if w == nil || w.broken || w.clarification != "" {
		return false
	}
	p := &w.record.Plan
	return p.Phase == queue.Done && p.Index == len(p.Tasks) && p.Index > 0 && p.Tasks[p.Index-1].Check != ""
}

func (w *work) nextHint() string {
	if w == nil {
		return ""
	}
	if w.broken {
		return "检查点异常，已停止。请重新打开项目核对持久状态"
	}
	if w.clarification != "" {
		return "规划仍待确认，请用 /devflow " + w.clarification + " <补充说明> 回答。"
	}
	p := w.record.Plan
	switch p.Phase {
	case queue.Review:
		if len(p.Tasks) == 1 && p.Tasks[0].Check == "" {
			role := p.Tasks[0].Role
			if role == roles.Architect && w.children[role] != nil && !w.children[role].failedTool {
				return "请用 /devflow architect <补充说明> 回答。"
			}
			return "未自动重试。核对后用 /devflow " + string(role) + " <补充说明> 接着处理。"
		}
	case queue.Unknown:
		return "结果未知，不会自动重试。请先用 /devflow status 核对副作用。"
	case queue.Blocked:
		return "当前步骤受阻。请用 /devflow status 核对，确认可以重试后再用 /devflow continue。"
	}
	return ""
}

func (w *work) status() string {
	text := w.summary() + "\n" + w.record.Plan.Display()
	if w.record.Plan.Phase == queue.Unknown && !w.broken {
		text += "\n核对结果后使用 /devflow retry --confirm-unknown 或 /devflow reset"
	} else if hint := w.nextHint(); hint != "" {
		text += "\n" + hint
	}
	return text
}

func (w *work) save(ctx sdk.Context) error {
	w.record.Savings = w.savings.snapshot()
	snap := w.flow.Snapshot()
	if !w.config.Persist {
		w.record.Snapshot = snap
		return nil
	}
	for r, ref := range snap.Slots {
		prev := w.record.Snapshot.Slots[r]
		ref.ID, ref.File, ref.Leaf, ref.Model = prev.ID, prev.File, prev.Leaf, prev.Model
		snap.Slots[r] = ref
	}
	w.record.Snapshot = snap
	leaf, err := ctx.GetLeafID()
	if err == nil {
		if leaf != nil {
			w.record.Leaf = *leaf
		}
		err = w.store.Save(&w.record)
	}
	if err != nil {
		w.broken = true
		w.log.Write(trace.Event{Event: "checkpoint.failed"})
		return fmt.Errorf("检查点失败，停止派发: %w", err)
	}
	w.log.Write(trace.Event{Event: "checkpoint.saved", Status: string(w.record.Plan.Phase), Step: min(w.record.Plan.Index+1, len(w.record.Plan.Tasks))})
	return nil
}

func (w *work) retire() error {
	if !w.config.Persist || w.broken {
		return nil
	}
	w.record.Closed = true
	return w.store.Save(&w.record)
}

func (w *work) forget(r roles.Role) {
	w.flow.Forget(r)
	delete(w.children, r)
	delete(w.record.Snapshot.Slots, r)
	delete(w.record.ProjectContext, r)
}

func (w *work) dispatch(run context.Context, ctx sdk.Context, r roles.Role, text string) (string, error) {
	w.clarification = ""
	p := w.config.Resolve(r, w.active, w.key.provider, w.key.model, w.key.thinking)
	p.Thinking = policy.Effort(r, p.Thinking, text)
	if s := w.children[r]; s != nil && s.eff != nil {
		s.eff.future = 0
		plan := w.record.Plan
		for _, t := range plan.Tasks[plan.Index:] {
			if t.Role == r {
				s.eff.future++
			}
		}
	}
	if s := w.children[r]; s != nil && s.requested != p.Thinking {
		if err := s.SetThinkingLevel(p.Thinking); err != nil {
			return "", err
		}
		st, err := s.State()
		if err != nil {
			return "", err
		}
		s.thinking, s.requested = st.ThinkingLevel, p.Thinking
	}
	// Planning can run while the previous queue is still paused or empty.
	handoff := roles.Handoff{From: w.lastHandoff().To, To: r}
	label := handoffLabel(handoff)
	if ctx.Mode() == "tui" {
		w.bar.begin(ctx, label, p.Model, w.progressBadge(queue.Running.Label()))
	} else {
		ctx.SetStatus("devflow", label+" · "+w.progressBadge(queue.Running.Label())+" · "+p.Model)
	}
	hash := ""
	if slices.Contains(p.Tools, "read") {
		text, hash = w.prepareProject(ctx, r, text)
	}
	answer, err := w.flow.Run(run, r, text, func(role roles.Role, log *trace.Log) (roles.Session, error) {
		session, err := w.openChild(ctx, role, w.key, p, log, w.dir, w.record.Snapshot.Slots[role])
		if err != nil {
			return nil, err
		}
		w.children[role] = session
		return session, nil
	})
	if ctx.Mode() == "tui" {
		w.bar.finish(ctx, true, err)
		// Child tool cards are not rendered by the parent PiG terminal.
		// Publish one display-only entry for this dispatch, never a model message.
		if session := w.children[r]; session != nil && len(session.previews) != 0 {
			showRouteEntry(ctx, strings.Join(session.previews, "\n"))
			session.previews = nil
		}
	}
	if err == nil && hash != "" {
		if w.record.ProjectContext == nil {
			w.record.ProjectContext = map[roles.Role]string{}
		}
		w.record.ProjectContext[r] = hash
	}
	if err == nil && w.config.Persist {
		ref, err := w.children[r].reference()
		if err != nil {
			return "", err
		}
		if w.record.Snapshot.Slots == nil {
			w.record.Snapshot.Slots = map[roles.Role]roles.Reference{}
		}
		ref.Model = p.Model
		w.record.Snapshot.Slots[r] = ref
	}
	return answer, err
}

// Plan creation cannot mutate files. A failed replan leaves the current queue intact.
func (w *work) propose(run context.Context, ctx sdk.Context, goal string) error {
	old := w.record.Plan
	prompt := `结合你先前的调查细化交接方案。执行者看不到你的私有历史，任务中写清范围、关键依据、方案和验收条件，不要仅写“按上面建议”。若目标不明或有必须先决定的问题，只返回 {"clarify":"要向用户确认的具体问题"}。非阻塞待确认项标在相应任务中，不猜测缺失证据。
否则只返回按依赖排序的扁平 JSON 任务数组，每项格式 {"role":"developer-test","task":"方案与范围","check":"可验证的验收条件","require":["change","verify"]}。开发测试负责实现并验证，独立文档和收尾核对交给 docs-commit。每项描述最多 1536 字节。require 按需指定成功工具回执，read 为查询，change 为写或改文件，shell 为任意开发命令，verify 为修改后通过单条可识别测试或构建（包括 mise run check:changed、mise run test:api 等已定义检查，预览不算）。commit 仅限经用户授权的指定文档或经开发步骤验收、验证并核对过的已跟踪文件提交。源码需先用 flow_edit 或 flow_write 修改，再单独运行测试或构建。不要擅自安排提交。目标：
` + goal
	if old.Current() != nil {
		prompt += "\n根据已有进度只重排未完成部分：\n" + old.Display()
	}
	answer, err := w.dispatch(run, ctx, roles.Architect, prompt)
	if err != nil {
		w.forget(roles.Architect)
		return err
	}
	if question := queue.Clarification(answer); question != "" {
		w.record.Brief = "待确认 · " + cleanLine(question)
		command := "plan"
		if old.Current() != nil {
			command = "replan"
		}
		w.clarification = command
		return fmt.Errorf("架构师待确认 · %s\n请用 /devflow %s <补充说明> 继续规划", cleanLine(question), command)
	}
	plan, err := queue.Decode(goal, answer)
	if err != nil {
		return err
	}
	if old.Current() != nil {
		if old.Index+len(plan.Tasks) > 32 {
			return errors.New("重排后总任务数不可超过 32")
		}
		plan.Tasks = append(old.Tasks[:old.Index:old.Index], plan.Tasks...)
		plan.Index = old.Index
	}
	if err := w.flow.CheckSpace(handoffBudget * (len(plan.Tasks) - plan.Index)); err != nil {
		return err
	}
	w.record.Brief = ""
	w.record.Plan = plan
	return nil
}

func (w *work) execute(run context.Context, ctx sdk.Context, single bool) (string, error) {
	p := &w.record.Plan
	for p.Current() != nil {
		if run.Err() != nil {
			p.Phase = queue.Paused
			if err := w.save(ctx); err != nil {
				return "", err
			}
			return p.Display(), run.Err()
		}
		key, _, _, err := hostScope(ctx)
		if err != nil {
			return "", err
		}
		if key != w.key {
			return "", errors.New("派发前发现模型或权限发生改变")
		}
		if err := p.Begin(); err != nil {
			return "", err
		}
		task := p.Current()
		if err := w.save(ctx); err != nil {
			return "", err
		}
		step := p.Index + 1
		w.log.Write(trace.Event{Event: "step.start", Role: string(task.Role), Step: step, Attempt: task.Attempt})
		prompt := task.Task
		if task.Check != "" {
			prompt += "\n验收条件：" + task.Check + "；本步要求的工具回执：" + strings.Join(task.Require, ",") + `。先使用工具执行和核实。最后只输出 JSON {"status":"complete","summary":"可跨角色共享的结果、变更及验证摘要","pending":[]}。有待确认事项放入 pending 字符串数组并标为 blocked。验收未通过或缺少授权时 status 用 blocked。禁止输出敏感信息。`
		}
		previous := w.lastHandoff().To
		answer, err := w.dispatch(run, ctx, task.Role, prompt)
		// Preserve fast queue transitions even when the footer has already
		// advanced to another step by the time the user looks at it.
		if ctx.Mode() == "tui" && task.Check != "" && previous != "" && previous != task.Role {
			if accepted := w.lastHandoff(); accepted.To == task.Role {
				showRouteEntry(ctx, fmt.Sprintf("› 第 %d 步  %s", step, handoffLabel(accepted)))
			}
		}
		if err != nil {
			p.Phase = queue.Unknown
		} else {
			session := w.children[task.Role]
			evidence := session.evidence
			if task.Check != "" && task.Role == roles.Developer && session.eff.files != nil && session.eff.files.verified {
				evidence = append(evidence, "validation:flow_verify")
				w.log.Write(trace.Event{Event: "verification.passed", Role: string(task.Role), Step: step})
			}
			if session.failedTool && task.Check != "" {
				evidence = nil
			}
			err = p.Finish(answer, evidence)
			if err == nil && task.Role == roles.Developer && task.Check != "" && session.eff.files != nil {
				session.eff.files.accept(ctx)
			}
			w.record.Brief = task.Summary
			if task.Check == "" {
				var handoff queue.Handoff
				answer, handoff = queue.SplitHandoff(answer)
				w.record.Brief = handoff.Text()
				if session.failedTool {
					p.Phase = queue.Review
					w.record.Brief = "有工具调用未成功，请核对结果。"
					answer += "\n" + w.record.Brief
				} else if len(handoff.Pending) > 0 {
					p.Phase = queue.Review
				}
				if p.Phase == queue.Review {
					answer += "\n" + w.nextHint()
				}
				task.Summary = w.record.Brief
			}
			if err == nil && w.record.Brief != "" && !session.failedTool {
				label := "已完成"
				if task.Check == "" {
					label = "单项答复"
				}
				if err = w.flow.ShareFrom(task.Role, fmt.Sprintf("任务 %d (%s) %s：%s", step, task.Role, label, w.record.Brief)); err != nil {
					w.broken = true
					return "", err
				}
			}
			if single && p.Phase == queue.Ready {
				p.Phase = queue.Paused
			}
		}
		w.log.Write(trace.Event{Event: "step.end", Step: step, Role: string(task.Role), Attempt: task.Attempt, Status: string(p.Phase)})
		if saveErr := w.save(ctx); saveErr != nil {
			return "", saveErr
		}
		if err != nil {
			if task.Summary != "" {
				err = fmt.Errorf("%w · %s", err, task.Summary)
			}
			return "", fmt.Errorf("步骤 %d 状态 %s: %w", step, p.Phase, err)
		}
		if task.Check == "" {
			return fmt.Sprintf("[%s] %s", task.Role, answer), nil
		}
		if single {
			break
		}
	}
	if w.completedQueue() {
		// Delivery is local. Keep each live role's next request append-only
		// without copying messages or advancing its public handoff cursor.
		for _, s := range w.children {
			s.eff.afterDelivery = true
		}
	}
	return p.Display(), nil
}
