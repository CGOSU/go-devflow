package devflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"devflow/internal/handoff"
	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/trace"
	"devflow/internal/workflow"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

type roleEntryData struct {
	Role roles.Role `json:"role"`
}

type stopEntryData struct {
	Stopped bool   `json:"stopped"`
	Reason  string `json:"reason"`
}

type recoveryEntryData struct {
	Status string `json:"status"` // pending | acknowledged
	Reason string `json:"reason"`
}

func (c *controller) switchRoleTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:          policy.ToolSwitchRole,
		Label:         "切换职责",
		ExecutionMode: "sequential",
		Description:   "切换或确认当前 DevFlow 职责（architect、developer-test、docs-commit），自动应用该角色配置的模型与推理强度，并解除恢复门。",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"role": sdk.Schema{
					"type":        "string",
					"enum":        []string{string(roles.Architect), string(roles.Developer), string(roles.Docs)},
					"description": "目标职责",
				},
			},
			"required":             []string{"role"},
			"additionalProperties": false,
		},
		Execute: func(ctx sdk.Context, args map[string]any) (any, error) {
			raw, _ := args["role"].(string)
			role, ok := roles.Parse(raw)
			if !ok {
				return nil, fmt.Errorf("无效角色 %q，可选 architect、developer-test、docs-commit", raw)
			}
			return c.switchRole(ctx, role, "")
		},
	}
}

func (c *controller) switchRole(ctx sdk.Context, role roles.Role, taskHint string) (string, error) {
	if !role.Valid() {
		return "", fmt.Errorf("未知角色 %q", role)
	}
	cfg, err := c.effectiveConfig(ctx.Cwd())
	if err != nil {
		return "", err
	}
	info, _ := ctx.GetModelInfo()
	hostProvider, hostModel := "", ""
	if info != nil {
		hostProvider, hostModel = info.Provider, info.ID
	}
	hostThinking, _ := ctx.GetThinkingLevel()
	profile := cfg.Resolve(role, hostProvider, hostModel, hostThinking)
	targetThinking := policy.Effort(role, profile.Thinking, taskHint)

	// Apply model if configured and different from host's active model.
	if profile.Model != "" {
		provider, id, ok := strings.Cut(profile.Model, "/")
		if !ok || provider == "" || id == "" {
			return "", fmt.Errorf("角色 %s 配置的模型格式无效：%q", role, profile.Model)
		}
		if provider != hostProvider || id != hostModel {
			model, err := ctx.ModelRegistry().Find(provider, id)
			if err != nil {
				return "", err
			}
			if model == nil {
				if extra, _, resolveErr := c.extra.resolve(ctx, provider, id); resolveErr == nil && extra != nil {
					model = extra
				}
			}
			if model == nil {
				return "", fmt.Errorf("角色 %s 配置的模型不可用：%s；请在 /devflow 中重新选择", role, profile.Model)
			}
			applied, err := ctx.SetModel(model)
			if err != nil {
				return "", fmt.Errorf("切换模型 %s 失败：%w", profile.Model, err)
			}
			if !applied {
				return "", fmt.Errorf("切换模型 %s 失败：缺少可用凭据或宿主拒绝", profile.Model)
			}
		}
	}

	// Apply thinking level if specified and supported.
	if targetThinking != "" {
		if cur, err := ctx.GetThinkingLevel(); err == nil && cur != targetThinking {
			if info, err := ctx.GetModelInfo(); err == nil && info != nil {
				if m, _ := ctx.ModelRegistry().Find(info.Provider, info.ID); m != nil {
					supported := sdk.GetSupportedThinkingLevels(m)
					if len(supported) > 0 && !slices.Contains(supported, targetThinking) {
						targetThinking = ""
					}
				}
			}
			if targetThinking != "" {
				ctx.SetThinkingLevel(targetThinking)
			}
		}
	}

	c.mu.Lock()
	prev := c.activeRole
	wasRecovery := c.roleRecoveryPending
	c.activeRole = role
	c.compactDispatch = nil
	c.roleRecoveryPending = false
	c.mu.Unlock()

	_ = ctx.AppendEntry(entryRole, roleEntryData{Role: role})
	if wasRecovery {
		_ = ctx.AppendEntry(entryRecovery, recoveryEntryData{Status: "acknowledged", Reason: string(role)})
	}
	c.recordTrace(trace.Event{Event: "role.switched", Role: string(role), Status: string(prev)})
	c.refreshStatus(ctx)

	actualModel := c.statusModelLabel(ctx)
	actualThinking, _ := ctx.GetThinkingLevel()
	return fmt.Sprintf("已确认职责：%s（%s）· 模型 %s · 推理 %s", role.Label(), role, actualModel, actualThinking), nil
}

