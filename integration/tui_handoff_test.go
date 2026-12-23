package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The TUI has its own sendUserMessage binding. A command sent as ordinary
// user text would reach the mock model instead of replacing the session.
func TestFusedTUIAutoHandoff(t *testing.T) {
	bin := os.Getenv("PIG_BIN")
	if os.Getenv("DEVFLOW_BUILT") != "1" || bin == "" {
		t.Skip("requires a fused DevFlow binary")
	}
	expect, err := exec.LookPath("expect")
	if err != nil {
		t.Skip("expect is required to drive a pseudo-terminal")
	}
	t.Run("between-tasks", func(t *testing.T) {
		dir := t.TempDir()
		setAgentSettings(t, dir, `{"compaction":{"enabled":false}}`)
		srv := startAutoHandoffLLM(t, handoffCase{promptTokens: 27000, atComplete: true, wantNew: true})
		runTUIHandoff(t, bin, expect, dir, srv.URL)
	})
	t.Run("mid-task", func(t *testing.T) {
		dir := t.TempDir()
		setAgentSettings(t, dir, `{"compaction":{"enabled":true,"keepRecentTokens":512,"reserveTokens":4096}}`)
		srv := startCheckpointLLM(t, 28000)
		logs := runTUIHandoff(t, bin, expect, dir, srv.URL)
		before, after := checkpointTime(t, logs[0]), checkpointTime(t, logs[1])
		if before <= 0 || before != after {
			t.Fatalf("task time changed during handoff: %dms → %dms", before, after)
		}
	})
}

func checkpointTime(t *testing.T, path string) int64 {
	t.Helper()
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(log) {
		var entry struct {
			CustomType string
			Data       json.RawMessage
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.CustomType == "devflow.workflow.checkpoint.v2" {
			var checkpoint struct{ ElapsedMS int64 }
			if err := json.Unmarshal(entry.Data, &checkpoint); err != nil {
				t.Fatal(err)
			}
			return checkpoint.ElapsedMS
		}
	}
	t.Fatalf("missing task checkpoint in %s", path)
	return 0
}

func runTUIHandoff(t *testing.T, bin, expect, dir, url string) []string {
	t.Helper()
	agent := filepath.Join(dir, "agent")
	setMockModel(t, agent, url)
	// No user input between the initial prompt and the last model response.
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, expect, "-c", `
		set timeout 30
		set stty_init "rows 40 columns 140"
		spawn -noecho $env(PIG_BIN) --offline --approve --no-mcp --no-skills --no-context-files \
			--agent-dir agent --session-dir sessions --model devflowmock/local "开始工作"
		expect {
			-ex "HANDOFF_FINISHED" { send -- "/quit\r" }
			timeout { exit 1 }
			eof { exit 2 }
		}
		expect {
			eof { exit [lindex [wait] 3] }
			timeout { exit 3 }
		}
	`)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TERM=xterm-256color",
		"PIG_BIN=" + bin, "PIG_CODING_AGENT_DIR=" + agent, "PIG_OFFLINE=1",
		"DEVFLOW_STATE_DIR=" + filepath.Join(dir, "state"),
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("waiting for TUI handoff: %v\n%s", err, out[max(0, len(out)-3000):])
	}
	if !bytes.Contains(out, []byte("本次用时")) {
		t.Fatalf("task timer missing from TUI: %s", out[max(0, len(out)-3000):])
	}
	logs, err := filepath.Glob(filepath.Join(dir, "sessions", "*.jsonl"))
	if err != nil || len(logs) != 2 {
		t.Fatalf("expected two persisted sessions, got %v (err=%v)", logs, err)
	}
	return logs
}
