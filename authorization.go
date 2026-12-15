package devflow

import (
	"regexp"
	"time"

	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

var recursiveCommand = regexp.MustCompile(`(?i)(^|[\s/;&|"'])(pig-devflow|devflow|pig)\s+[^\n]*--mode[= ]+rpc|(^|[\s/;&|"'])git\s+(commit|push)\b`)

func (e *efficiency) authorize(ctx sdk.Context, kind, title, text string) error {
	return authorize(ctx, e.bar, true, e.report, kind, title, text)
}

func authorize(ctx sdk.Context, bar *statusBar, child bool, emit func(trace.Event), kind, title, text string) error {
	start := time.Now()
	if bar != nil {
		bar.observe(child, "authorization_start", nil)
	}
	emit(trace.Event{Event: "authorization.wait", ToolName: kind})
	err := confirm(ctx, title, text)
	if bar != nil {
		bar.observe(child, "authorization_end", nil)
	}
	ms := time.Since(start).Milliseconds()
	status := "approved"
	if err != nil {
		status = "denied"
	}
	emit(trace.Event{Event: "authorization.end", ToolName: kind, Status: status, ElapsedMS: &ms})
	return err
}
