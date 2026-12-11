package main

// it_task_test.go —— run/resume/watch/pool 集成测试:假 Backend(helper 进程)
// 产生实时输出、额度换路、刷新等待与终态事件;不向真实模型发请求。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccc/src/backend"
	"ccc/src/pool"
	"ccc/src/runner"
	"ccc/src/scheduler"
)

// ----- 假后端:helper 进程按模式产出 stream-json -----

// TestTaskHelperProcess —— 子进程扮演入口。
func TestTaskHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_TASK_HELPER") != "1" {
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
	case "success":
		// 先写一行(实时性),再写交付文件,最后 result
		fmt.Fprintln(os.Stdout, `{"type":"assistant","message":{"content":[{"type":"text","text":"working on it"}]}}`)
		time.Sleep(150 * time.Millisecond)
		if err := os.WriteFile("hello.txt", []byte("hello from task\n"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write hello.txt:", err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, `{"type":"result","is_error":false,"result":"done"}`)
		os.Exit(0)
	case "quota":
		fmt.Fprintln(os.Stdout, `{"type":"result","is_error":true,"result":"API Error: 429 insufficient_quota"}`)
		os.Exit(1)
	case "crash":
		fmt.Fprintln(os.Stderr, "fatal: something broke")
		os.Exit(2)
	case "cursor":
		// cursor(--stream-partial-output)形态:分片带 timestamp_ms；
		// 中间累计快照带 model_call_id，最终快照无 timestamp_ms。
		timestamp := 1
		emitDelta := func(text string) {
			fmt.Fprintf(os.Stdout, `{"type":"assistant","timestamp_ms":%d,"message":{"content":[{"type":"text","text":%q}]}}`+"\n", timestamp, text)
			timestamp++
		}
		emitSnapshot := func(text string, intermediate bool) {
			if intermediate {
				fmt.Fprintf(os.Stdout, `{"type":"assistant","model_call_id":"call-1","timestamp_ms":%d,"message":{"content":[{"type":"text","text":%q}]}}`+"\n", timestamp, text)
				timestamp++
				return
			}
			fmt.Fprintf(os.Stdout, `{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`+"\n", text)
		}
		for _, frag := range []string{"正在", "创建", " 计划", "\n"} {
			emitDelta(frag)
		}
		emitSnapshot("正在创建 计划\n", true)
		for _, frag := range []string{"已", "完成"} {
			emitDelta(frag)
		}
		emitSnapshot("已完成", false)
		time.Sleep(150 * time.Millisecond)
		if err := os.WriteFile("hello.txt", []byte("hello from task\n"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write hello.txt:", err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, `{"type":"result","is_error":false,"result":"done"}`)
		os.Exit(0)
	default:
		os.Exit(9)
	}
}

// fakeBackend —— 按路线名前缀选择 helper 模式:bad-* → quota,crash-* → crash,
// inc-* → cursor(分片 + 累计快照,增量文本语义),其余 → success。
type fakeBackend struct{ name string }

func (f fakeBackend) Name() string { return f.name }

func (f fakeBackend) Build(req backend.Request) (backend.Command, error) {
	if strings.HasPrefix(req.Route.Name, "badbuild-") {
		return backend.Command{}, fmt.Errorf("%s CLI not found in PATH", req.Route.Backend)
	}
	mode := "success"
	textMode := backend.AssistantTextWhole
	switch {
	case strings.HasPrefix(req.Route.Name, "inc-"):
		mode = "cursor"
		textMode = backend.AssistantTextIncremental
	case strings.HasPrefix(req.Route.Name, "bad-"):
		mode = "quota"
	case strings.HasPrefix(req.Route.Name, "crash-"):
		mode = "crash"
	}
	return backend.Command{
		TextMode: textMode,
		Spec: runner.ProcessSpec{
			Resolve: os.Args[0],
			Args:    []string{"-test.run=TestTaskHelperProcess", "--", mode},
			Dir:     req.WorkDir,
			Env:     append(os.Environ(), "GO_WANT_TASK_HELPER=1"),
			Stdin:   strings.NewReader(req.Prompt),
		},
	}, nil
}

func (f fakeBackend) Classify(o backend.Outcome) backend.FailureKind {
	return backend.ClassifyOutcome(o)
}

// ----- 测试环境组装 -----

var taskTestStart = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type taskEnv struct {
	runsRoot string
	clock    *scheduler.FakeClock
	notified []pool.Event
	notifyFn func(argv []string, ev pool.Event) error
}

// setupTaskEnv 覆盖全部全局注入点,返回测试环境。t.Cleanup 全部还原。
func setupTaskEnv(t *testing.T, cfgJSON string) *taskEnv {
	t.Helper()
	dir := t.TempDir()
	env := &taskEnv{
		runsRoot: filepath.Join(dir, "runs"),
		clock:    scheduler.NewFakeClock(taskTestStart),
	}
	cfgPath := filepath.Join(dir, "scheduler.json")
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	oldRuns := pool.RunsRootFn
	pool.RunsRootFn = func() string { return env.runsRoot }
	oldCfg := scheduler.ConfigPathFn
	scheduler.ConfigPathFn = func() string { return cfgPath }
	oldQuota := scheduler.QuotaStatePathFn
	scheduler.QuotaStatePathFn = func() string { return filepath.Join(env.runsRoot, "quota-state.json") }
	oldFactory := backend.Factory
	backend.Factory = func(name string) (backend.Backend, error) { return fakeBackend{name}, nil }
	oldClock := clockFn
	clockFn = func() scheduler.Clock { return env.clock }
	oldNotify := notifyFn
	notifyFn = func(argv []string, ev pool.Event) error {
		env.notified = append(env.notified, ev)
		if env.notifyFn != nil {
			return env.notifyFn(argv, ev)
		}
		return nil
	}
	t.Cleanup(func() {
		pool.RunsRootFn = oldRuns
		scheduler.ConfigPathFn = oldCfg
		scheduler.QuotaStatePathFn = oldQuota
		backend.Factory = oldFactory
		clockFn = oldClock
		notifyFn = oldNotify
	})
	return env
}

const cfgGoodOnly = `{"routes":[
  {"name":"good-1","backend":"claude","account":"acct-good","claude_profile":"p","model":"m","priority":10}
],"notify":{"enabled":false,"argv":[]}}`

const cfgBadThenGood = `{"routes":[
  {"name":"bad-1","backend":"claude","account":"acct-bad","claude_profile":"p","model":"m","priority":0},
  {"name":"good-1","backend":"codebuddy","account":"acct-good","model":"m","priority":10}
],"notify":{"enabled":false,"argv":[]}}`

const cfgNotify = `{"routes":[
  {"name":"good-1","backend":"claude","account":"acct-good","claude_profile":"p","model":"m","priority":10}
],"notify":{"enabled":true,"argv":["fake-notifier"]}}`

// cfgZeroQuota 唯一路线额度 0,reset 在 1 小时后。
const cfgZeroQuota = `{"routes":[
  {"name":"good-1","backend":"claude","account":"acct-good","claude_profile":"p","model":"m","priority":10,
   "quota":{"remaining":0,"reset_at":"2026-11-29T13:00:00Z"}}
],"notify":{"enabled":false,"argv":[]}}`

// writeTaskFile 在独立目录写 task.md(工作目录即文件所在目录)。
func writeTaskFile(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "task.md")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// captureStdout 捕获 fn 运行期间的 os.Stdout 输出。
func captureStdout(t *testing.T, fn func() int) (string, int) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := fn()
	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String(), code
}

// captureStderr 捕获 fn 运行期间的 os.Stderr 输出。
func captureStderr(t *testing.T, fn func() int) (string, int) {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	code := fn()
	w.Close()
	os.Stderr = old
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String(), code
}

// TestCmdRunUnknownBackendIsUsageError —— --backend 全是未知值:退出码 2,
// stderr 指明未知值,不落 blocked;路由名/后端类型命中时继续读任务。
func TestCmdRunUnknownBackendIsUsageError(t *testing.T) {
	setupTaskEnv(t, cfgBadThenGood)
	missing := filepath.Join(t.TempDir(), "nope.task.md")

	errOut, code := captureStderr(t, func() int {
		return cmdRun([]string{missing, "--quiet", "--backend", "nope-xyz"})
	})
	if code != 2 || !strings.Contains(errOut, "unknown --backend value(s): nope-xyz") {
		t.Fatalf("unknown filter: code=%d stderr=%q", code, errOut)
	}
	if strings.Contains(errOut, "no candidates") {
		t.Fatalf("unknown filter reached blocked path: %q", errOut)
	}

	// 路由名(大小写不敏感)命中 → 过滤通过,走到读任务(文件不存在)
	errOut, code = captureStderr(t, func() int {
		return cmdRun([]string{missing, "--quiet", "--backend", "GOOD-1"})
	})
	if code != 2 || !strings.Contains(errOut, "task: read") {
		t.Fatalf("route name filter: code=%d stderr=%q", code, errOut)
	}
}

// readEvents 读任务的 events.jsonl。
func readEvents(t *testing.T, env *taskEnv, taskID string) []pool.Event {
	t.Helper()
	events, err := pool.ReadEvents(filepath.Join(env.runsRoot, taskID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func eventTypes(events []pool.Event) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.Type
	}
	return out
}

func loadState(t *testing.T, env *taskEnv, taskID string) pool.State {
	t.Helper()
	s, err := pool.OpenStore(filepath.Join(env.runsRoot, taskID), taskID, "")
	if err != nil {
		t.Fatal(err)
	}
	return s.State()
}

// ----- 测试 -----

// TestRunSuccessEndToEnd —— 假后端成功:退出 0、awaiting_review、hello.txt、
// attempt 日志非空、事件含 queued/started/route_selected/awaiting_review。
func TestRunSuccessEndToEnd(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 0 {
		t.Fatalf("run exit = %d, want 0", code)
	}
	task, err := pool.LoadTask(taskPath)
	if err != nil {
		t.Fatal(err)
	}

	st := loadState(t, env, task.ID)
	if st.State != pool.StateAwaitingReview {
		t.Fatalf("state = %q, want awaiting_review", st.State)
	}
	if st.Attempt != 1 {
		t.Fatalf("attempt = %d, want 1", st.Attempt)
	}

	// 交付文件在任务工作目录
	if _, err := os.Stat(filepath.Join(filepath.Dir(taskPath), "hello.txt")); err != nil {
		t.Fatalf("hello.txt not delivered: %v", err)
	}
	// attempt 日志非空
	logData, err := os.ReadFile(filepath.Join(env.runsRoot, task.ID, "attempt-1.stdout.log"))
	if err != nil || len(logData) == 0 {
		t.Fatalf("attempt-1.stdout.log missing or empty: %v", err)
	}

	types := eventTypes(readEvents(t, env, task.ID))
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
}

// TestRunTokenNeverLeaks —— 哨兵 token 不出现在事件与 attempt 日志。
func TestRunTokenNeverLeaks(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sentinel-token-12345")
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	if code := cmdRun([]string{taskPath, "--quiet"}); code != 0 {
		t.Fatalf("run exit = %d", code)
	}
	task, _ := pool.LoadTask(taskPath)
	dir := filepath.Join(env.runsRoot, task.ID)
	for _, name := range []string{"events.jsonl", "attempt-1.stdout.log", "attempt-1.stderr.log", "state.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(data), "sentinel-token-12345") {
			t.Fatalf("sentinel token leaked into %s", name)
		}
	}
}

// TestRunQuotaSwitchesRoute —— 首路线 quota → 排除账户换路成功;attempt=2;
// 事件含 quota_excluded;quota-state.json 已写。
func TestRunQuotaSwitchesRoute(t *testing.T) {
	env := setupTaskEnv(t, cfgBadThenGood)
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 0 {
		t.Fatalf("run exit = %d, want 0", code)
	}
	task, _ := pool.LoadTask(taskPath)
	st := loadState(t, env, task.ID)
	if st.State != pool.StateAwaitingReview || st.Attempt != 2 {
		t.Fatalf("state = %q attempt = %d, want awaiting_review/2", st.State, st.Attempt)
	}
	types := eventTypes(readEvents(t, env, task.ID))
	found := false
	for _, typ := range types {
		if typ == pool.EventQuotaExcluded {
			found = true
		}
	}
	if !found {
		t.Fatalf("quota_excluded missing: %v", types)
	}
	// 覆盖文件已写且 acct-bad 被封
	data, err := os.ReadFile(filepath.Join(env.runsRoot, "quota-state.json"))
	if err != nil {
		t.Fatalf("quota-state.json: %v", err)
	}
	if !strings.Contains(string(data), "acct-bad") {
		t.Fatalf("acct-bad not in quota-state.json: %s", data)
	}
}

// TestRunRecoveryDoesNotRestartLiveAttempt —— 锁持有者存活:第二次 run 退出 6,
// attempt 不增。
func TestRunRecoveryDoesNotRestartLiveAttempt(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)

	// 伪造存活持有者锁
	dir := filepath.Join(env.runsRoot, task.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldAlive := pool.ProcessAliveFn
	pool.ProcessAliveFn = func(pid uint32, startedAt time.Time) bool { return true }
	t.Cleanup(func() { pool.ProcessAliveFn = oldAlive })
	lockContent := `{"pid":12345,"started_at":"2026-11-29T11:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "supervisor.lock"), []byte(lockContent), 0o644); err != nil {
		t.Fatal(err)
	}

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 6 {
		t.Fatalf("run with live lock exit = %d, want 6", code)
	}
	st := loadState(t, env, task.ID)
	if st.Attempt != 0 {
		t.Fatalf("attempt = %d, want 0 (no new attempt)", st.Attempt)
	}
}

// TestRunRejectsNonTerminal —— 任务已是非终态:run 退出 6 并提示 resume。
func TestRunRejectsNonTerminal(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)

	// 预置 running 状态(无锁 = supervisor 已死,但 run 不管:非终态即拒)
	s, err := pool.OpenStore(filepath.Join(env.runsRoot, task.ID), task.ID, task.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateClaimed, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateRunning, nil); err != nil {
		t.Fatal(err)
	}

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 6 {
		t.Fatalf("run on non-terminal exit = %d, want 6", code)
	}
}

// TestRunWaitingQuotaExitsWithoutSleeping —— 全部候选额度未恢复:run 立即
// 返回 5,不前台盲睡,状态 waiting_quota。
func TestRunWaitingQuotaExitsWithoutSleeping(t *testing.T) {
	env := setupTaskEnv(t, cfgZeroQuota)
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 5 {
		t.Fatalf("run exit = %d, want 5", code)
	}
	if sleeps := env.clock.Sleeps(); len(sleeps) != 0 {
		t.Fatalf("run must not sleep in foreground: %v", sleeps)
	}
	task, _ := pool.LoadTask(taskPath)
	st := loadState(t, env, task.ID)
	if st.State != pool.StateWaitingQuota {
		t.Fatalf("state = %q, want waiting_quota", st.State)
	}
	if !st.WaitUntil.Equal(time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("WaitUntil = %v", st.WaitUntil)
	}
}

// TestResumeWaitUsesFakeClock —— resume --wait 用 fake clock 睡到 reset 点,
// 然后执行成功。
func TestResumeWaitUsesFakeClock(t *testing.T) {
	env := setupTaskEnv(t, cfgZeroQuota)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)

	if code := cmdRun([]string{taskPath, "--quiet"}); code != 5 {
		t.Fatalf("setup run exit = %d, want 5", code)
	}

	code := cmdResume([]string{task.ID, "--wait", "--quiet"})
	if code != 0 {
		t.Fatalf("resume --wait exit = %d, want 0", code)
	}
	// fake clock 睡到 13:00(1 小时),且只睡了这一段
	sleeps := env.clock.Sleeps()
	if len(sleeps) != 1 || sleeps[0] != time.Hour {
		t.Fatalf("sleeps = %v, want [1h]", sleeps)
	}
	st := loadState(t, env, task.ID)
	if st.State != pool.StateAwaitingReview {
		t.Fatalf("state = %q, want awaiting_review", st.State)
	}
	// 等待不计尝试:waiting 前 0 次 spawn,等待后 1 次
	if st.Attempt != 1 {
		t.Fatalf("attempt = %d, want 1 (quota wait must not consume attempts)", st.Attempt)
	}
}

// TestResumeNoWaitExits5 —— resume --no-wait 未到点直接退出 5。
func TestResumeNoWaitExits5(t *testing.T) {
	env := setupTaskEnv(t, cfgZeroQuota)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)

	if code := cmdRun([]string{taskPath, "--quiet"}); code != 5 {
		t.Fatalf("setup run exit = %d", code)
	}
	code := cmdResume([]string{task.ID, "--no-wait", "--quiet"})
	if code != 5 {
		t.Fatalf("resume --no-wait exit = %d, want 5", code)
	}
	if sleeps := env.clock.Sleeps(); len(sleeps) != 0 {
		t.Fatalf("--no-wait must not sleep: %v", sleeps)
	}
}

// TestResumeAfterCrash —— 强杀 supervisor(死锁残留)后 resume:记 interrupted,
// 开新 attempt 完成。
func TestResumeAfterCrash(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)
	dir := filepath.Join(env.runsRoot, task.ID)

	// 模拟崩溃现场:state=running,attempt=1,锁残留但持有者已死
	s, err := pool.OpenStore(dir, task.ID, task.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateClaimed, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateRunning, func(st *pool.State) { st.Attempt = 1 }); err != nil {
		t.Fatal(err)
	}
	oldAlive := pool.ProcessAliveFn
	pool.ProcessAliveFn = func(pid uint32, startedAt time.Time) bool { return false }
	t.Cleanup(func() { pool.ProcessAliveFn = oldAlive })
	if err := os.WriteFile(filepath.Join(dir, "supervisor.lock"),
		[]byte(`{"pid":99999,"started_at":"2026-11-29T11:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	code := cmdResume([]string{task.ID, "--quiet"})
	if code != 0 {
		t.Fatalf("resume exit = %d, want 0", code)
	}
	types := eventTypes(readEvents(t, env, task.ID))
	found := false
	for _, typ := range types {
		if typ == pool.EventInterrupted {
			found = true
		}
	}
	if !found {
		t.Fatalf("interrupted event missing: %v", types)
	}
	st := loadState(t, env, task.ID)
	if st.State != pool.StateAwaitingReview || st.Attempt != 2 {
		t.Fatalf("state = %q attempt = %d, want awaiting_review/2", st.State, st.Attempt)
	}
}

// TestNotifierReceivesTerminalEventOnce —— 通知失败不推进 last_notified_seq;
// resume 补发一次;成功后再 resume 不重复。
func TestNotifierReceivesTerminalEventOnce(t *testing.T) {
	env := setupTaskEnv(t, cfgNotify)
	// 第一次通知(queued)失败,之后恢复
	failFirst := true
	env.notifyFn = func(argv []string, ev pool.Event) error {
		if failFirst {
			failFirst = false
			return fmt.Errorf("notifier crashed")
		}
		return nil
	}
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)

	if code := cmdRun([]string{taskPath, "--quiet"}); code != 0 {
		t.Fatalf("run exit = %d", code)
	}
	// 首条通知失败后,后续事件不再尝试(保序),last_notified_seq 停在 0
	st := loadState(t, env, task.ID)
	if st.LastNotifiedSeq != 0 {
		t.Fatalf("LastNotifiedSeq = %d, want 0 (first notify failed)", st.LastNotifiedSeq)
	}
	runCalls := len(env.notified)
	if runCalls != 1 {
		t.Fatalf("notify calls during run = %d, want 1 (ordered, stop on failure)", runCalls)
	}

	// resume(终态):补发全部 pending,含终态事件,且仅一次
	if code := cmdResume([]string{task.ID, "--quiet"}); code != 0 {
		t.Fatalf("resume exit = %d", code)
	}
	st = loadState(t, env, task.ID)
	events := readEvents(t, env, task.ID)
	if st.LastNotifiedSeq != uint64(len(events)) {
		t.Fatalf("LastNotifiedSeq = %d, want %d", st.LastNotifiedSeq, len(events))
	}
	terminalCount := 0
	for _, ev := range env.notified {
		if ev.Type == pool.EventAwaitingReview {
			terminalCount++
		}
	}
	if terminalCount != 1 {
		t.Fatalf("terminal event notified %d times, want exactly 1", terminalCount)
	}

	// 再次 resume:无 pending,不再通知
	callsBefore := len(env.notified)
	if code := cmdResume([]string{task.ID, "--quiet"}); code != 0 {
		t.Fatalf("second resume exit = %d", code)
	}
	if len(env.notified) != callsBefore {
		t.Fatalf("second resume re-notified: %d → %d calls", callsBefore, len(env.notified))
	}
}

// TestWatchMatchesRunEventSequence —— run --quiet 与 watch 打印同一序号序列。
func TestWatchMatchesRunEventSequence(t *testing.T) {
	setupTaskEnv(t, cfgBadThenGood)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)

	runOut, code := captureStdout(t, func() int {
		return cmdRun([]string{taskPath, "--quiet"})
	})
	if code != 0 {
		t.Fatalf("run exit = %d", code)
	}

	watchOut, code := captureStdout(t, func() int {
		return cmdWatch([]string{task.ID})
	})
	if code != 0 {
		t.Fatalf("watch exit = %d", code)
	}

	extractSeqs := func(out string) []uint64 {
		var seqs []uint64
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "[event] ") {
				continue
			}
			var ev pool.Event
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "[event] ")), &ev); err != nil {
				t.Fatalf("event line not JSON: %q", line)
			}
			seqs = append(seqs, ev.Seq)
		}
		return seqs
	}
	runSeqs := extractSeqs(runOut)
	watchSeqs := extractSeqs(watchOut)
	if len(runSeqs) == 0 || len(watchSeqs) == 0 {
		t.Fatalf("no event lines: run=%v watch=%v", runSeqs, watchSeqs)
	}
	if fmt.Sprint(runSeqs) != fmt.Sprint(watchSeqs) {
		t.Fatalf("seq mismatch: run=%v watch=%v", runSeqs, watchSeqs)
	}
	// 序号连续
	for i, s := range runSeqs {
		if s != uint64(i+1) {
			t.Fatalf("seqs not contiguous: %v", runSeqs)
		}
	}
}

