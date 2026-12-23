package main

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type observation struct {
	usageEvent
	date             string
	activeMS, waitMS int64
}

// Replay each file in log order before applying filters. Planning precedes the
// first workflow snapshot, and a terminal snapshot may precede the final reply.
func sessionObservations(events []usageEvent) []observation {
	out := make([]observation, len(events))
	var project, workflow, model string
	var terminal bool
	var first int
	for i, e := range events {
		o := &out[i]
		o.usageEvent = e
		o.date = time.UnixMilli(e.TimeMS).Format(time.DateOnly)
		switch e.Kind {
		case "session":
			project = e.Project
		case "user":
			first = i
			if terminal {
				workflow, terminal = "", false
			}
		case "workflow":
			if workflow == "" && e.Status != "completed" && e.Status != "cancelled" {
				for j := first; j < i; j++ {
					out[j].Workflow = e.Workflow
				}
			}
			workflow = e.Workflow
			terminal = e.Status == "completed" || e.Status == "cancelled"
		case "transfer":
			terminal = true
		case "progress":
			// PiG fires message_end before persisting that assistant reply.
			if i+1 < len(events) && events[i+1].Kind == "assistant" {
				o.Model = events[i+1].Model
			}
		case "assistant":
			if model == "" {
				for j := 0; j < i; j++ {
					if out[j].Model == "" {
						out[j].Model = e.Model
					}
				}
			}
			model = e.Model
		}
		o.Project, o.Workflow = project, workflow
		o.Model = cmp.Or(o.Model, model)
		if e.Kind == "run" {
			first = i + 1
			if terminal {
				workflow, terminal = "", false
			}
		}
	}
	return out
}

// Infer activity only when no run timer exists. Work on the unique events
// after replay so a fork keeps the right workflow but no copied time gaps.
func measureSession(session []observation) {
	var previous *observation
	var boundary int
	for i := range session {
		o := &session[i]
		if o.Kind == "speed" || o.Kind == "progress" {
			continue
		}
		if previous != nil && previous.date == o.date {
			delta := o.TimeMS - previous.TimeMS
			if previous.Kind != "run" && delta > 0 && delta <= 5*60*1000 {
				o.activeMS = delta
			}
			if o.Kind == "assistant" && previous.Kind != "assistant" && delta > 0 && delta <= 30*60*1000 {
				o.waitMS = delta
			}
		}
		if o.Kind == "assistant" && o.DurationMS > 0 {
			o.waitMS = o.DurationMS
		}
		if o.Kind == "run" {
			start := i
			for start > boundary && session[start-1].TimeMS >= o.StartedAt {
				start--
			}
			// PiG can log model, role, system and dispatch metadata before
			// agent_start. Keep older unmeasured work when resuming a log,
			// but exclude setup and idle gaps preceding the measured run.
			for j := start - 1; j >= boundary; j-- {
				prev := &session[j]
				if prev.CostSource != "" || prev.Kind == "assistant" || prev.Kind == "toolResult" {
					break
				}
				prev.activeMS = 0
			}
			// Partition the measured interval by message completion, including
			// turns that changed model. Avoid counting rounded L1 headers again.
			var elapsed int64
			for j := start; j < i; j++ {
				part := &session[j]
				if part.Kind == "speed" || part.Kind == "progress" {
					continue
				}
				// System setup can occur after agent_start but before the
				// prompt that eventually creates this workflow.
				if part.Workflow == "" {
					part.Workflow = o.Workflow
				}
				offset := min(o.DurationMS, max(elapsed, part.TimeMS-o.StartedAt))
				part.activeMS = offset - elapsed
				part.L1Saved = 0
				elapsed = offset
			}
			o.activeMS = o.DurationMS - elapsed
			boundary = i + 1
		}
		previous = o
	}
}

func (o observation) matches(f options) bool {
	_, model, _ := strings.Cut(o.Model, "/")
	return (f.Start == "" || o.date >= f.Start) && (f.End == "" || o.date <= f.End) &&
		(f.Workflow == "" || f.Workflow == o.Workflow) &&
		(f.Project == "" || f.Project == o.Project || f.Project == filepath.Base(o.Project)) &&
		(f.Model == "" || f.Model == o.Model || f.Model == model)
}

func (o observation) label(group string) string {
	switch group {
	case "workflow":
		return cmp.Or(o.Workflow, "(无工作流)")
	case "project":
		return cmp.Or(o.Project, "(未知项目)")
	case "date":
		return o.date
	default:
		return cmp.Or(o.Model, "unknown/unknown")
	}
}

type span struct{ first, last int64 }
type sessionDay struct{ file, date string }
type counter struct {
	row
	sessions                map[string]bool
	spans                   map[sessionDay]span
	generationMS, generated int64
	activeMS, waitMS        int64
}

func newCounter(name string) *counter {
	return &counter{row: row{Name: name}, sessions: make(map[string]bool), spans: make(map[sessionDay]span)}
}

