package main

// it_stream_test.go —— 人读输出(assistant 文本)的行为约束。
//
// 两个后端的 stream-json 语义不同:
//
//   - claude / codebuddy:每条 assistant 事件 = 一条**完整独立**的消息。
//     两条内容相同的消息是两次真实输出,不得被去重。
//   - cursor(--stream-partial-output):同一条消息会先来一堆分片事件,
//     末尾再来一条**累计快照**(整条消息的全文)。累计快照不得重复打印,
//     分片不得逐词换行(原样保留模型给的换行)。
//
// 事件流取自真实运行(dst/runs/*/attempt-1.stdout.log,cursor-agent
// 2026.11.17),字段形状照抄,不臆造。

import (
	"bytes"
	"strings"
	"testing"

	"ccc/src/backend"
	"ccc/src/pool"
)

// cursorStreamLines —— 真实 cursor 流的最小复刻:第一条消息分片 + 累计快照,
// 第二条消息同样形态(换行来自模型本身)。
var cursorStreamLines = []string{
	`{"type":"system","subtype":"init","model":"Composer 2.5"}`,
	`{"type":"assistant","timestamp_ms":1,"message":{"content":[{"type":"text","text":"正在"}]}}`,
	`{"type":"assistant","timestamp_ms":2,"message":{"content":[{"type":"text","text":"创建"}]}}`,
	`{"type":"assistant","timestamp_ms":3,"message":{"content":[{"type":"text","text":" 计划"}]}}`,
	`{"type":"assistant","timestamp_ms":4,"message":{"content":[{"type":"text","text":"\n"}]}}`,
	`{"type":"assistant","model_call_id":"call-1","timestamp_ms":5,"message":{"content":[{"type":"text","text":"正在创建 计划\n"}]}}`,
	`{"type":"assistant","timestamp_ms":6,"message":{"content":[{"type":"text","text":"已"}]}}`,
	`{"type":"assistant","timestamp_ms":7,"message":{"content":[{"type":"text","text":"完成"}]}}`,
	`{"type":"assistant","message":{"content":[{"type":"text","text":"已完成"}]}}`,
	`{"type":"result","is_error":false,"result":"done"}`,
}

// feedStream —— 把若干行喂给 display(模拟 stdout 流)。
func feedStream(t *testing.T, d *streamDisplay, lines []string) {
	t.Helper()
	for _, l := range lines {
		if _, err := d.Write([]byte(l + "\n")); err != nil {
			t.Fatal(err)
		}
	}
}

// TestStreamDisplayIncrementalDropsCumulativeSnapshot —— cursor 形态:
// 分片 + 累计快照 → 只出现一次全文,且不逐词换行。
func TestStreamDisplayIncrementalDropsCumulativeSnapshot(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextIncremental)
	feedStream(t, d, cursorStreamLines)
	d.Finish()

	got := buf.String()
	want := "正在创建 计划\n已完成\n"
	if got != want {
		t.Fatalf("incremental output = %q, want %q", got, want)
	}
	if n := strings.Count(got, "正在创建 计划"); n != 1 {
		t.Fatalf("cumulative snapshot repeated: %d occurrences in %q", n, got)
	}
	if strings.Contains(got, "正在\n创建") {
		t.Fatalf("per-word newline injected: %q", got)
	}
}

func TestStreamDisplayIncrementalKeepsPrefixLikeDelta(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextIncremental)
	feedStream(t, d, []string{
		`{"type":"assistant","timestamp_ms":1,"message":{"content":[{"type":"text","text":"a"}]}}`,
		`{"type":"assistant","timestamp_ms":2,"message":{"content":[{"type":"text","text":"ab"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"aab"}]}}`,
	})
	d.Finish()

	if got := buf.String(); got != "aab\n" {
		t.Fatalf("prefix-like delta was misclassified as a snapshot: %q", got)
	}
}

func TestStreamDisplayIncrementalKeepsRepeatedDelta(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextIncremental)
	feedStream(t, d, []string{
		`{"type":"assistant","timestamp_ms":1,"message":{"content":[{"type":"text","text":"go"}]}}`,
		`{"type":"assistant","timestamp_ms":2,"message":{"content":[{"type":"text","text":"go"}]}}`,
	})
	if got := buf.String(); got != "gogo" {
		t.Fatalf("repeated delta dropped before snapshot: %q", got)
	}
	feedStream(t, d, []string{
		`{"type":"assistant","model_call_id":"call-1","timestamp_ms":3,"message":{"content":[{"type":"text","text":"gogo"}]}}`,
	})
	d.Finish()
	if got := buf.String(); got != "gogo\n" {
		t.Fatalf("repeated delta output = %q, want %q", got, "gogo\n")
	}
}

