package sol

import (
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

type message = map[string]any

func exchange(id, tool, text string, args message) []any {
	call := message{"type": "toolCall", "name": tool, "id": id, "arguments": args}
	return []any{
		message{"role": "assistant", "stopReason": "toolUse", "content": []any{call}},
		message{"role": "toolResult", "toolName": tool, "toolCallId": id, "isError": false, "content": []any{message{"type": "text", "text": text}}},
	}
}

func mustReadPreview(t *testing.T, a *Archive, sample string) string {
	t.Helper()
	preview, _, _, ok := a.Store("read", strings.Repeat(sample, ReadPreviewThreshold/len(sample)+1), false)
	if !ok {
		t.Fatal("missing read preview")
	}
	return preview
}

func TestPreviewCacheBatches(t *testing.T) {
	var a Archive
	var previews []string
	for i := 0; i < 15; i++ {
		previews = append(previews, mustReadPreview(t, &a, "中文一行\n"))
	}
	var previous []string
	cuts, packed := 0, 0
	for n := 1; n <= len(previews); n++ {
		var msgs []any
		for i, p := range previews[:n] {
			msgs = append(msgs, exchange(fmt.Sprint(i), "read", p, nil)...)
		}
		// A failed attempt and repeated hook invocations do not advance the batch.
		msgs = append(msgs, message{"role": "assistant", "stopReason": "error"})
		got := a.Project(msgs)
		if got.Previews != packed {
			cuts++
			packed = got.Previews
		}
		if (n <= 3 && packed != 0) || got.Reads != 0 {
			t.Fatalf("a single old preview cannot pay for the next large cached read: %+v", got)
		}
		var next []string
		for i, p := range previews[:n] {
			text := singleText(msgs[2*i+1].(message))
			if (i < packed) != (len(text) < len(p)) || !utf8.ValidString(text) {
				t.Fatalf("bad receipt %d after %d replies", i, n)
			}
			if i < len(previous) && previous[i] != p && text != previous[i] {
				t.Fatalf("already packed prefix changed at %d after %d replies", i, n)
			}
			next = append(next, text)
		}
		previous = next
	}
	if packed < 10 || cuts >= packed {
		t.Fatalf("dense reads not coalesced: %d cuts for %d previews", cuts, packed)
	}
}

func projectCopy(a *Archive, history []any) Projection {
	copied := make([]any, len(history))
	for i, m := range history {
		copied[i] = maps.Clone(m.(message))
	}
	return a.Project(copied)
}

func TestPreviewRebuildCost(t *testing.T) {
	for _, tc := range []struct {
		name   string
		suffix int
		rate   float64
		cached int
		want   int
	}{
		{"small suffix", 50, .05, 6000, 1},
		{"large cached suffix", 5000, .05, 6000, 0},
		{"last request cold can still be reused", 5000, 0, 0, 0},
		{"expensive cache reads", 5000, .5, 6000, 1},
		{"near handoff protects cached suffix", 5000, .05, 7499, 0},
		{"near handoff still protects a long prefix", 60000, .05, 8000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Archive
			a.RememberModel("p", "test", 10000, 8, .4, 0)
			preview := mustReadPreview(t, &a, "x")
			first := exchange("big", "read", preview, nil)
			history := append(first, exchange("suffix", "bash", strings.Repeat("x", tc.suffix), nil)...)
			last := exchange("new", "bash", strings.Repeat("new", 4000), nil)
			reply := last[0].(message)
			reply["provider"], reply["model"] = "p", "test"
			reply["usage"] = message{"input": 1, "cacheRead": tc.cached, "cost": message{"input": 1, "cacheRead": tc.rate * float64(tc.cached)}}
			history = append(history, last...)
			if got := projectCopy(&a, history); got.Previews != tc.want {
				t.Fatalf("got %+v, want %d previews", got, tc.want)
			}
			a.RememberModel("p", "other", 100, 1, 1, 0)
			if tc.want == 1 && projectCopy(&a, append(history, message{"role": "assistant", "stopReason": "stop", "model": "other"})).Previews != 1 {
				t.Fatal("extending history undid a cut")
			}
		})
	}
}