func (c *controller) enterRoleRecovery(ctx sdk.Context, reason string) {
	c.mu.Lock()
	c.armRecoveryLocked(reason)
	c.mu.Unlock()
	_ = ctx.AppendEntry(entryRecovery, recoveryEntryData{Status: "pending", Reason: reason})
	c.refreshStatus(ctx)
}

func (c *controller) armRecoveryLocked(reason string) {
	// Only a new threshold recovery at a ready task boundary can be
	// acknowledged by the scheduler. A replaced queue invalidates it.
	c.compactDispatch = nil
	if reason == "threshold" && c.agentActive && !c.roleRecoveryPending && !c.userStopRequested &&
		c.wf.NextReadyTask() != nil && !c.wf.HasUnknownOutcome() {
		c.compactDispatch = c.wf
	} else {
		c.autoHandoff = nil
	}
	c.roleRecoveryPending = true
}

func (c *controller) setUserStop(ctx sdk.Context, stopped bool, reason string) {
	c.mu.Lock()
	c.userStopRequested = stopped
	if stopped {
		c.compactDispatch = nil
		c.autoHandoff = nil
	}
	c.mu.Unlock()
	_ = ctx.AppendEntry(entryStop, stopEntryData{Stopped: stopped, Reason: reason})
	c.refreshStatus(ctx)
}

