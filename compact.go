package devflow

import (
	"context"
	"time"

	"devflow/internal/sol"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func compactSettings(ctx sdk.Context, model string) sdk.CompactionSettings {
	settings := sdk.DefaultCompactionSettings
	config, err := ctx.GetSettings()
	if err != nil {
		settings.Enabled = false
		return settings
	}
	values, _ := config["compaction"].(map[string]any)
	if values["enabled"] == false {
		settings.Enabled = false
	}
	overrides, _ := values["modelOverrides"].(map[string]any)
	specific, _ := overrides[model].(map[string]any)
	for _, fields := range []map[string]any{values, specific} {
		if n := number(fields["reserveTokens"]); n != nil && *n >= 0 {
			settings.ReserveTokens = int(*n)
		}
		if n := number(fields["keepRecentTokens"]); n != nil && *n >= 0 {
			settings.KeepRecentTokens = int(*n)
		}
	}
	return settings
}

func removableTokens(projection sdk.SessionProjection, keep int) int {
	// Use the effective projected messages, never price a raw result that
	// ObservationPack has already replaced or a non-model archive entry.
	entries := make([]map[string]any, 0, len(projection.Messages))
	for _, m := range projection.Messages {
		entries = append(entries, map[string]any{"type": "message", "message": m})
	}
	cut := sdk.FindCutPoint(entries, 0, len(entries), keep)
	total := 0
	for _, m := range projection.Messages[:cut.FirstKeptEntryIndex] {
		if m["role"] != "system" {
			total += sdk.EstimateTokens(m)
		}
	}
	return total
}

// The next prompt already exists. Never cancel, retry, or send an extra
// "continue" prompt. On failure PiG keeps its normal overflow protection.
func (s *child) compactBeforePrompt(ctx context.Context, forecast int) bool {
	e := s.eff
	settings := e.settings
	used := e.budget.Previous
	if !e.cfg.Compact || !settings.Enabled || used <= settings.KeepRecentTokens+sol.SummaryTokens || e.window <= settings.ReserveTokens {
		return false
	}
	// Skip the projection if even the upper bound cannot pay for a summary.
	ratio := e.cfg.RatioValue()
	if e.budget.Decision(e.window, settings.ReserveTokens, used-settings.KeepRecentTokens, forecast, ratio) == "" {
		return false
	}
	enabled, err := s.AutoCompactionEnabled()
	if err != nil || !enabled {
		return false
	}
	idle, err := s.IsIdle()
	if err != nil || !idle {
		return false
	}
	projection, err := e.manager.BuildSessionProjection()
	if err != nil {
		return false
	}
	removable := removableTokens(projection, settings.KeepRecentTokens)
	reason := e.budget.Decision(e.window, settings.ReserveTokens, removable, forecast, ratio)
	if reason == "" || ctx.Err() != nil {
		return false
	}
	event := trace.Event{Event: "sol.compact", Status: reason, Forecast: forecast, Tokens: &used, Window: e.window}
	if s.bar != nil {
		s.bar.observe(true, "auto_compaction_start", nil)
		defer s.bar.observe(true, "auto_compaction_end", nil)
	}
	started := time.Now()
	result, err := s.Compact(ctx, "保留当前角色的职责、用户约束、未解决问题、可核查的证据和仍有用的 obs_recall 编号。不要自行执行下一步。")
	ms := time.Since(started).Milliseconds()
	event.ElapsedMS = &ms
	if err != nil {
		event.Status = "fallback"
	} else {
		after := used - removable + sol.SummaryTokens
		if result.EstimatedTokensAfter != nil {
			after = *result.EstimatedTokensAfter
		}
		event.SavedTokens = used - after
		if result.Usage != nil {
			event.Usage = usageFields(result.Usage)
		}
		e.budget.Compacted(after, ratio)
	}
	e.report(event)
	return true
}