func TestHandoffCombinesCutsWithoutExtendingTheInvalidatedPrefix(t *testing.T) {
	for _, tc := range []struct {
		name   string
		suffix int
		full   bool
		want   int
	}{
		{"joint savings pay for one rebuild", 2900, false, 1},
		{"long suffix preserves both results", 10000, false, 0},
		{"unavailable archive cannot subsidize L2", 2900, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Archive
			preview := mustReadPreview(t, &a, "x")
			history := exchange("old", "read", preview, nil)
			history = append(history, exchange("old-cost", "bash", strings.Repeat("x", 10000), nil)...)
			history = append(history, message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]"})
			history = append(history, exchange("evidence", "read", strings.Repeat("x", 3500), nil)...)
			next := mustReadPreview(t, &a, "y")
			history = append(history, exchange("recent", "read", next, nil)...)
			history = append(history, exchange("cost", "bash", strings.Repeat("x", tc.suffix), nil)...)
			history = append(history, exchange("done", "task_workflow", "工作流全部任务已完成！", message{"action": "complete", "taskId": "T1", "completionSummary": "已验证"})...)
			history = append(history, message{"role": "assistant", "stopReason": "stop"})
			if got := projectCopy(&a, history); got != (Projection{}) {
				t.Fatalf("changed final reply before continuation: %+v", got)
			}
			history = append(history, message{"role": "user", "content": "再检查一次"})
			if tc.full {
				a.nextSlot = maxItems * 3 / 4
			}
			if got := a.Project(history); got.Previews != tc.want || got.Reads != tc.want || singleText(history[1].(message)) != preview || len(a.items) != 2+tc.want {
				t.Fatalf("unexpected handoff projection: %+v, archived %d", got, len(a.items))
			}
		})
	}
}

func TestCompletedReadsRebuildCost(t *testing.T) {
	for _, tc := range []struct {
		name      string
		warmup    int
		window    int
		used      int
		readPrice float64
		want      int
	}{
		{"short session protects early read", 0, 100000, 20000, .4, 1},
		{"established session with headroom cuts both", 40, 200000, 40000, .4, 2},
		{"approaching handoff shrinks horizon to protect early read", 40, 100000, 75000, .4, 1},
		{"imminent handoff protects all cached reads", 40, 100000, 82000, .4, 0},
		{"expensive cache reads", 0, 10000, 1000, 4, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Archive
			a.RememberModel("p", "m", tc.window, 8, tc.readPrice, 0)
			var history []any
			for i := 0; i < tc.warmup; i++ {
				history = append(history, message{"role": "assistant", "stopReason": "stop", "provider": "p", "model": "m"})
			}
			taskAt := len(history)
			history = append(history, message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]"})
			text := strings.Repeat("x", 4000)
			history = append(history, exchange("early", "read", text, nil)...)
			history = append(history, exchange("gap", "bash", strings.Repeat("x", 6000), nil)...)
			history = append(history, exchange("late", "read", text, nil)...)
			history = append(history, exchange("done", "task_workflow", "当前任务已完成。", message{"action": "complete", "taskId": "T1", "completionSummary": "验证"})...)
			history = append(history, message{"role": "assistant", "stopReason": "stop", "provider": "p", "model": "m", "usage": message{"totalTokens": tc.used}})
			if got := projectCopy(&a, history); got.Reads != 0 || len(a.items) != 0 {
				t.Fatal("archived before continuation")
			}
			history = append(history, message{"role": "user", "content": "继续"})
			first := projectCopy(&a, history)
			if first.Reads != tc.want || len(a.items) != tc.want || first.SavedBytes != first.ReadSavedBytes {
				t.Fatalf("wrong handoff projection: %+v, archive slots %d", first, len(a.items))
			}
			if got := a.Project(history); got != first || len(a.items) != tc.want ||
				(singleText(history[taskAt+2].(message)) != text) != (tc.want == 2) ||
				(singleText(history[taskAt+6].(message)) != text) != (tc.want >= 1) {
				t.Fatalf("replay should prefer the late read: %+v", got)
			}
		})
	}
}

