package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccc/src/pool"
)

func TestBuildResearchPrompt(t *testing.T) {
	got := buildResearchPrompt("  找出 Dispatch 的路由  \n")
	if !strings.Contains(got, researchDirective) {
		t.Fatalf("directive missing: %q", got)
	}
	if !strings.Contains(got, "找出 Dispatch 的路由") {
		t.Fatalf("user prompt missing: %q", got)
	}
	if strings.Contains(got, "  找出") {
		t.Fatalf("prompt not trimmed: %q", got)
	}
}

func TestResearchCallArg(t *testing.T) {
	for _, arg := range []string{`research_codes("where is Dispatch")`, `research_codes('where is Dispatch')`, `research_codes(where is Dispatch)`} {
		if got, ok := researchCallArg(arg); !ok || got != "where is Dispatch" {
			t.Fatalf("function form %q: got %q ok=%v", arg, got, ok)
		}
	}
	for _, arg := range []string{"research_codes", "research_codes(", "ccc research_codes", "run"} {
		if _, ok := researchCallArg(arg); ok {
			t.Fatalf("%q should not match", arg)
		}
	}
}

func TestCmdResearchCodesUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{""},
		{"find Dispatch", "--bogus"},
	} {
		errOut, code := captureStderr(t, func() int { return cmdResearchCodes(args) })
		if code != 2 {
			t.Fatalf("args %v: code=%d want 2, stderr=%q", args, code, errOut)
		}
		if !strings.Contains(errOut, "cccc:") {
			t.Fatalf("args %v: no diagnostic: %q", args, errOut)
		}
	}
}

// TestCmdResearchCodesUnknownBackend —— 与 run 一致:未知 --backend 是用法错误,
// 不建 run 目录。
func TestCmdResearchCodesUnknownBackend(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	errOut, code := captureStderr(t, func() int {
		return cmdResearchCodes([]string{"where is Dispatch", "--backend", "nope-xyz"})
	})
	if code != 2 || !strings.Contains(errOut, "unknown --backend value(s): nope-xyz") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	entries, err := os.ReadDir(env.runsRoot)
	if os.IsNotExist(err) {
		return
	}
	if err != nil || len(entries) != 0 {
		t.Fatalf("run dir should not be created: entries=%v err=%v", entries, err)
	}
}

// TestCmdResearchCodesEndToEnd —— 假后端成功:退出 0、awaiting_review、
// 事件齐全,且任务工作目录是调用时的 cwd(不落临时 task.md)。
func TestCmdResearchCodesEndToEnd(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	wd := t.TempDir()
	t.Chdir(wd)

	stdout, code := captureStdout(t, func() int {
		errOut, code := captureStderr(t, func() int {
			return cmdResearchCodes([]string{"where is Dispatch", "--quiet", "--backend", "good-1"})
		})
		if !strings.Contains(errOut, "cccc: research task ") {
			t.Errorf("task id not reported: %q", errOut)
		}
		taskID := strings.TrimSpace(strings.Split(errOut, "cccc: research task ")[1])
		t.Logf("research task id: %s", taskID)
		return code
	})
	if code != 0 {
		t.Fatalf("research exit = %d, want 0; stdout=%q", code, stdout)
	}
	if !strings.Contains(stdout, "[event]") {
		t.Fatalf("quiet mode should emit events: %q", stdout)
	}

	entries, err := os.ReadDir(env.runsRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("runsRoot entries: %v err=%v", entries, err)
	}
	taskID := entries[0].Name()
	st := loadState(t, env, taskID)
	if st.State != pool.StateAwaitingReview {
		t.Fatalf("state = %q, want awaiting_review", st.State)
	}
	types := eventTypes(readEvents(t, env, taskID))
	for _, want := range []string{pool.EventQueued, pool.EventStarted, pool.EventRouteSelected, pool.EventAwaitingReview} {
		found := false
		for _, typ := range types {
			if typ == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("event %q missing: %v", want, types)
		}
	}
	if _, err := os.Stat(filepath.Join(wd, "hello.txt")); err != nil {
		t.Fatalf("backend did not run in cwd: %v", err)
	}
}

// TestDispatchResearchCodes —— 两条入口(标准子命令 / 函数式写法)都进 research。
func TestDispatchResearchCodes(t *testing.T) {
	for _, args := range [][]string{
		{"research_codes"},
		{"research_codes()"},
	} {
		errOut, code := captureStderr(t, func() int { return Dispatch(args) })
		if code != 2 || !strings.Contains(errOut, "research_codes") {
			t.Fatalf("args %v: code=%d stderr=%q", args, code, errOut)
		}
	}
}