func (c *counter) add(o observation) {
	if o.Kind == "progress" {
		c.sessions[o.Source] = true
		c.PendingRuns++
		c.L2Saved += o.L2Saved
		c.L3Saved += o.L3Saved
		return
	}
	if o.Kind == "speed" || (o.Kind == "assistant" && o.Output > 0 && o.DurationMS > 0) {
		c.generationMS += o.DurationMS
		c.generated += o.Output
	}
	if o.Kind == "speed" {
		return
	}
	if o.TimeMS > 0 {
		k := sessionDay{o.Source, o.date}
		s := c.spans[k]
		if s.first == 0 || o.TimeMS < s.first {
			s.first = o.TimeMS
		}
		s.last = max(s.last, o.TimeMS)
		c.spans[k] = s
	}
	if o.CostSource != "" || o.Kind == "run" || o.L1Saved > 0 {
		c.sessions[o.Source] = true
	}
	c.activeMS += o.activeMS
	c.waitMS += o.waitMS
	c.L1Saved += o.L1Saved
	c.L2Saved += o.L2Saved
	c.L3Saved += o.L3Saved
	if o.Kind == "run" {
		c.MeasuredRuns++
	}
	if o.CostSource == "" {
		return
	}
	c.Calls++
	c.Input += o.Input
	c.Output += o.Output
	c.CacheRead += o.CacheRead
	c.CacheWrite += o.CacheWrite
	c.Cost += o.Cost
	c.CacheSavings += o.CacheSavings
	if o.CacheRead+o.CacheWrite > 0 {
		c.CacheCalls++
	}
	if o.PricedCache {
		c.PricedCacheCalls++
	}
	if o.CostSource == "unknown" {
		c.UnpricedCalls++
	}
	if c.CostSource == "" {
		c.CostSource = o.CostSource
	} else if c.CostSource != o.CostSource {
		c.CostSource = "mixed"
	}
}

func (c *counter) result() row {
	r := c.row
	r.ActiveSeconds = float64(c.activeMS) / 1000
	r.ModelWaitSeconds = float64(c.waitMS) / 1000
	r.Sessions = len(c.sessions)
	r.CostSource = cmp.Or(r.CostSource, "unknown")
	inputs := r.Input + r.CacheRead + r.CacheWrite
	r.Tokens = inputs + r.Output
	if inputs > 0 {
		r.CacheHitRate = float64(r.CacheRead) / float64(inputs)
	}
	if c.generationMS > 0 {
		r.AvgTPS = float64(c.generated) * 1000 / float64(c.generationMS)
	}
	var elapsed int64
	for _, s := range c.spans {
		elapsed += s.last - s.first
	}
	r.SessionSpanSeconds = float64(elapsed) / 1000
	return r
}

type runKey struct{ startedAt, id int64 }

func (e usageEvent) runKey() runKey { return runKey{e.StartedAt, e.RunID} }

// Progress entries are cumulative. Choose one snapshot across all copies of
// a run before filtering by date or model. A final always supersedes progress.
// Older finals have no run ID and still use the usual entry deduplication.
func latestUsage(events []usageEvent) map[runKey]*usageEvent {
	selected := make(map[runKey]*usageEvent)
	for i := range events {
		e := &events[i]
		if e.RunID == 0 {
			continue
		}
		key := e.runKey()
		prev := selected[key]
		if prev == nil || prev.Kind != "run" && (e.Kind == "run" || e.Seq > prev.Seq) {
			selected[key] = e
		}
	}
	return selected
}

func summarize(events []usageEvent, f options, checked time.Time) summary {
	s := summary{Start: f.Start, End: f.End, GroupBy: f.GroupBy, UpdatedAt: checked.Format(time.RFC3339), Rows: []row{}}
	groups := make(map[string]*counter)
	total := newCounter("合计")
	// Forks can copy an entire prefix. The short PiG entry ID alone is not
	// globally unique, so include timestamp and kind in the identity.
	type identity struct {
		id, kind  string
		timestamp int64
	}
	seen := make(map[identity]bool)
	selected := latestUsage(events)
	for len(events) > 0 {
		n := 1
		for n < len(events) && events[n].Source == events[0].Source {
			n++
		}
		all := sessionObservations(events[:n])
		session := all[:0]
		for i, o := range all {
			if o.RunID != 0 && selected[o.runKey()] != &events[i] {
				continue
			}
			key := identity{o.ID, o.Kind, o.TimeMS}
			if o.ID != "" && seen[key] {
				continue
			}
			seen[key] = true
			session = append(session, o)
		}
		events = events[n:]
		measureSession(session)
		for _, o := range session {
			if !o.matches(f) {
				continue
			}
			name := o.label(f.GroupBy)
			if groups[name] == nil {
				groups[name] = newCounter(name)
			}
			groups[name].add(o)
			total.add(o)
		}
	}
	s.Total = total.result()
	for _, g := range groups {
		if len(g.sessions) > 0 {
			s.Rows = append(s.Rows, g.result())
		}
	}
	slices.SortFunc(s.Rows, func(a, b row) int {
		if f.GroupBy != "date" && a.Tokens != b.Tokens {
			return cmp.Compare(b.Tokens, a.Tokens)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return s
}