// TestPoolRunSerial —— pool run 按文件名顺序串行,全部 awaiting_review。
func TestPoolRunSerial(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	dir := t.TempDir()
	for _, name := range []string{"b.task.md", "a.task.md", "ignored.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("写 hello.txt\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	code := cmdPool([]string{"run", dir, "--quiet"})
	if code != 0 {
		t.Fatalf("pool run exit = %d", code)
	}
	// 两个 .task.md 都完成;ignored.md 不碰
	entries, err := os.ReadDir(env.runsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("runs entries = %d, want 2", len(entries))
	}
	for _, e := range entries {
		st := loadState(t, env, e.Name())
		if st.State != pool.StateAwaitingReview {
			t.Fatalf("task %s state = %q", e.Name(), st.State)
		}
	}
}

// TestRunCrashIsFailed —— 普通非零退出(无错误文本)→ failed,退出 4。
func TestRunCrashIsFailed(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	// crash-* 路线:helper 直接非零退出
	cfg := `{"routes":[
	  {"name":"crash-1","backend":"claude","account":"acct-x","claude_profile":"p","model":"m","priority":10}
	],"notify":{"enabled":false,"argv":[]}}`
	// 重写配置
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "scheduler.json")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	oldCfg := scheduler.ConfigPathFn
	scheduler.ConfigPathFn = func() string { return cfgPath }
	t.Cleanup(func() { scheduler.ConfigPathFn = oldCfg })

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 4 {
		t.Fatalf("run exit = %d, want 4 (failed)", code)
	}
	task, _ := pool.LoadTask(taskPath)
	st := loadState(t, env, task.ID)
	if st.State != pool.StateFailed {
		t.Fatalf("state = %q, want failed", st.State)
	}
	// other 不重试:只 spawn 一次
	if st.Attempt != 1 {
		t.Fatalf("attempt = %d, want 1", st.Attempt)
	}
}