// Return a ready queue only on the initial start of an automatic transfer.
// Reloading the same log must never replay this dispatch.
func (c *controller) restoreSession(ctx sdk.Context, reason string) *workflow.State {
	c.mu.Lock()
	c.activeRole = ""
	c.compactDispatch = nil
	c.lastIdleHint = ""
	c.agentActive = false
	c.lastAssistantStop = ""
	c.checkpoint = taskCheckpoint{}
	c.ordinary = ordinarySession{}
	c.wf = nil
	c.handoffPkg = nil
	c.autoHandoff = nil
	c.transferred = nil
	c.roleRecoveryPending = false
	c.userStopRequested = false
	c.replanDispatched = false
	c.projectHash = ""
	c.activeTools = map[string]bool{}
	c.obs.Reset()
	c.loops.Reset()
	c.mu.Unlock()

	branch, _ := ctx.GetBranch()
	entries, hasConversation := branchCustomEntries(ctx, branch)
	sid, _ := ctx.GetSessionID()
	c.restoreObservations(ctx, sid)

	var (
		restoredRole     roles.Role
		restoredWF       *workflow.State
		transferred      *workflow.State
		restoredStop     bool
		restoredRecovery bool
		hasRecoveryEntry bool
		restoredHandoff  *handoff.Packet
		incoming         bool
		checkpoint       taskCheckpoint
	)

	for _, e := range entries {
		switch e.CustomType {
		case entryRole:
			var d roleEntryData
			if json.Unmarshal(e.Data, &d) == nil && d.Role.Valid() {
				restoredRole = d.Role
			}
		case entryStop:
			var d stopEntryData
			if json.Unmarshal(e.Data, &d) == nil {
				restoredStop = d.Stopped
			}
		case entryRecovery:
			var d recoveryEntryData
			if json.Unmarshal(e.Data, &d) == nil {
				hasRecoveryEntry = true
				restoredRecovery = d.Status == "pending"
			}
		case entryCheckpoint:
			var p taskCheckpoint
			if json.Unmarshal(e.Data, &p) == nil {
				checkpoint = p
			}
		case entryTransferred:
			var id string
			if restoredWF != nil && json.Unmarshal(e.Data, &id) == nil && id == restoredWF.WorkflowID {
				transferred = restoredWF
				restoredWF = nil
				restoredHandoff = nil
				incoming = false
			}
		case entryWorkflow, entryAutoWorkflow:
			var st workflow.State
			if json.Unmarshal(e.Data, &st) == nil && st.Version == workflow.SchemaVersion && st.WorkflowID != "" {
				if st.SessionID == "" || sid == "" || st.SessionID == sid {
					cp := st
					cp.SessionID = sid
					restoredWF = &cp
					transferred = nil
					incoming = e.CustomType == entryAutoWorkflow
				}
			}
		case handoff.EntryType:
			var pkg handoff.Packet
			if json.Unmarshal(e.Data, &pkg) == nil && pkg.Goal != "" {
				cp := pkg
				restoredHandoff = &cp
			}
		}
	}

	// Safety Gate 3: if a workflow had an in-progress task when the session closed/crashed,
	// mark it outcomeUnknown rather than silently replaying it.
	freshTransfer := incoming && reason == "new" && !restoredStop && !restoredRecovery && !restoredWF.HasUnknownOutcome()
	liveCheckpoint := freshTransfer && c.canCheckpoint && checkpoint.matches(restoredWF)
	if restoredWF != nil && restoredWF.CurrentTaskID != "" && !liveCheckpoint {
		if restoredWF.MarkCurrentUnknown("会话重启或恢复时该任务仍在执行中，结果未知，请先核对副作用") {
			_ = ctx.AppendEntry(entryWorkflow, restoredWF)
		}
	}

	// Safety Gate 1: re-arm role recovery when reopening/reloading a session that already has history.
	rearmReasons := map[string]bool{"startup": true, "resume": true, "reload": true, "fork": true}
	if rearmReasons[reason] && hasConversation && (!hasRecoveryEntry || !restoredRecovery) {
		restoredRecovery = true
		_ = ctx.AppendEntry(entryRecovery, recoveryEntryData{Status: "pending", Reason: reason})
	}

	var history ordinaryProgress
	if c.canCheckpoint && reason != "new" && !restoredWF.Active() && transferred == nil {
		history = ordinaryHistory(branch, entries, sid)
	}
	c.mu.Lock()
	c.ordinary.progress = history
	c.activeRole = restoredRole
	c.wf = restoredWF
	c.transferred = transferred
	c.userStopRequested = restoredStop
	c.roleRecoveryPending = restoredRecovery
	c.handoffPkg = restoredHandoff
	if liveCheckpoint || checkpoint.matches(transferred) {
		c.checkpoint = checkpoint
	}
	c.mu.Unlock()

	c.bar.reset(ctx)
	c.refreshStatus(ctx)
	if freshTransfer && (liveCheckpoint || restoredWF.NextReadyTask() != nil) {
		return restoredWF
	}
	if reason == "new" && c.canCheckpoint && restoredWF == nil && !restoredStop && !restoredRecovery &&
		len(entries) == 1 && entries[0].CustomType == entryOrdinaryReceived {
		c.receiveOrdinary(ctx, sid, entries[0])
	}
	return nil
}

func (c *controller) persistWorkflow(ctx sdk.Context, wf *workflow.State) error {
	if wf == nil {
		return errors.New("空工作流状态")
	}
	if err := ctx.AppendEntry(entryWorkflow, wf); err != nil {
		return err
	}
	c.mu.Lock()
	c.wf = wf
	c.ordinary = ordinarySession{}
	if !c.checkpoint.matches(wf) {
		c.checkpoint = taskCheckpoint{}
	}
	c.transferred = nil
	c.autoHandoff = nil
	c.handoffPkg = nil
	c.lastIdleHint = ""
	if wf.Status != workflow.StatusReplanning {
		c.replanDispatched = false
	}
	c.mu.Unlock()
	c.refreshStatus(ctx)
	return nil
}
