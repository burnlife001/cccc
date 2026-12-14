package runner

// stream_test.go —— SpawnStream 实时输出 / 退出码 / stdin 与 ResolveCommand 解析测试。
//
// helper 进程模式:用测试二进制自身(os.Args[0])以
// `-test.run=TestStreamHelperProcess -- <mode>` 重启,GO_WANT_HELPER=1 时
// TestStreamHelperProcess 扮演子进程,否则直接返回。

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer —— SpawnStream 内部由 os/exec 的 goroutine 写 stdout/stderr,
// 测试主 goroutine 同时轮询,必须加锁。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestStreamHelperProcess —— 子进程扮演入口;非 helper 调用直接返回。
func TestStreamHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER") != "1" {
		return
	}
	mode := ""
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	switch mode {
	case "publish-wait":
		// 先写 stdout/stderr,再阻塞等 stdin EOF(测试据此断言"退出前已收到输出")
		fmt.Fprintln(os.Stdout, "OUT-LINE")
		fmt.Fprintln(os.Stderr, "ERR-LINE")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "exit3":
		os.Exit(3)
	case "stdin-len":
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "read stdin:", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stdout, "LEN=%d\n", len(data))
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode:", mode)
		os.Exit(2)
	}
}

func helperSpec(mode string, stdin io.Reader) ProcessSpec {
	return ProcessSpec{
		Resolve: os.Args[0],
		Args:    []string{"-test.run=TestStreamHelperProcess", "--", mode},
		Env:     append(os.Environ(), "GO_WANT_HELPER=1"),
		Stdin:   stdin,
	}
}

