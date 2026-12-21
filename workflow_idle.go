package devflow

import (
	"fmt"

	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// The grant belongs to one live queue snapshot and one settlement. Never
// reconstruct it from a persisted threshold entry after reload or branching.
func (c *controller) takeCompactDispatchLocked(aborted bool) bool {
	grant := c.compactDispatch
	c.compactDispatch = nil
	return grant != nil && grant == c.wf && !aborted && c.lastAssistantStop == "stop" &&
		!c.userStopRequested && !grant.HasUnknownOutcome() && grant.NextReadyTask() != nil
}

// Only report a stall after PiG has settled. agent_end can still be followed
// by a long compaction, a retry, or another tool turn.
func (c *controller) idleHintLocked() string {
	if c.agentActive {
		return ""
	}
	return idleWorkflowHint(c.wf, c.userStopRequested, c.roleRecoveryPending)
}

func (c *controller) warnIfIdle(ctx sdk.Context) {
	c.mu.Lock()
	hint := c.idleHintLocked()
	changed := hint != c.lastIdleHint
	c.lastIdleHint = hint
	c.mu.Unlock()
	if changed && hint != "" {
		ctx.Notify("DevFlow · "+hint, "warning")
	}
}

func idleWorkflowHint(wf *workflow.State, stopped, recovery bool) string {
	switch {
	case !wf.Active():
		return ""
	case wf.HasUnknownOutcome():
		return "任务结果未知，自动派发已暂停。核对副作用后执行 /devflow retry --confirm-unknown。"
	case stopped:
		return "用户已停止自动执行。要继续请执行 /devflow resume。"
	case wf.Status == workflow.StatusPaused:
		if wf.PauseReason == workflow.PauseReview {
			return "规划待审阅。确认后执行 /devflow resume。"
		}
		return "任务已阻塞。用 /devflow status 查看原因，解决后执行 /devflow resume。"
	case wf.Status == workflow.StatusReplanning:
		return "重规划尚未提交。执行 /devflow resume 重新派发给架构师。"
	case wf.CurrentTaskID != "":
		if task := wf.CurrentTask(); task != nil && recovery {
			return fmt.Sprintf("任务 %s 尚未结束。请执行 /devflow role %s 确认职责，再发送「继续当前任务」。", task.ID, task.Role)
		}
		return fmt.Sprintf("回合已结束，任务 %s 未报告完成或阻塞。核对进度后发送「继续当前任务」。", wf.CurrentTaskID)
	case wf.NextReadyTask() == nil:
		return "没有满足依赖的待派发任务。请用 /devflow status 核对队列，必要时输入「重规划：调整任务依赖」。"
	case recovery:
		return "职责待确认，自动派发已暂停。执行 /devflow resume 确认下一任务角色并继续。"
	default:
		return "会话空闲，下一任务尚未派发。执行 /devflow resume 继续。"
	}
}
