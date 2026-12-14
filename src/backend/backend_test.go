package backend

// backend_test.go —— 三后端参数契约测试:无人值守权限旗标、Cursor 官方回退与
// 净 env、长正文走 stdin(不进 argv)。

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccc/src/runner"
)

// stubBackendResolution —— 把命令解析与 profile 加载全部 stub 掉,
// Build 不触真实 CLI / profiles.json。
func stubBackendResolution(t *testing.T, settingsJSON string) {
	t.Helper()

	oldLook := runner.LookPathFn
	runner.LookPathFn = func(name string) (string, error) {
		switch strings.ToLower(name) {
		case "codebuddy":
			return `C:\fake\codebuddy.cmd`, nil
		case "agent":
			return `C:\fake\cursor-agent\agent.cmd`, nil
		case "cmd.exe":
			return `C:\Windows\System32\cmd.exe`, nil
		}
		return "", fmt.Errorf("not found: %s", name)
	}
	t.Cleanup(func() { runner.LookPathFn = oldLook })

	oldFind := findClaudeFn
	findClaudeFn = func() (string, []string, error) {
		return `C:\fake\claude.exe`, nil, nil
	}
	t.Cleanup(func() { findClaudeFn = oldFind })

	oldLoad := loadProfileFn
	loadProfileFn = func(name string) ([]byte, error) {
		return []byte(settingsJSON), nil
	}
	t.Cleanup(func() { loadProfileFn = oldLoad })
}

const settingsWithBypass = `{"permissions":{"defaultMode":"bypassPermissions"}}`
const settingsNoBypass = `{"permissions":{"defaultMode":"default"}}`

func buildOne(t *testing.T, backendName, prompt string) Command {
	t.Helper()
	b, err := Factory(backendName)
	if err != nil {
		t.Fatalf("Factory(%q): %v", backendName, err)
	}
	cmd, err := b.Build(Request{
		TaskID:  "t1",
		Prompt:  prompt,
		WorkDir: t.TempDir(),
		Route:   Route{Name: "r", Backend: backendName, Account: "a", Profile: "p", Model: "m"},
	})
	if err != nil {
		t.Fatalf("%s Build: %v", backendName, err)
	}
	if cmd.Cleanup != nil {
		t.Cleanup(func() { cmd.Cleanup() })
	}
	return cmd
}