// TestStreamDisplayIncrementalSeparatesMessages —— 快照结束时若无模型换行,
// 显示层补消息分隔,避免下一条分片粘到上一条后面。
func TestStreamDisplayIncrementalSeparatesMessages(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextIncremental)
	feedStream(t, d, []string{
		`{"type":"assistant","timestamp_ms":1,"message":{"content":[{"type":"text","text":"one"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"one"}]}}`,
		`{"type":"assistant","timestamp_ms":2,"message":{"content":[{"type":"text","text":"two"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"two"}]}}`,
	})
	d.Finish()
	if got := buf.String(); got != "one\ntwo\n" {
		t.Fatalf("incremental messages concatenated: %q", got)
	}
}

// TestStreamDisplayFinishFlushesFinalLine —— 最后一个 JSON 事件合法但没有
// 换行时,Finish 仍要解析它,不能静默丢掉末尾 assistant 文本。
func TestStreamDisplayFinishFlushesFinalLine(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextIncremental)
	if _, err := d.Write([]byte(`{"type":"assistant","timestamp_ms":1,"message":{"content":[{"type":"text","text":"tail"}]}}`)); err != nil {
		t.Fatal(err)
	}
	d.Finish()
	if got := buf.String(); got != "tail\n" {
		t.Fatalf("final unterminated JSON was not displayed: %q", got)
	}
}

// TestStreamDisplayWholeKeepsIdenticalMessages —— claude/codebuddy 形态:
// 两条内容相同的独立消息都要打印,不得被当成累计快照去重。
func TestStreamDisplayWholeKeepsIdenticalMessages(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextWhole)
	feedStream(t, d, []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"OK"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"OK"}]}}`,
	})
	d.Finish()

	got := buf.String()
	if got != "OK\nOK\n" {
		t.Fatalf("whole-mode output = %q, want %q", got, "OK\nOK\n")
	}
}

// TestStreamDisplayWholeKeepsInternalNewlines —— 整条消息内部的换行原样保留。
func TestStreamDisplayWholeKeepsInternalNewlines(t *testing.T) {
	var buf bytes.Buffer
	d := newStreamDisplay(&buf, backend.AssistantTextWhole)
	feedStream(t, d, []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"a\nb"}]}}`,
	})
	d.Finish()

	if got := buf.String(); got != "a\nb\n" {
		t.Fatalf("whole-mode output = %q, want %q", got, "a\nb\n")
	}
}

// TestRunIncrementalHumanOutput —— 端到端:run(非 quiet)时,人读输出里
// 累计快照只出现一次,分片不逐词换行。
func TestRunIncrementalHumanOutput(t *testing.T) {
	cfg := `{"routes":[
	  {"name":"inc-1","backend":"codebuddy","account":"acct-x","model":"m","priority":10}
	],"notify":{"enabled":false,"argv":[]}}`
	env := setupTaskEnv(t, cfg)
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	out, code := captureStdout(t, func() int { return cmdRun([]string{taskPath}) })
	if code != 0 {
		t.Fatalf("run exit = %d, want 0", code)
	}
	if !strings.Contains(out, "正在创建 计划\n已完成") {
		t.Fatalf("human output missing merged text: %q", out)
	}
	if n := strings.Count(out, "正在创建 计划"); n != 1 {
		t.Fatalf("cumulative snapshot repeated %d times: %q", n, out)
	}
	if strings.Contains(out, "正在\n创建") {
		t.Fatalf("per-word newline injected: %q", out)
	}
	task, err := pool.LoadTask(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	st := loadState(t, env, task.ID)
	if st.State != pool.StateAwaitingReview {
		t.Fatalf("state = %q, want awaiting_review", st.State)
	}
}

// TestRunQuietPrintsOnlyEvents —— --quiet 时终端只有 [event] 事件行,
// 不含 assistant 文本。
func TestRunQuietPrintsOnlyEvents(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	_ = env

	out, code := captureStdout(t, func() int { return cmdRun([]string{taskPath, "--quiet"}) })
	if code != 0 {
		t.Fatalf("run exit = %d, want 0", code)
	}
	if !strings.Contains(out, "[event] ") {
		t.Fatalf("quiet output has no event line: %q", out)
	}
	if strings.Contains(out, "working on it") {
		t.Fatalf("quiet output leaked assistant text: %q", out)
	}
}