func TestProviderSwitchAfterLongPause(t *testing.T) {
	const start = 1000
	const threshold = start + longCacheTTL + ttlMargin
	text := strings.Repeat("x", 4000)
	history := []any{message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]"}}
	history = append(history, exchange("read", "read", text, nil)...)
	history = append(history, exchange("gap", "bash", strings.Repeat("g", 10000), nil)...)
	history = append(history, exchange("done", "task_workflow", "当前任务已完成。", message{"action": "complete", "taskId": "T1", "completionSummary": "已完成"})...)
	history = append(history, message{"role": "assistant", "provider": "old", "model": "m", "stopReason": "stop", "timestamp": start, "usage": message{"cacheRead": 20000}})

	for _, tc := range []struct {
		name, provider string
		ts             int
		want           int
	}{
		{"long pause alone", "old", threshold + 1, 0},
		{"unknown destination", "", threshold + 1, 0},
		{"short pause", "new", threshold, 0},
		{"missing timestamp", "new", 0, 0},
		{"cold switch", "new", threshold + 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Archive
			branch := append(history, message{"role": "user", "timestamp": tc.ts, "content": "继续"})
			project := func() Projection {
				messages := make([]any, len(branch))
				for i, m := range branch {
					messages[i] = maps.Clone(m.(message))
				}
				return a.ProjectForProvider(messages, tc.provider)
			}
			p := project()
			if p.Reads != tc.want || p.RebuildTokens != 0 || len(a.items) != tc.want || (p.NewSavedTokens > 0) != (tc.want > 0) {
				t.Fatalf("unexpected first projection: %+v", p)
			}
			if again := project(); again != p {
				t.Fatal("retry changed projection")
			}
			branch = append(branch, message{"role": "assistant", "stopReason": "error", "timestamp": threshold + 20})
			if retry := project(); retry != p {
				t.Fatalf("failure without usage changed the pending switch: %+v", retry)
			}
			branch = append(branch, message{"role": "assistant", "provider": tc.provider, "model": "m", "stopReason": "stop", "timestamp": threshold + 100, "usage": message{"cacheRead": 0, "input": 25000}})
			if after := projectCopy(&a, branch); after.Reads != tc.want || after.NewSavedTokens != 0 || after.SavedBytes != p.SavedBytes {
				t.Fatalf("following request changed the warmed prefix: %+v", after)
			}
		})
	}
}

func TestProjectReadScope(t *testing.T) {
	var a Archive
	text := strings.Repeat("an observation\n", 200)
	plan := exchange("plan", "task_workflow", "已保存架构规划。", message{"action": "plan"})
	role := exchange("role", "switch_role", "已确认职责", message{"role": "architect"})
	dispatch := message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]\n约束提及 [DevFlow 任务派发 · T2 · 角色 文档提交]"}
	done := exchange("done", "task_workflow", "当前任务已完成。", message{"action": "complete", "taskId": "T1", "completionSummary": "已验证"})
	next := []any{message{"role": "assistant", "stopReason": "stop"}, message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T2 · 角色 文档提交]"}}
	for _, tc := range []struct {
		name          string
		before, after []any
		tool          string
		compact       bool
	}{
		{"plan", role, plan, "grep", true},
		{"task", []any{dispatch}, done, "read", true},
		{"no dispatch", nil, done, "read", false},
		{"still active", []any{dispatch}, nil, "read", false},
		{"other task", []any{dispatch}, exchange("done", "task_workflow", "当前任务已完成。", message{"action": "complete", "taskId": "T2", "completionSummary": "ok"}), "read", false},
		{"blocked", []any{dispatch}, append(exchange("block", "task_workflow", "blocked", message{"action": "block"}), done...), "read", false},
		{"write", []any{dispatch}, done, "write", false},
		{"bash", []any{dispatch}, done, "bash", false},
		{"recall", []any{dispatch}, done, "devflow_obs", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := exchange("op", tc.tool, text, nil)
			msgs := append(append(tc.before, read...), tc.after...)
			if got := projectCopy(&a, msgs); got.Reads != 0 {
				t.Fatalf("rewritten before dispatch: %+v", got)
			}
			msgs = append(msgs, next...)
			before := reflect.ValueOf(read[1]).Pointer()
			got := a.Project(msgs)
			short := singleText(read[1].(message))
			if (short != text) != tc.compact || (got.Reads == 1) != tc.compact || got.SavedBytes != len(text)-len(short) {
				t.Fatalf("unexpected read projection: %+v", got)
			}
			if reflect.ValueOf(msgs[len(tc.before)+1]).Pointer() != before {
				t.Fatal("message identity changed")
			}
		})
	}
}

