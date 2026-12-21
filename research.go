package devflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/trace"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const (
	maxResearchOutputBytes = 12 << 10
	researchTimeout        = 3 * time.Minute
)

func (c *controller) researchTool() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:          policy.ToolResearch,
		Label:         "独立只读调研",
		ExecutionMode: "sequential",
		Description:   "在隔离的只读子会话中调研一个明确问题（仅开放 read/grep/find/ls，限时 3 分钟）。限定目录和关注点，只把精炼结论带回主会话。",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"task": sdk.Schema{
					"type":        "string",
					"minLength":   1,
					"maxLength":   8192,
					"description": "明确要调研的问题、关注目录和需要返回的结论要点",
				},
			},
			"required":             []string{"task"},
			"additionalProperties": false,
		},
		Execute: c.executeResearch,
	}
}

func (c *controller) executeResearch(ctx sdk.Context, args map[string]any) (any, error) {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return nil, errors.New("仅在受信任项目中可使用独立只读调研")
	}
	task, _ := args["task"].(string)
	task = strings.TrimSpace(task)
	if task == "" {
		return nil, errors.New("缺少调研问题 task")
	}
	cfg, err := c.effectiveConfig(ctx.Cwd())
	if err != nil {
		return nil, err
	}
	info, err := ctx.GetModelInfo()
	if err != nil || info == nil || info.ID == "" {
		return nil, errors.New("请先在 PiG 中选择模型")
	}
	hostThinking, _ := ctx.GetThinkingLevel()
	profile := cfg.Resolve(roles.Architect, info.Provider, info.ID, hostThinking)
	provider, modelID, _ := strings.Cut(profile.Model, "/")
	model, runtime, err := c.extra.resolve(ctx, provider, modelID)
	if err != nil || model == nil {
		return nil, fmt.Errorf("无法解析调研模型 %s：%v", profile.Model, err)
	}

	active, _ := ctx.GetActiveTools()
	var readTools []string
	for _, name := range []string{"read", "grep", "find", "ls"} {
		for _, a := range active {
			if a == name {
				readTools = append(readTools, name)
				break
			}
		}
	}
	if len(readTools) == 0 {
		readTools = []string{"read", "grep", "find", "ls"}
	}

	opts := sdk.CreateAgentSessionOptions{
		Cwd:           ctx.Cwd(),
		Model:         model,
		ModelRuntime:  runtime,
		ThinkingLevel: policy.Effort(roles.Architect, profile.Thinking, task),
		InMemory:      true,
		Tools:         readTools,
		ExcludeTools:  []string{"mcp__*", "edit", "write", "bash", "codemode"},
		Resources: sdk.ResourceOptions{
			NoExtensions:      true,
			NoSkills:          true,
			NoPromptTemplates: true,
			NoThemes:          true,
			AppendSystemPrompt: []string{
				"你是独立只读代码调研助手。仅使用 read/grep/find/ls 核对真实代码与行号，禁止猜测。限时 3 分钟，先搜索再按需读取片段。优先返回关键文件路径与行号、调用链或根因、风险与未确认项。",
			},
		},
	}

	started := time.Now()
	session, err := ctx.CreateAgentSession(opts)
	if err != nil {
		return nil, fmt.Errorf("创建只读调研子会话失败：%w", err)
	}
	defer session.Dispose()

	promptErr := promptResearch(ctx.Done(), session, task)
	// Even a failed run can have completed billable turns. Read the isolated
	// session once, without copying its transcript into the main session.
	if err := recordResearchUsage(ctx, session, provider, modelID); err != nil {
		ctx.Notify("DevFlow · 未能记录调研子会话用量："+err.Error(), "warning")
	}
	if promptErr != nil {
		return nil, promptErr
	}
	answer, err := session.GetLastAssistantText()
	if err != nil {
		return nil, err
	}
	if answer == nil || strings.TrimSpace(*answer) == "" {
		return nil, errors.New("调研子会话未返回结论")
	}

	ms := time.Since(started).Milliseconds()
	c.recordTrace(trace.Event{Event: "research.done", Model: profile.Model, ElapsedMS: &ms})

	out := strings.TrimSpace(*answer)
	if len(out) > maxResearchOutputBytes {
		out = out[:maxResearchOutputBytes] + "\n...[已截断]"
	}
	return "[DevFlow 独立只读调研结论]\n" + out, nil
}

type researchSession interface {
	Prompt(context.Context, string, ...sdk.PromptOptions) error
	Steer(string, ...sdk.PromptImage) error
}

func promptResearch(done <-chan struct{}, session researchSession, task string) error {
	select {
	case <-done:
		return fmt.Errorf("调研子会话已取消：%w", context.Canceled)
	default:
	}
	run, cancel := context.WithTimeout(context.Background(), researchTimeout)
	go func() {
		select {
		case <-done:
			cancel()
		case <-run.Done():
		}
	}()

	// Give the child a chance to report partial findings before the hard stop.
	reminded := make(chan struct{})
	timer := time.AfterFunc(researchTimeout-time.Minute, func() {
		defer close(reminded)
		if run.Err() == nil {
			_ = session.Steer("调研时间即将用完。请停止调用工具，立即汇总已核实的证据和未确认项。")
		}
	})
	expand := false
	err := session.Prompt(run, task, sdk.PromptOptions{Source: "extension", ExpandPromptTemplates: &expand})
	// PiG can return nil after aborting a child. Snapshot the cause before
	// accounting for usage or disposing the session.
	if cause := run.Err(); cause != nil {
		err = cause
	}
	cancel()
	if !timer.Stop() {
		<-reminded
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("调研子会话超时（上限 %v），请缩小目录或问题范围后再调研：%w", researchTimeout, err)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("调研子会话已取消：%w", err)
	case err != nil:
		return fmt.Errorf("调研子会话执行失败：%w", err)
	}
	return nil
}

func recordResearchUsage(ctx sdk.Context, session *sdk.AgentSession, provider, model string) error {
	stats, err := session.GetSessionStats()
	if err != nil {
		return err
	}
	t := stats.Tokens
	if t == (sdk.SessionStatsTokens{}) && stats.Cost == 0 {
		return nil
	}
	return ctx.AppendUsage(sdk.UsageRecord{
		Kind: "subagent", Provider: provider, Model: model, Note: policy.ToolResearch,
		Usage: map[string]any{
			"input": t.Input, "output": t.Output, "cacheRead": t.CacheRead, "cacheWrite": t.CacheWrite,
			"totalTokens": t.Total, "cost": map[string]any{"total": stats.Cost},
		},
	})
}
