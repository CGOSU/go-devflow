package main

type options struct {
	Start, End                                    string
	GroupBy, Project, Model, Workflow, DB, Output string
	Help, Version, Update, JSON, Details          bool
}

type summary struct {
	selection string // Display scope only. Keep the JSON report stable.
	Start     string `json:"start"`
	End       string `json:"end"`
	GroupBy   string `json:"groupBy"`
	Total     row    `json:"total"`
	Rows      []row  `json:"rows"`
	UpdatedAt string `json:"updatedAt"`
}

type row struct {
	Name               string  `json:"name"`
	Sessions           int     `json:"sessions"`
	Calls              int     `json:"calls"`
	Input              int64   `json:"input"`
	Output             int64   `json:"output"`
	CacheRead          int64   `json:"cacheRead"`
	CacheWrite         int64   `json:"cacheWrite"`
	Tokens             int64   `json:"tokens"`
	CacheHitRate       float64 `json:"cacheHitRate"`
	Cost               float64 `json:"cost"`
	CacheSavings       float64 `json:"cacheSavings"`
	CostSource         string  `json:"costSource"`
	UnpricedCalls      int     `json:"unpricedCalls"`
	CacheCalls         int     `json:"cacheCalls"`
	PricedCacheCalls   int     `json:"pricedCacheCalls"`
	AvgTPS             float64 `json:"avgTPS"`
	ActiveSeconds      float64 `json:"activeSeconds"`
	ModelWaitSeconds   float64 `json:"modelWaitSeconds"`
	SessionSpanSeconds float64 `json:"sessionSpanSeconds"`
	L1Saved            int64   `json:"l1Saved"`
	L2Saved            int64   `json:"l2Saved"`
	L3Saved            int64   `json:"l3Saved"`
	MeasuredRuns       int     `json:"measuredRuns"`
	PendingRuns        int     `json:"pendingRuns,omitempty"`
}

// Only accounting data is cached. No prompt, tool text or response bodies.
type usageEvent struct {
	Source       string `json:"-"`
	Line         int
	ID           string `json:",omitempty"`
	TimeMS       int64
	Kind         string
	Project      string  `json:",omitempty"`
	Model        string  `json:",omitempty"`
	Workflow     string  `json:",omitempty"`
	Status       string  `json:",omitempty"`
	Input        int64   `json:",omitempty"`
	Output       int64   `json:",omitempty"`
	CacheRead    int64   `json:",omitempty"`
	CacheWrite   int64   `json:",omitempty"`
	Cost         float64 `json:",omitempty"`
	CostSource   string  `json:",omitempty"`
	PricedCache  bool    `json:",omitempty"`
	CacheSavings float64 `json:",omitempty"`
	DurationMS   int64   `json:",omitempty"`
	RunID        int64   `json:",omitempty"`
	Seq          int64   `json:",omitempty"`
	StartedAt    int64   `json:",omitempty"`
	L1Saved      int64   `json:",omitempty"`
	L2Saved      int64   `json:",omitempty"`
	L3Saved      int64   `json:",omitempty"`
}