func TestOrdinaryReadAgesBeforeArchiving(t *testing.T) {
	var a Archive
	text := strings.Repeat("普通会话证据\n", 450)
	history := []any{message{"role": "user", "content": "检查实现"}}
	history = append(history, exchange("file", "read", text, nil)...)
	original := history[2].(message)
	for _, stop := range []string{"error", "length", "toolUse", "aborted", "stop"} {
		if p := projectCopy(&a, history); p != (Projection{}) || len(a.items) != 0 {
			t.Fatalf("premature cut before %s: %+v", stop, p)
		}
		history = append(history, message{"role": "assistant", "stopReason": stop})
	}
	first := projectCopy(&a, history)
	if first.Previews != 1 || first.Reads != 0 || first.PreviewSavedBytes == 0 || len(a.items) != 1 {
		t.Fatalf("missing L2 cut: %+v", first)
	}
	if again := projectCopy(&a, history); again != first || len(a.items) != 1 || singleText(original) != text {
		t.Fatalf("projection changed session history: %+v", again)
	}
	item := a.items[0]
	got, err := a.Lookup(Query{Action: "recall", ID: item.ID})
	if err != nil || got.(map[string]any)["text"] != text {
		t.Fatal("ordinary archive did not preserve the original")
	}
	a.Project(history)
	if !strings.Contains(singleText(original), item.ID) {
		t.Fatal("missing archive reference")
	}
}

func TestOrdinaryReadScope(t *testing.T) {
	user := message{"role": "user", "content": "继续检查"}
	task := message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]"}
	role := exchange("role", "switch_role", "已确认职责", message{"role": "architect"})
	finish := func(text string) []any {
		return append([]any{user, task}, exchange("done", "task_workflow", text, message{
			"action": "complete", "taskId": "T1", "completionSummary": "已验证",
		})...)
	}
	blocked := append([]any{user, task}, exchange("pause", "task_workflow", "任务已暂停阻塞。", message{"action": "block"})...)
	skipped := append([]any{user}, role...)
	skipped = append(skipped, exchange("plan", "task_workflow", "当前工作流策略为 auto，已跳过队列编排。", message{"action": "plan"})...)
	skipped = append(skipped, exchange("dev", "switch_role", "已确认职责", message{"role": "developer-test"})...)
	for _, tc := range []struct {
		name   string
		before []any
		tool   string
		want   int
	}{
		{"no user", nil, "read", 0},
		{"planning", append([]any{user}, role...), "read", 0},
		{"active", []any{user, task, user}, "grep", 0},
		{"paused", append(blocked, user), "read", 0},
		{"between tasks", append(finish("当前任务已完成。"), user), "ls", 0},
		{"after workflow", append(finish("工作流全部任务已完成！"), user), "find", 1},
		{"skipped workflow", skipped, "ls", 1},
		{"status only", append([]any{user}, exchange("status", "task_workflow", "无工作流", message{"action": "status"})...), "grep", 1},
		{"shell output", []any{user}, "bash", 0},
		{"recall", []any{user}, "devflow_obs", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Archive
			history := append(tc.before, exchange("op", tc.tool, strings.Repeat("x", HistoryThreshold), nil)...)
			for range previewSends {
				history = append(history, message{"role": "assistant", "stopReason": "stop"})
			}
			if got := a.Project(history); got.Previews != tc.want || got.Reads != 0 || len(a.items) != tc.want {
				t.Fatalf("projection = %+v, archived %d, want %d", got, len(a.items), tc.want)
			}
		})
	}
}