func argsContain(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// TestBackendsPassUnattendedPermissionFlags —— 三后端都必须带无人值守权限旗标。
func TestBackendsPassUnattendedPermissionFlags(t *testing.T) {
	stubBackendResolution(t, settingsWithBypass)

	cb := buildOne(t, "codebuddy", "hi")
	if !argsContain(cb.Spec.Args, "bypassPermissions") {
		t.Errorf("codebuddy args missing bypassPermissions: %v", cb.Spec.Args)
	}

	cur := buildOne(t, "cursor", "hi")
	if !argsContain(cur.Spec.Args, "--trust") || !argsContain(cur.Spec.Args, "--force") {
		t.Errorf("cursor args missing --trust/--force: %v", cur.Spec.Args)
	}

	// Claude:settings 已含 defaultMode:bypassPermissions → 不需要兜底旗标,
	// 权限放行来源 = --settings 文件。
	cl := buildOne(t, "claude", "hi")
	if !argsContain(cl.Spec.Args, "--settings") {
		t.Errorf("claude args missing --settings: %v", cl.Spec.Args)
	}
	if argsContain(cl.Spec.Args, "--dangerously-skip-permissions") {
		t.Errorf("claude should not need fallback flag when settings has bypassPermissions: %v", cl.Spec.Args)
	}
}

// TestClaudePermissionFallbackFlag —— 渲染出的 settings 不含
// defaultMode:bypassPermissions 时,追加 --dangerously-skip-permissions 兜底。
func TestClaudePermissionFallbackFlag(t *testing.T) {
	stubBackendResolution(t, settingsNoBypass)
	cl := buildOne(t, "claude", "hi")
	if !argsContain(cl.Spec.Args, "--dangerously-skip-permissions") {
		t.Errorf("claude args missing fallback --dangerously-skip-permissions: %v", cl.Spec.Args)
	}
}

// TestCursorCommandUsesOfficialFallback —— `agent` 不在 PATH 时,Build 必须使用
// %LOCALAPPDATA%/cursor-agent/agent.cmd(cmd.exe 包裹),禁止回退 cursor GUI。
func TestCursorCommandUsesOfficialFallback(t *testing.T) {
	localAppData := t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	agentDir := filepath.Join(localAppData, "cursor-agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agentCmd := filepath.Join(agentDir, "agent.cmd")
	if err := os.WriteFile(agentCmd, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldLook := runner.LookPathFn
	runner.LookPathFn = func(name string) (string, error) {
		switch strings.ToLower(name) {
		case "agent", "cursor":
			return "", fmt.Errorf("not found: %s", name)
		case "cmd.exe":
			return `C:\Windows\System32\cmd.exe`, nil
		}
		return "", fmt.Errorf("not found: %s", name)
	}
	t.Cleanup(func() { runner.LookPathFn = oldLook })

	cmd := buildOne(t, "cursor", "hi")
	if cmd.Spec.Resolve != `C:\Windows\System32\cmd.exe` {
		t.Fatalf("resolve = %q, want cmd.exe wrapper", cmd.Spec.Resolve)
	}
	if len(cmd.Spec.Prefix) != 2 || cmd.Spec.Prefix[1] != agentCmd {
		t.Fatalf("prefix = %v, want [/c %s]", cmd.Spec.Prefix, agentCmd)
	}
	// 禁止回退 cursor GUI:整条命令行任何位置都不得出现 GUI 的 cursor 命令
	for _, s := range append([]string{cmd.Spec.Resolve}, append(cmd.Spec.Prefix, cmd.Spec.Args...)...) {
		base := strings.ToLower(filepath.Base(s))
		if base == "cursor" || base == "cursor.exe" || base == "cursor.cmd" {
			t.Fatalf("GUI cursor command leaked into spawn line: %v", s)
		}
	}
}

// TestCursorEnvIsClean —— Cursor 子进程 env 必须清空 MSYSTEM/EXEPATH/SHELL,
// 且沿用 ANTHROPIC_* 剥离。
func TestCursorEnvIsClean(t *testing.T) {
	stubBackendResolution(t, settingsWithBypass)
	t.Setenv("MSYSTEM", "MINGW64")
	t.Setenv("EXEPATH", `C:\msys64\bin`)
	t.Setenv("SHELL", `/usr/bin/bash`)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sentinel-token")

	cmd := buildOne(t, "cursor", "hi")
	for _, kv := range cmd.Spec.Env {
		k := strings.ToUpper(kv[:strings.IndexByte(kv, '=')])
		switch k {
		case "MSYSTEM", "EXEPATH", "SHELL":
			t.Errorf("cursor env still contains %s", k)
		}
		if strings.HasPrefix(k, "ANTHROPIC_") {
			t.Errorf("cursor env still contains %s", k)
		}
	}
}

func TestBackendAssistantTextMode(t *testing.T) {
	stubBackendResolution(t, settingsWithBypass)
	for _, tc := range []struct {
		name string
		want AssistantTextMode
	}{
		{name: "claude", want: AssistantTextWhole},
		{name: "codebuddy", want: AssistantTextWhole},
		{name: "cursor", want: AssistantTextIncremental},
	} {
		cmd := buildOne(t, tc.name, "hi")
		if cmd.TextMode != tc.want {
			t.Errorf("%s TextMode = %v, want %v", tc.name, cmd.TextMode, tc.want)
		}
	}
}

// TestLongPromptUsesStdinAllBackends —— 200KB 正文必须走 stdin,argv 不含正文。
//
// stdin 支持实测结论(2026-11-29,最小 prompt 实测):
//   - codebuddy 2.185.0:`printf ... | codebuddy -p --output-format stream-json`
//     接受 stdin 正文(init 事件正常,无 prompt 缺失报错)。
//   - cursor-agent 2026.11.17(官方 agent.cmd):stdin 正文出现在 user 消息事件里,
//     确认支持。因此不启用 argv 退化分支(24KB 上限保留为契约注释,无需实现)。
func TestLongPromptUsesStdinAllBackends(t *testing.T) {
	stubBackendResolution(t, settingsWithBypass)
	payload := strings.Repeat("任务书-0123456789abcdef\n", 200*1024/21+1)[:200*1024]
	probe := payload[:128]

	for _, name := range []string{"claude", "codebuddy", "cursor"} {
		cmd := buildOne(t, name, payload)
		for _, a := range cmd.Spec.Args {
			if strings.Contains(a, probe) {
				t.Errorf("%s: argv contains prompt body: %q", name, a)
			}
		}
		if cmd.Spec.Stdin == nil {
			t.Errorf("%s: stdin is nil, prompt has nowhere to go", name)
			continue
		}
		data, err := io.ReadAll(cmd.Spec.Stdin)
		if err != nil {
			t.Errorf("%s: read stdin: %v", name, err)
			continue
		}
		if string(data) != payload {
			t.Errorf("%s: stdin payload mismatch: got %d bytes, want %d", name, len(data), len(payload))
		}
	}
}
