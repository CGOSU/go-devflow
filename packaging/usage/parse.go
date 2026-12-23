package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type tokenUsage struct {
	Input, Output, CacheRead, CacheWrite int64
	Cost                                 struct {
		Input, CacheRead, CacheWrite, Total *float64
		TotalFromProvider                   bool
	}
}

func (e *usageEvent) setUsage(u *tokenUsage) {
	e.Input, e.Output = max(0, u.Input), max(0, u.Output)
	e.CacheRead, e.CacheWrite = max(0, u.CacheRead), max(0, u.CacheWrite)
	c := u.Cost
	e.CostSource = "unknown"
	if c.Total != nil && *c.Total >= 0 {
		e.Cost = *c.Total
		if c.TotalFromProvider {
			e.CostSource = "provider"
		} else if e.Cost > 0 || e.Input+e.Output+e.CacheRead+e.CacheWrite == 0 {
			e.CostSource = "estimated"
		}
	}
	// Reprice only cached input at this request's own input rate. An
	// aggregate (e.g. subagent) total alone cannot establish that rate.
	if e.Input == 0 || c.Input == nil || *c.Input <= 0 || e.CacheRead+e.CacheWrite == 0 {
		return
	}
	saved := *c.Input / float64(e.Input) * (float64(e.CacheRead) + float64(e.CacheWrite))
	for _, part := range []struct {
		tokens int64
		cost   *float64
	}{{e.CacheRead, c.CacheRead}, {e.CacheWrite, c.CacheWrite}} {
		if part.tokens > 0 {
			if part.cost == nil || *part.cost < 0 {
				return
			}
			saved -= *part.cost
		}
	}
	if !math.IsInf(saved, 0) {
		e.CacheSavings, e.PricedCache = saved, true
	}
}

func timestampMS(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	if raw[0] == '"' {
		t, err := time.Parse(time.RFC3339Nano, strings.Trim(string(raw), `"`))
		if err != nil {
			return 0
		}
		return t.UnixMilli()
	}
	ms, _ := strconv.ParseInt(string(raw), 10, 64)
	return ms
}

var previewHeader = regexp.MustCompile(`^\[DevFlow 已精简 [^\n]+? · 省≈([0-9]+(?:\.[0-9]+)?)([kM]?) tok \(-[0-9]+%\) · [^\n]+ · 归档 df_[^\]\n]+\]`)

func legacyPreview(content json.RawMessage) int64 {
	var parts []struct{ Type, Text string }
	if json.Unmarshal(content, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" {
		return 0
	}
	m := previewHeader.FindStringSubmatch(parts[0].Text)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	switch m[2] {
	case "k":
		n *= 1000
	case "M":
		n *= 1000000
	}
	return max(0, int64(math.Round(n)))
}

func parseEntry(line []byte, source string, lineNo int) (usageEvent, bool) {
	var entry struct {
		Type, ID, Cwd, CustomType, Provider, Model string
		Timestamp, Data                            json.RawMessage
		Usage                                      *tokenUsage
		Message                                    struct {
			Role, Provider, Model, ResponseModel string
			Timestamp, Content                   json.RawMessage
			DurationMS                           int64
			Usage                                *tokenUsage
		}
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type == "" {
		return usageEvent{}, false
	}
	m := entry.Message
	e := usageEvent{Source: source, Line: lineNo, ID: entry.ID, TimeMS: timestampMS(entry.Timestamp), Kind: entry.Type}
	if e.TimeMS <= 0 {
		e.TimeMS = timestampMS(m.Timestamp)
	}
	if e.TimeMS <= 0 && entry.Type != "session" {
		return usageEvent{}, false
	}
	if e.ID == "" {
		e.ID = fmt.Sprintf("legacy:%d:%x", lineNo, sha256.Sum256(line))
	}
	var usage *tokenUsage
	switch entry.Type {
	case "session":
		e.Project = entry.Cwd
	case "message":
		e.Kind = m.Role
		switch m.Role {
		case "assistant":
			e.Model = cmp.Or(m.Provider, "unknown") + "/" + cmp.Or(m.ResponseModel, m.Model, "unknown")
			e.DurationMS = max(0, m.DurationMS)
			usage = m.Usage
		case "toolResult":
			usage = m.Usage
			if usage != nil {
				e.Model = "Tools/summaries"
			}
			e.L1Saved = legacyPreview(m.Content)
		}
	case "compaction", "branch_summary":
		e.Model, usage = "Tools/summaries", entry.Usage
	case "usage":
		e.Model, usage = cmp.Or(entry.Provider, "unknown")+"/"+cmp.Or(entry.Model, "unknown"), entry.Usage
	case "custom":
		switch entry.CustomType {
		case "devflow.workflow.v2", "devflow.workflow.received.v2":
			var v struct{ WorkflowID, Status string }
			if json.Unmarshal(entry.Data, &v) == nil && v.WorkflowID != "" {
				e.Kind, e.Workflow, e.Status = "workflow", v.WorkflowID, v.Status
			}
		case "devflow.workflow.transferred.v2":
			e.Kind = "transfer"
		case "devflow.usage.v1", "devflow.usage.progress.v1":
			var v struct {
				RunID, StartedAt, Seq                 int64
				DurationMS, L1Saved, L2Saved, L3Saved int64
			}
			if json.Unmarshal(entry.Data, &v) != nil || v.StartedAt <= 0 || v.StartedAt > e.TimeMS || v.DurationMS < 0 {
				return usageEvent{}, false
			}
			e.RunID, e.StartedAt = v.RunID, v.StartedAt
			e.L2Saved, e.L3Saved = max(0, v.L2Saved), max(0, v.L3Saved)
			if entry.CustomType == "devflow.usage.progress.v1" {
				if v.RunID <= 0 || v.Seq <= 0 || v.L2Saved < 0 || v.L3Saved < 0 {
					return usageEvent{}, false
				}
				e.Kind, e.Seq = "progress", v.Seq
			} else {
				e.Kind, e.DurationMS, e.L1Saved = "run", v.DurationMS, max(0, v.L1Saved)
			}
		case "pi-token-speed":
			var v struct {
				Version                 int
				Provider, Model         string
				OutputTokens, ElapsedMS int64
			}
			if json.Unmarshal(entry.Data, &v) != nil || v.Version != 1 || v.Provider == "" || v.Model == "" || v.OutputTokens <= 0 || v.ElapsedMS <= 0 {
				return usageEvent{}, false
			}
			e.Kind, e.Model, e.Output, e.DurationMS = "speed", v.Provider+"/"+v.Model, v.OutputTokens, v.ElapsedMS
		}
	}
	if usage != nil {
		e.setUsage(usage)
	}
	return e, true
}