// TestResumeOrphanChildAlive —— supervisor 被强杀但 child 仍存活:resume 不得
// 再 spawn(同一任务任意时刻只有一个存活 child),退出 6(评审 I3)。
func TestResumeOrphanChildAlive(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)
	dir := filepath.Join(env.runsRoot, task.ID)

	// 崩溃现场:state=running,attempt=1,child PID 5555 仍存活;supervisor 锁已死
	childStart := taskTestStart
	s, err := pool.OpenStore(dir, task.ID, task.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateClaimed, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateRunning, func(st *pool.State) {
		st.Attempt = 1
		st.PID = 5555
		st.PIDStart = childStart
	}); err != nil {
		t.Fatal(err)
	}
	oldAlive := pool.ProcessAliveFn
	pool.ProcessAliveFn = func(pid uint32, startedAt time.Time) bool { return pid == 5555 }
	t.Cleanup(func() { pool.ProcessAliveFn = oldAlive })
	if err := os.WriteFile(filepath.Join(dir, "supervisor.lock"),
		[]byte(`{"pid":99999,"started_at":"2026-11-29T11:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	code := cmdResume([]string{task.ID, "--quiet"})
	if code != 6 {
		t.Fatalf("resume with live orphan child exit = %d, want 6", code)
	}
	st := loadState(t, env, task.ID)
	if st.Attempt != 1 {
		t.Fatalf("attempt = %d, want 1 (no new spawn while child alive)", st.Attempt)
	}
	if st.State != pool.StateRunning {
		t.Fatalf("state = %q, want running (untouched)", st.State)
	}
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"type":"interrupted"`) {
		t.Fatalf("live-child recovery did not record interrupted: %s", data)
	}
}