// TestSpawnStreamPublishesBeforeExit —— 子进程未退出时,stdout/stderr 已实时到达 writer。
func TestSpawnStreamPublishesBeforeExit(t *testing.T) {
	pr, pw := io.Pipe()
	var outBuf, errBuf syncBuffer

	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := SpawnStream(helperSpec("publish-wait", pr), &outBuf, &errBuf)
		done <- result{code, err}
	}()

	// 轮询等待两个 writer 都收到内容(子进程仍阻塞在 stdin 上)
	deadline := time.Now().Add(15 * time.Second)
	for {
		if strings.Contains(outBuf.String(), "OUT-LINE") &&
			strings.Contains(errBuf.String(), "ERR-LINE") {
			break
		}
		if time.Now().After(deadline) {
			pw.Close()
			t.Fatalf("output not published before exit: stdout=%q stderr=%q",
				outBuf.String(), errBuf.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 断言:内容到达时进程尚未退出
	select {
	case r := <-done:
		t.Fatalf("process exited before test released it: code=%d err=%v", r.code, r.err)
	default:
	}

	// 放行:关闭 stdin,helper 读到 EOF 后退出
	if err := pw.Close(); err != nil {
		t.Fatalf("close stdin pipe: %v", err)
	}
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("SpawnStream err: %v", r.err)
		}
		if r.code != 0 {
			t.Fatalf("exit code = %d, want 0", r.code)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("process did not exit after stdin closed")
	}
}

// TestSpawnStreamReturnsExitCode —— 非零退出返回 (code, nil),不当 error。
func TestSpawnStreamReturnsExitCode(t *testing.T) {
	var outBuf, errBuf syncBuffer
	code, err := SpawnStream(helperSpec("exit3", nil), &outBuf, &errBuf)
	if err != nil {
		t.Fatalf("non-zero exit must not be an error, got: %v", err)
	}
	if code != 3 {
		t.Fatalf("exit code = %d, want 3", code)
	}
}

// TestSpawnStreamStartFailure —— 启动失败返回 (1, err)。
func TestSpawnStreamStartFailure(t *testing.T) {
	spec := ProcessSpec{
		Resolve: filepath.Join(t.TempDir(), "no-such-exe.exe"),
	}
	code, err := SpawnStream(spec, io.Discard, io.Discard)
	if err == nil {
		t.Fatal("expected error for missing executable")
	}
	if code != 1 {
		t.Fatalf("start failure code = %d, want 1", code)
	}
}

// TestLongPromptUsesStdin —— 200KB 正文走 stdin,argv 不含正文。
func TestLongPromptUsesStdin(t *testing.T) {
	payload := strings.Repeat("长任务书-0123456789abcdef\n", 200*1024/22+1)[:200*1024]
	var outBuf, errBuf syncBuffer
	spec := helperSpec("stdin-len", strings.NewReader(payload))
	code, err := SpawnStream(spec, &outBuf, &errBuf)
	if err != nil {
		t.Fatalf("SpawnStream err: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "LEN=204800") {
		t.Fatalf("helper did not report full stdin length, stdout=%q", outBuf.String())
	}
	// argv 任何参数都不得含正文片段
	probe := payload[:128]
	for _, a := range spec.Args {
		if strings.Contains(a, probe) {
			t.Fatalf("argv contains prompt body: %q", a)
		}
	}
}

// stubLookPath 替换 LookPathFn,t.Cleanup 还原。
func stubLookPath(t *testing.T, fn func(string) (string, error)) {
	t.Helper()
	old := LookPathFn
	LookPathFn = fn
	t.Cleanup(func() { LookPathFn = old })
}

// TestResolveCommandCmdWrapper —— PATH 未命中时按 fallback 取 .cmd,并用 cmd.exe /c 包裹。
func TestResolveCommandCmdWrapper(t *testing.T) {
	dir := t.TempDir()
	cmdFile := filepath.Join(dir, "codebuddy.cmd")
	if err := os.WriteFile(cmdFile, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const fakeCmdExe = `C:\Windows\System32\cmd.exe`
	stubLookPath(t, func(name string) (string, error) {
		switch strings.ToLower(name) {
		case "codebuddy":
			return "", errors.New("not found")
		case "cmd.exe":
			return fakeCmdExe, nil
		}
		return "", errors.New("not found")
	})

	resolve, prefix, err := ResolveCommand("codebuddy", []string{cmdFile})
	if err != nil {
		t.Fatalf("ResolveCommand err: %v", err)
	}
	if resolve != fakeCmdExe {
		t.Fatalf("resolve = %q, want %q", resolve, fakeCmdExe)
	}
	if len(prefix) != 2 || prefix[0] != "/c" || prefix[1] != cmdFile {
		t.Fatalf("prefix = %v, want [/c %s]", prefix, cmdFile)
	}
}

// TestResolveCommandCursorOfficialFallback —— `agent` 不在 PATH 时回退到
// 官方安装路径 %LOCALAPPDATA%/cursor-agent/agent.cmd(不得回退 cursor GUI)。
func TestResolveCommandCursorOfficialFallback(t *testing.T) {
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
	const fakeCmdExe = `C:\Windows\System32\cmd.exe`
	stubLookPath(t, func(name string) (string, error) {
		switch strings.ToLower(name) {
		case "agent", "cursor":
			return "", errors.New("not found")
		case "cmd.exe":
			return fakeCmdExe, nil
		}
		return "", errors.New("not found")
	})

	fallback := filepath.Join(os.Getenv("LOCALAPPDATA"), "cursor-agent", "agent.cmd")
	resolve, prefix, err := ResolveCommand("agent", []string{fallback})
	if err != nil {
		t.Fatalf("ResolveCommand err: %v", err)
	}
	if resolve != fakeCmdExe {
		t.Fatalf("resolve = %q, want cmd.exe wrapper %q", resolve, fakeCmdExe)
	}
	if len(prefix) != 2 || prefix[1] != agentCmd {
		t.Fatalf("prefix = %v, want [/c %s]", prefix, agentCmd)
	}
}

// TestResolveCommandRejectsNonAbsolute —— 解析结果非绝对路径时报错。
func TestResolveCommandRejectsNonAbsolute(t *testing.T) {
	stubLookPath(t, func(name string) (string, error) {
		return `relative\agent.exe`, nil
	})
	if _, _, err := ResolveCommand("agent", nil); err == nil {
		t.Fatal("expected error for non-absolute resolved path")
	}
}