func TestOrdinaryReadNeedsArchiveSpace(t *testing.T) {
	a := Archive{nextSlot: maxItems * 3 / 4}
	text := strings.Repeat("a", HistoryThreshold)
	history := append([]any{message{"role": "user"}}, exchange("file", "read", text, nil)...)
	for range previewSends {
		history = append(history, message{"role": "assistant", "stopReason": "stop"})
	}
	if got := a.Project(history); got != (Projection{}) || singleText(history[2].(message)) != text || len(a.items) != 0 {
		t.Fatalf("changed unarchived result: %+v", got)
	}
}

func TestProjectionPreservesUnverifiedResults(t *testing.T) {
	var a Archive
	preview, _, _, _ := a.Store("bash", strings.Repeat("log line\n", 1000), false)
	for _, tc := range []struct {
		name   string
		mutate func(message)
	}{
		{"error", func(m message) { m["isError"] = true }},
		{"unmatched", func(m message) { m["toolCallId"] = "other" }},
		{"other tool", func(m message) { m["toolName"] = "read" }},
		{"mixed", func(m message) { m["content"] = append(m["content"].([]any), message{"type": "image"}) }},
		{"tampered", func(m message) { m["content"].([]any)[0].(message)["text"] = preview + "extra" }},
		{"archive gone", func(m message) { a.Reset() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := exchange("a", "bash", preview, nil)
			m := msgs[1].(message)
			tc.mutate(m)
			content := fmt.Sprint(m["content"])
			msgs = append(msgs, message{"role": "assistant", "stopReason": "stop"}, message{"role": "assistant", "stopReason": "stop"})
			if got := a.Project(msgs); got != (Projection{}) || content != fmt.Sprint(m["content"]) {
				t.Fatalf("changed unverified observation: %+v", got)
			}
		})
	}
}

// Editing the last read in a parallel batch also risks everything after the
// preceding prompt boundary, including the other (unchanged) tool results.
func TestPreviewProtectsSharedPrompt(t *testing.T) {
	var a Archive
	preview := mustReadPreview(t, &a, "x")
	batch := exchange("big", "read", preview, nil)
	sibling := exchange("sibling", "read", strings.Repeat("a", 16000), nil)
	batch[0].(message)["content"] = append(sibling[0].(message)["content"].([]any), batch[0].(message)["content"].([]any)...)
	history := []any{batch[0], sibling[1], batch[1]}
	history = append(history, exchange("more", "bash", "ok", nil)...)
	history = append(history, exchange("next", "bash", "ok", nil)...)
	for i, tokens := range map[int]int{0: 10000, 3: 15000, 5: 15100} {
		history[i].(message)["usage"] = message{"cacheRead": tokens}
	}
	if got := projectCopy(&a, history); got.Previews != 0 {
		t.Fatalf("shortening the last result would risk the whole batch: %+v", got)
	}
}