// TestRunFirstRecoveryRecordsInterruptedOnce —— 用户先误用 run、再按提示 resume 时,
// 第一次 run 已接管旧锁,必须留下 interrupted;后续 resume 不得重复记录。
func TestRunFirstRecoveryRecordsInterruptedOnce(t *testing.T) {
	env := setupTaskEnv(t, cfgGoodOnly)
	taskPath := writeTaskFile(t, "写 hello.txt\n")
	task, _ := pool.LoadTask(taskPath)
	dir := filepath.Join(env.runsRoot, task.ID)

	s, err := pool.OpenStore(dir, task.ID, task.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateClaimed, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(pool.StateRunning, func(st *pool.State) {
		st.Attempt = 1
		st.PID = 5555
		st.PIDStart = taskTestStart
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "supervisor.lock"),
		[]byte(`{"pid":99999,"started_at":"2026-11-29T11:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	oldAlive := pool.ProcessAliveFn
	pool.ProcessAliveFn = func(pid uint32, startedAt time.Time) bool { return false }
	t.Cleanup(func() { pool.ProcessAliveFn = oldAlive })

	if code := cmdRun([]string{taskPath, "--quiet"}); code != 6 {
		t.Fatalf("run on nonterminal crashed task exit = %d, want 6", code)
	}
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), `"type":"interrupted"`); n != 1 {
		t.Fatalf("interrupted count after run-first = %d, want 1: %s", n, data)
	}
	if code := cmdResume([]string{task.ID, "--quiet"}); code != 0 {
		t.Fatalf("resume after run-first exit = %d, want 0", code)
	}
	data, err = os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), `"type":"interrupted"`); n != 1 {
		t.Fatalf("interrupted duplicated after resume: %d, events: %s", n, data)
	}
}

// TestRunBuildFailureSwitchesRoute —— 路线 CLI 缺失(Build 失败)不算 spawn 尝试,
// 直接换到下一路线(评审 I4)。
func TestRunBuildFailureSwitchesRoute(t *testing.T) {
	cfg := `{"routes":[
	  {"name":"badbuild-1","backend":"codebuddy","account":"acct-x","model":"m","priority":0},
	  {"name":"good-1","backend":"claude","account":"acct-good","claude_profile":"p","model":"m","priority":10}
	],"notify":{"enabled":false,"argv":[]}}`
	env := setupTaskEnv(t, cfg)
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 0 {
		t.Fatalf("run exit = %d, want 0 (switch past unbuildable route)", code)
	}
	task, _ := pool.LoadTask(taskPath)
	st := loadState(t, env, task.ID)
	if st.State != pool.StateAwaitingReview {
		t.Fatalf("state = %q, want awaiting_review", st.State)
	}
	if st.Attempt != 1 {
		t.Fatalf("attempt = %d, want 1 (build failure must not consume spawn attempts)", st.Attempt)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(taskPath), "hello.txt")); err != nil {
		t.Fatalf("hello.txt not delivered: %v", err)
	}
}

// TestRunAllRoutesBuildFail —— 全部路线 Build 失败 → failed(退出 4),attempt=0。
func TestRunAllRoutesBuildFail(t *testing.T) {
	cfg := `{"routes":[
	  {"name":"badbuild-1","backend":"codebuddy","account":"acct-x","model":"m","priority":10}
	],"notify":{"enabled":false,"argv":[]}}`
	env := setupTaskEnv(t, cfg)
	taskPath := writeTaskFile(t, "写 hello.txt\n")

	code := cmdRun([]string{taskPath, "--quiet"})
	if code != 4 {
		t.Fatalf("run exit = %d, want 4", code)
	}
	task, _ := pool.LoadTask(taskPath)
	st := loadState(t, env, task.ID)
	if st.State != pool.StateFailed || st.Attempt != 0 {
		t.Fatalf("state = %q attempt = %d, want failed/0", st.State, st.Attempt)
	}
}
