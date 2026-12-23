package sol

import (
	"fmt"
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

func TestPreviewCacheBatches(t *testing.T) {
	var a Archive
	var previews []string
	for i := 0; i < 15; i++ {
		text, _, _, ok := a.Store("read", strings.Repeat("中文一行\n", 700), false)
		if !ok {
			t.Fatal("missing preview")
		}
		previews = append(previews, text)
	}
	var previous []string
	for n := 1; n <= len(previews); n++ {
		var msgs []any
		for i, p := range previews[:n] {
			msgs = append(msgs, exchange(fmt.Sprint(i), "read", p, nil)...)
		}
		// A failed attempt and repeated hook invocations do not advance the batch.
		msgs = append(msgs, message{"role": "assistant", "stopReason": "error"})
		got := a.Project(msgs)
		want := 0
		if n >= 3 {
			want = 1 + ((n-3)/6)*6
		}
		if got.Previews != want || got.Reads != 0 {
			t.Fatalf("after %d responses: %+v, want %d previews", n, got, want)
		}
		var next []string
		for i, p := range previews[:n] {
			text := singleText(msgs[2*i+1].(message))
			if (i < want) != (len(text) < len(p)) || !utf8.ValidString(text) {
				t.Fatalf("bad receipt %d after %d replies", i, n)
			}
			if i < len(previous) && previous[i] != p && text != previous[i] {
				t.Fatalf("already packed prefix changed at %d after %d replies", i, n)
			}
			next = append(next, text)
		}
		previous = next
	}
}

func TestProjectReadScope(t *testing.T) {
	var a Archive
	text := strings.Repeat("an observation\n", 200)
	plan := exchange("plan", "task_workflow", "已保存架构规划。", message{"action": "plan"})
	role := exchange("role", "switch_role", "已确认职责", message{"role": "architect"})
	dispatch := message{"role": "custom", "customType": "devflow.task", "content": "[DevFlow 任务派发 · T1 · 角色 开发测试]\n约束"}
	done := exchange("done", "task_workflow", "当前任务已完成。", message{"action": "complete", "taskId": "T1", "completionSummary": "已验证"})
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