func TestRebuildForecastOnlyForFirstPaidRequest(t *testing.T) {
	var a Archive
	preview := mustReadPreview(t, &a, "x")
	history := exchange("big", "read", preview, nil)
	history = append(history, exchange("one", "bash", "ok", nil)...)
	history = append(history, exchange("two", "bash", "ok", nil)...)
	history[4].(message)["usage"] = message{"input": 2, "cacheRead": 8000, "cacheWrite": 100, "output": 300}
	first := projectCopy(&a, history)
	if first.NewSavedTokens != first.SavedBytes/4 || first.NewSavedTokens == 0 || first.RebuildTokens <= 0 ||
		first.PreviousPromptTokens != 8102 || !first.PreviousReportedCache {
		t.Fatalf("wrong first forecast: %+v", first)
	}
	failed := message{"role": "assistant", "stopReason": "error"}
	if retry := projectCopy(&a, append(history, failed)); retry != first {
		t.Fatalf("failed request changed forecast: %+v", retry)
	}
	for _, stop := range []string{"stop", "toolUse", "length"} {
		later := message{"role": "assistant", "stopReason": stop, "usage": message{"cacheRead": 11000}}
		again := projectCopy(&a, append(history, later))
		if again.SavedBytes != first.SavedBytes || again.NewSavedTokens != 0 || again.RebuildTokens != 0 {
			t.Errorf("%s counted a previous cut twice: %+v", stop, again)
		}
	}
}

func TestPlanningPreviewSharesReadHandoff(t *testing.T) {
	var a Archive
	preview := mustReadPreview(t, &a, "x")
	history := exchange("role", "switch_role", "已确认职责", message{"role": "architect"})
	for range 9 {
		history = append(history, message{"role": "assistant", "stopReason": "stop"})
	}
	history = append(history, exchange("preview", "read", preview, nil)...)
	history = append(history, exchange("gap", "bash", strings.Repeat("-", 1300), nil)...)
	read := exchange("evidence", "read", strings.Repeat("y", 3500), nil)
	read[0].(message)["usage"] = message{"cacheRead": 5000}
	history = append(history, read...)
	if got := projectCopy(&a, history); got != (Projection{}) {
		t.Fatalf("standalone preview cannot pay for itself before handoff: %+v", got)
	}
	plan := message{"action": "plan", "tasks": []any{message{}, message{}, message{}}}
	history = append(history, exchange("plan", "task_workflow", "已保存架构规划。", plan)...)
	if got := projectCopy(&a, history); got != (Projection{}) {
		t.Fatalf("rewrote the final planner prompt: %+v", got)
	}
	history = append(history, message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]"})
	got := projectCopy(&a, history)
	if got.Previews != 1 || got.Reads != 1 || got.NewSavedTokens != got.SavedBytes/4 || got.RebuildTokens == 0 {
		t.Fatalf("expected a single joint rewrite: %+v", got)
	}
	history = append(history, message{"role": "assistant", "stopReason": "stop"})
	if next := projectCopy(&a, history); next.SavedBytes != got.SavedBytes || next.NewSavedTokens != 0 {
		t.Fatalf("handoff charged twice: %+v", next)
	}
}

func TestCheckpointDispatchKeepsCurrentAttempt(t *testing.T) {
	const header = "[DevFlow 任务派发 · T1 · 角色 开发测试]"
	const resume = "【继续执行 T1】沿用第 1 次尝试。\n" + header
	scope := readScope{}.dispatch(header, 5)
	scope.reads = []observation{{id: "original"}}
	continued := scope.dispatch(resume, 10)
	if continued.taskID != "T1" || continued.started != 5 || len(continued.reads) != 1 {
		t.Fatalf("lost the active attempt on continuation: %+v", continued)
	}
	if fresh := (readScope{}).dispatch(resume, 10); fresh.taskID != "T1" || fresh.started != 10 {
		t.Fatalf("failed to recover a transferred checkpoint: %+v", fresh)
	}
	if retry := scope.dispatch(header, 10); retry.started != 10 || len(retry.reads) > 0 {
		t.Fatalf("retry reused the previous attempt: %+v", retry)
	}
	if invalid := scope.dispatch("【继续执行 T2】沿用第 1 次尝试。\n"+header, 10); invalid.taskID != "" {
		t.Fatal("inconsistent checkpoint should never release reads")
	}
}
