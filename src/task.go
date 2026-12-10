package main

// task.go —— 多 CLI 任务调度命令:run / resume / watch / pool。
//
// run/resume 是单任务唯一 supervisor(前台进程,持 supervisor.lock);
// watch 只读跟随。子进程退出只到 awaiting_review,验收归主 agent。
// 唤醒路径是常驻命令本身:每条事件一行 [event] <json>(Monitor/后台运行
// run --quiet、resume --wait、watch 即可);notify.argv 只是可选外部通知。
//
// 退出码:0=awaiting_review,2=用法错误,3=blocked,4=failed,
// 5=waiting_quota,6=recovery_needed(锁被存活进程持有或恢复依据不足)。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ccc/src/backend"
	"ccc/src/pool"
	"ccc/src/runner"
	"ccc/src/scheduler"
	"ccc/src/syswin"
)

// 测试注入点:时间源与通知执行(集成测试替换,不真睡/不真发通知)。
var (
	clockFn  = func() scheduler.Clock { return scheduler.RealClock{} }
	notifyFn = defaultNotify
)

// defaultNotify —— 调 scheduler.json 的可信 notify.argv(字符串数组,不经
// shell),stdin 喂单条事件 JSON。通知不是唤醒机制,失败只记 stderr。
func defaultNotify(argv []string, ev pool.Event) error {
	if len(argv) == 0 {
		return nil
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	code, err := runner.SpawnStream(runner.ProcessSpec{
		Resolve: argv[0],
		Args:    argv[1:],
		Stdin:   bytes.NewReader(data),
	}, io.Discard, io.Discard)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("notify argv %q exit %d", argv[0], code)
	}
	return nil
}

// runOptions —— run/resume/pool 的旗标集合。
type runOptions struct {
	quiet    bool
	backends []string // --backend 白名单(空 = 全部)
	wait     bool     // resume --wait
	noWait   bool     // resume --no-wait
}

// ----- 子命令入口 -----

// backendUsageError —— --backend 全是未知值(既非后端类型也非路由名)时打印
// 一行用法错误并返回 true;部分命中时未知值被忽略,不阻断。
func backendUsageError(s *scheduler.Scheduler, filter []string) bool {
	if !s.FilterFullyUnknown(filter) {
		return false
	}
	fmt.Fprintf(os.Stderr, "cccc: unknown --backend value(s): %s (want claude|codebuddy|cursor, or a route name from scheduler.json)\n",
		strings.Join(s.UnknownFilterTokens(filter), ", "))
	return true
}

// cmdRun —— `cccc run <task.md> [--quiet] [--backend a,b]`。
func cmdRun(args []string) int {
	opts, positional, err := parseTaskFlags(args, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "cccc: usage: cccc run <task.md> [--quiet] [--backend a,b]")
		return 2
	}
	// 读任务之前先校验配置与 --backend:配置非法(含 priority 越界)直接报错,
	// 避免拼错路由名落到 blocked,也避免任务读错误掩盖配置错误。
	cfg, cerr := scheduler.LoadConfig(scheduler.ConfigPathFn())
	if cerr != nil {
		fmt.Fprintln(os.Stderr, cerr)
		return 2
	}
	if backendUsageError(scheduler.New(cfg, nil, clockFn()), opts.backends) {
		return 2
	}
	task, err := pool.LoadTask(positional[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return supervise(task, opts, false)
}

// cmdResume —— `cccc resume <task-id> [--wait|--no-wait] [--quiet]`。
func cmdResume(args []string) int {
	opts, positional, err := parseTaskFlags(args, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "cccc: usage: cccc resume <task-id> [--wait|--no-wait] [--quiet]")
		return 2
	}
	id := positional[0]
	store, err := pool.OpenStore(pool.RunDir(id), id, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 6
	}
	st := store.State()
	if st.TaskPath == "" {
		fmt.Fprintf(os.Stderr, "cccc: resume %s: no state found (recovery basis insufficient)\n", id)
		return 6
	}
	task, err := pool.LoadTask(st.TaskPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cccc: resume %s: task file gone: %v\n", id, err)
		return 6
	}
	return supervise(task, opts, true)
}

// cmdWatch —— `cccc watch <task-id> [--follow-output]`。只读:不写状态、不抢锁。
func cmdWatch(args []string) int {
	follow := false
	id := ""
	for _, a := range args {
		switch {
		case a == "--follow-output":
			follow = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "cccc: unknown watch flag %q\n", a)
			return 2
		default:
			if id != "" {
				fmt.Fprintln(os.Stderr, "cccc: usage: cccc watch <task-id> [--follow-output]")
				return 2
			}
			id = a
		}
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, "cccc: usage: cccc watch <task-id> [--follow-output]")
		return 2
	}
	return watchLoop(pool.RunDir(id), follow)
}

// cmdPool —— `cccc pool run <dir> [--pattern '*.task.md'] [--quiet]`。
func cmdPool(args []string) int {
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprintln(os.Stderr, "cccc: usage: cccc pool run <dir> [--pattern '*.task.md'] [--quiet]")
		return 2
	}
	pattern := "*.task.md"
	opts := runOptions{}
	var positional []string
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--quiet":
			opts.quiet = true
		case a == "--pattern":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "cccc: --pattern requires a value")
				return 2
			}
			i++
			pattern = args[i]
		case strings.HasPrefix(a, "--pattern="):
			pattern = strings.TrimPrefix(a, "--pattern=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "cccc: unknown pool flag %q\n", a)
			return 2
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "cccc: usage: cccc pool run <dir> [--pattern '*.task.md'] [--quiet]")
		return 2
	}
	return poolRun(positional[0], pattern, opts)
}

// parseTaskFlags 解析 run/resume 共用旗标。allowWait 区分 resume(--wait/--no-wait)。
func parseTaskFlags(args []string, allowWait bool) (runOptions, []string, error) {
	opts := runOptions{}
	var positional []string
	addBackends := func(v string) {
		for _, b := range strings.Split(v, ",") {
			if b = strings.TrimSpace(b); b != "" {
				opts.backends = append(opts.backends, b)
			}
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--quiet":
			opts.quiet = true
		case a == "--wait" && allowWait:
			opts.wait = true
		case a == "--no-wait" && allowWait:
			opts.noWait = true
		case a == "--backend":
			if i+1 >= len(args) {
				return opts, nil, errors.New("cccc: --backend requires a value (comma-separated)")
			}
			i++
			addBackends(args[i])
		case strings.HasPrefix(a, "--backend="):
			addBackends(strings.TrimPrefix(a, "--backend="))
		case strings.HasPrefix(a, "-"):
			return opts, nil, fmt.Errorf("cccc: unknown flag %q", a)
		default:
			positional = append(positional, a)
		}
	}
	if opts.wait && opts.noWait {
		return opts, nil, errors.New("cccc: --wait and --no-wait are mutually exclusive")
	}
	return opts, positional, nil
}

// poolRun —— 按文件名顺序串行执行;awaiting_review 继续下一个;遇到
// blocked/failed/waiting_quota/recovery_needed 停止并以该码退出。
func poolRun(dir, pattern string, opts runOptions) int {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		fmt.Fprintf(os.Stderr, "cccc: no task files matching %s in %s\n", pattern, dir)
		return 2
	}
	for _, m := range matches {
		task, err := pool.LoadTask(m)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if !opts.quiet {
			fmt.Printf("[pool] task %s (%s)\n", task.ID, m)
		}
		if code := supervise(task, opts, false); code != 0 {
			return code
		}
	}
	return 0
}

// ----- supervisor -----

// supervisor —— 一个任务的执行上下文(持锁期间存在)。
type supervisor struct {
	task         pool.Task
	opts         runOptions
	store        *pool.Store
	events       *pool.EventStore
	sched        *scheduler.Scheduler
	notifyCfg    scheduler.NotifyConfig
	notifyBroken bool // 通知失败后保序暂停,恢复时补发 seq > last_notified_seq
}

// supervise —— run/resume 主流程:持锁 → (恢复) → 选路 → 流式执行 → 分类。
func supervise(task pool.Task, opts runOptions, isResume bool) int {
	dir := pool.RunDir(task.ID)
	store, err := pool.OpenStore(dir, task.ID, task.Path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 6
	}

	lock, tookOver, err := pool.AcquireLock(dir)
	if errors.Is(err, pool.ErrLocked) {
		fmt.Fprintf(os.Stderr, "cccc: task %s: supervisor already running (use watch to follow)\n", task.ID)
		return 6
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 6
	}
	defer lock.Release()

	events, err := pool.OpenEventStore(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 6
	}
	defer events.Close()

	cfg, err := scheduler.LoadConfig(scheduler.ConfigPathFn())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	overlay, err := scheduler.LoadQuotaOverlay(scheduler.QuotaStatePathFn())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	s := &supervisor{
		task:      task,
		opts:      opts,
		store:     store,
		events:    events,
		sched:     scheduler.New(cfg, overlay, clockFn()),
		notifyCfg: cfg.Notify,
	}

	// --backend 全是未知值(既非后端类型也非路由名)→ 用法错误,不写任何状态。
	// 部分命中时忽略未知 token 继续(宽松)。
	if backendUsageError(s.sched, opts.backends) {
		return 2
	}

	// 恢复依据:先补发上一轮未通知的事件(保序,失败即停),再记新事件;
	// 顺序颠倒会让新事件把 last_notified_seq 推过未补发的旧事件。
	if isResume {
		s.resendPending()
	}
	stNow := store.State()
	// 锁接管可能发生在 run 或 resume;两条路径都必须留下崩溃诊断。
	// 否则 run 接管后退出并释放新锁,后续 resume 再也看不到 tookOver。
	if tookOver && !pool.IsTerminal(stNow.State) {
		s.emit(pool.EventInterrupted, "previous supervisor died, taking over")
	}
	if isResume {
		if pool.IsTerminal(stNow.State) {
			// 终态 resume:只补发通知,不产生新事件、不重启
			fmt.Fprintf(os.Stderr, "cccc: task %s already %s\n", task.ID, stNow.State)
			return 0
		}
		// 孤儿 child 防护:supervisor 死了但 child 仍存活时不得再 spawn
		// (同一任务任意时刻只有一个存活 child);由人工结束 child 后再 resume。
		if stNow.State == pool.StateRunning && stNow.PID != 0 &&
			pool.ProcessAliveFn(stNow.PID, stNow.PIDStart) {
			fmt.Fprintf(os.Stderr,
				"cccc: task %s: previous child (pid %d) is still alive; kill it first, then resume\n",
				task.ID, stNow.PID)
			return 6
		}
		s.emit(pool.EventResumed, "")
	}

	st := store.State()

	if !isResume {
		// run:非终态 → 6(提示 resume);终态 → 开新一代(attempt/序号继续)
		if st.State != pool.StatePending && !pool.IsTerminal(st.State) {
			fmt.Fprintf(os.Stderr, "cccc: task %s is %s (non-terminal); use `cccc resume %s`\n",
				task.ID, st.State, task.ID)
			return 6
		}
		s.emit(pool.EventQueued, task.Path)
		if err := store.Transition(pool.StateClaimed, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 6
		}
		s.emit(pool.EventStarted, "")
	} else if st.State == pool.StateWaitingQuota {
		now := s.sched.Clock().Now()
		if now.Before(st.WaitUntil) {
			// 默认(不带旗标)按 --no-wait:不在前台盲睡
			if !opts.wait {
				fmt.Fprintf(os.Stderr, "cccc: task %s waiting for quota until %s\n",
					task.ID, st.WaitUntil.Format(time.RFC3339))
				return 5
			}
			s.sched.Clock().Sleep(st.WaitUntil.Sub(now))
		}
	}

	return s.loop()
}

// loop —— 选路/执行/分类主循环。
//
// Build 失败(CLI 缺失、profile 加载失败等)不算 spawn 尝试:该路线标记为
// 不可用并立即换路;全部候选都 Build 失败 → failed。只有真正 spawn 才计 attempt。
func (s *supervisor) loop() int {
	attempt := s.store.State().Attempt
	route := backend.Route{}
	buildFailed := map[string]bool{}
	for {
		if route.Name == "" {
			cands := s.sched.Candidates(s.opts.backends)
			pick := backend.Route{}
			for _, c := range cands {
				if !buildFailed[c.Name] {
					pick = c
					break
				}
			}
			if pick.Name == "" {
				if len(cands) > 0 {
					// 有候选但全部 Build 失败 → failed(不是额度问题,不等待)
					if err := s.store.Transition(pool.StateFailed, nil); err != nil {
						fmt.Fprintln(os.Stderr, err)
						return 6
					}
					s.emit(pool.EventFailed, "all candidate routes failed to build")
					return 4
				}
				return s.noCandidate()
			}
			route = pick
			s.emit(pool.EventRouteSelected, route.Name)
		}

		// Build 在 spawn 之前;失败换路不计尝试
		b, err := backend.Factory(route.Backend)
		var cmd backend.Command
		if err == nil {
			cmd, err = b.Build(backend.Request{
				TaskID:  s.task.ID,
				Prompt:  s.task.Prompt,
				WorkDir: s.task.WorkDir,
				Route:   route,
			})
		}
		if err != nil {
			buildFailed[route.Name] = true
			s.emit(pool.EventRetry, fmt.Sprintf("route %s unavailable (build failed: %v), switching", route.Name, err))
			route = backend.Route{}
			continue
		}

		attempt++
		err = s.store.Transition(pool.StateRunning, func(st *pool.State) {
			st.Attempt = attempt
			st.Route = route.Name
			st.HeartbeatAt = s.sched.Clock().Now()
		})
		if err != nil {
			// waiting_quota → running 之外的非法起点(如终态)→ 恢复依据不足
			fmt.Fprintln(os.Stderr, err)
			return 6
		}

		outcome := s.execute(route, attempt, cmd)
		kind := b.Classify(outcome)

		if kind == backend.Success {
			if err := s.store.Transition(pool.StateAwaitingReview, nil); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 6
			}
			s.emit(pool.EventAwaitingReview, route.Name)
			return 0
		}

		d := s.sched.DecideFailure(kind, route, attempt, s.opts.backends)
		switch d.Action {
		case scheduler.ActionRetry:
			s.emit(pool.EventRetry, fmt.Sprintf("%s: attempt %d failed (%s), retry in %s",
				route.Name, attempt, kind, d.Backoff))
			s.sched.Clock().Sleep(d.Backoff)
		case scheduler.ActionSwitch:
			s.emit(pool.EventQuotaExcluded, d.Detail)
			route = d.Next
			s.emit(pool.EventRouteSelected, route.Name)
		case scheduler.ActionWaitingQuota:
			if err := s.store.Transition(pool.StateWaitingQuota, func(st *pool.State) {
				st.WaitUntil = d.WaitUntil
			}); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 6
			}
			s.emit(pool.EventWaitingQuota, d.Detail)
			return 5
		case scheduler.ActionBlocked:
			if err := s.store.Transition(pool.StateBlocked, nil); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 6
			}
			s.emit(pool.EventBlocked, d.Detail)
			return 3
		default: // ActionFailed
			if err := s.store.Transition(pool.StateFailed, nil); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 6
			}
			s.emit(pool.EventFailed, fmt.Sprintf("%s: %s", route.Name, d.Detail))
			return 4
		}
	}
}

// noCandidate —— 首轮选路即无候选:waiting_quota(有刷新点)或 blocked。
func (s *supervisor) noCandidate() int {
	if waitUntil, ok := s.sched.WaitingPoint(s.opts.backends); ok {
		if err := s.store.Transition(pool.StateWaitingQuota, func(st *pool.State) {
			st.WaitUntil = waitUntil
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 6
		}
		s.emit(pool.EventWaitingQuota, "no candidates, earliest reset "+waitUntil.Format(time.RFC3339))
		return 5
	}
	if err := s.store.Transition(pool.StateBlocked, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 6
	}
	s.emit(pool.EventBlocked, "no candidates and no reset time known")
	return 3
}

// execute —— 流式执行一次已 Build 的尝试,返回分类用 Outcome。
// 原始 stdout/stderr 实时写 attempt-N 日志;非 quiet 时终端同时显示
// 解析后的人读进度(assistant 文本增量)。child PID + 启动时间经 OnStart
// 记入 state(孤儿 child 防护的真值)。
func (s *supervisor) execute(route backend.Route, attempt int, cmd backend.Command) backend.Outcome {
	if cmd.Cleanup != nil {
		defer cmd.Cleanup()
	}
	cmd.Spec.OnStart = func(pid uint32) {
		start, serr := syswin.ProcessStartTime(pid)
		_ = s.store.Update(func(st *pool.State) {
			st.PID = pid
			if serr == nil {
				st.PIDStart = start
			}
		})
	}

	stdoutPath := filepath.Join(s.store.Dir(), fmt.Sprintf("attempt-%d.stdout.log", attempt))
	stderrPath := filepath.Join(s.store.Dir(), fmt.Sprintf("attempt-%d.stderr.log", attempt))
	outF, err := os.Create(stdoutPath)
	if err != nil {
		return backend.Outcome{ExitCode: 1, IsError: true, ResultText: "create attempt log: " + err.Error()}
	}
	defer outF.Close()
	errF, err := os.Create(stderrPath)
	if err != nil {
		return backend.Outcome{ExitCode: 1, IsError: true, ResultText: "create attempt log: " + err.Error()}
	}
	defer errF.Close()

	var outW io.Writer = outF
	var disp *streamDisplay
	if !s.opts.quiet {
		disp = newStreamDisplay(os.Stdout, cmd.TextMode)
		outW = io.MultiWriter(outF, disp)
	}

	// 心跳:运行期每 30s 更新 heartbeat_at(诊断用途;真值仍是 PID + 启动时间)
	stopBeat := make(chan struct{})
	defer close(stopBeat)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				_ = s.store.Update(func(st *pool.State) {
					st.HeartbeatAt = s.sched.Clock().Now()
				})
			case <-stopBeat:
				return
			}
		}
	}()

	code, serr := runner.SpawnStream(cmd.Spec, outW, errF)
	if disp != nil {
		disp.Finish()
	}
	if serr != nil {
		return backend.Outcome{ExitCode: code, IsError: true, ResultText: serr.Error()}
	}
	stream, _ := os.ReadFile(stdoutPath)
	return backend.OutcomeFromStream(code, stream, tailFile(stderrPath, 4096))
}

// emit —— 追加事件(先落盘)+ 打 [event] 行 + 可选通知。
// 通知失败:只记 stderr,保序暂停(notifyBroken),last_notified_seq 不前移。
func (s *supervisor) emit(typ, detail string) {
	ev, err := s.events.Append(s.task.ID, typ, detail)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[event] append failed:", err)
		return
	}
	_ = s.store.Update(func(st *pool.State) { st.LastSeq = ev.Seq })

	data, _ := json.Marshal(ev)
	fmt.Printf("[event] %s\n", data)

	if !s.notifyCfg.Enabled || len(s.notifyCfg.Argv) == 0 || s.notifyBroken {
		return
	}
	if err := notifyFn(s.notifyCfg.Argv, ev); err != nil {
		fmt.Fprintln(os.Stderr, "[notify] failed (will resend on resume):", err)
		s.notifyBroken = true
		return
	}
	_ = s.store.Update(func(st *pool.State) { st.LastNotifiedSeq = ev.Seq })
}

// resendPending —— 恢复时补发 seq > last_notified_seq 的事件(有序,失败即停)。
func (s *supervisor) resendPending() {
	if !s.notifyCfg.Enabled || len(s.notifyCfg.Argv) == 0 {
		return
	}
	pending, err := s.events.Since(s.store.State().LastNotifiedSeq)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[notify] resend read failed:", err)
		return
	}
	for _, ev := range pending {
		if err := notifyFn(s.notifyCfg.Argv, ev); err != nil {
			fmt.Fprintln(os.Stderr, "[notify] resend failed:", err)
			s.notifyBroken = true
			return
		}
		_ = s.store.Update(func(st *pool.State) { st.LastNotifiedSeq = ev.Seq })
	}
}

// watchLoop —— 只读跟随 events.jsonl,逐行打印,直到终态或 waiting_quota。
// --follow-output 追加 tail 当前 attempt 的 stdout 日志。
func watchLoop(dir string, followOutput bool) int {
	eventsPath := filepath.Join(dir, "events.jsonl")
	printed := uint64(0)
	var logOffset int64
	for {
		events, err := pool.ReadEvents(eventsPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 6
		}
		done := false
		for _, ev := range events {
			if ev.Seq <= printed {
				continue
			}
			data, _ := json.Marshal(ev)
			fmt.Printf("[event] %s\n", data)
			printed = ev.Seq
			switch ev.Type {
			case pool.EventAwaitingReview, pool.EventBlocked, pool.EventFailed, pool.EventWaitingQuota:
				done = true
			}
		}
		if followOutput {
			logOffset = tailAttemptLog(dir, logOffset)
		}
		if done {
			return 0
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// tailAttemptLog —— 打印 state.json 里当前 attempt 日志的增量,返回新偏移。
func tailAttemptLog(dir string, offset int64) int64 {
	store, err := pool.OpenStore(dir, "", "")
	if err != nil {
		return offset
	}
	attempt := store.State().Attempt
	if attempt == 0 {
		return offset
	}
	path := filepath.Join(dir, fmt.Sprintf("attempt-%d.stdout.log", attempt))
	f, err := os.Open(path)
	if err != nil {
		return offset
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return offset
	}
	n, _ := io.Copy(os.Stdout, f)
	return offset + n
}

// tailFile —— 读文件最后 n 字节(stderr 尾部用)。
func tailFile(path string, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	if st.Size() > n {
		if _, err := f.Seek(-n, io.SeekEnd); err != nil {
			return nil
		}
	}
	data, _ := io.ReadAll(f)
	return data
}

// streamDisplay —— 人读进度:逐行解析 stream-json,把 assistant 文本写到终端;
// 原始字节同时进 attempt 日志(由 MultiWriter 保证)。
//
// 文本语义按后端区分(backend.AssistantTextMode):
//   - AssistantTextWhole(claude / codebuddy):每条事件是一条完整独立的消息,
//     原样打印,跨事件不去重(两条同文消息是两次真实输出)。
//   - AssistantTextIncremental(cursor --stream-partial-output):事件可能是
//     分片,也可能是整条消息的累计快照;累计快照按前缀去重,分片原样拼接
//     (不逐词加换行,模型给的换行原样保留)。
type streamDisplay struct {
	w    io.Writer
	mode backend.AssistantTextMode
	buf  []byte
	// lastNL —— 上一次写入是否以换行结尾(Finish 补尾换行用)。
	lastNL bool
	// 增量模式状态(AssistantTextIncremental):
	//   acc    —— 当前消息已打印的累计文本
	//   closed —— 当前消息已收到累计快照(整条消息全文),下一条事件属于新消息
	acc    string
	closed bool
}

func newStreamDisplay(w io.Writer, mode backend.AssistantTextMode) *streamDisplay {
	// lastNL 初值 true:什么都没写时 Finish 不补换行。
	return &streamDisplay{w: w, mode: mode, lastNL: true}
}

func (d *streamDisplay) Write(p []byte) (int, error) {
	d.buf = append(d.buf, p...)
	for {
		i := bytes.IndexByte(d.buf, '\n')
		if i < 0 {
			break
		}
		line := d.buf[:i]
		d.buf = d.buf[i+1:]
		d.showLine(line)
	}
	return len(p), nil
}

func (d *streamDisplay) showLine(line []byte) {
	var ev struct {
		Type        string `json:"type"`
		ModelCallID string `json:"model_call_id"`
		TimestampMS *int64 `json:"timestamp_ms"`
		Message     struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &ev); err != nil {
		return
	}
	if ev.Type != "assistant" {
		return
	}
	for _, c := range ev.Message.Content {
		if c.Type != "text" || c.Text == "" {
			continue
		}
		if d.mode == backend.AssistantTextIncremental {
			// Cursor 实测:分片有 timestamp_ms 且无 model_call_id；中间快照有
			// model_call_id，最终快照无 timestamp_ms。
			d.showIncremental(c.Text, ev.ModelCallID != "" || ev.TimestampMS == nil)
			continue
		}
		// 整条消息模式:一条事件 = 一条完整独立消息,原样打印一行。
		d.write(c.Text + "\n")
	}
}

// showIncremental —— 增量语义(cursor --stream-partial-output):
// 同一条消息的事件序列是「若干分片 + 末尾一条累计快照(整条消息全文)」。
// 分片与快照由事件元数据区分,不能靠文本前缀猜测:合法分片可能重复或以前文开头。
//
//   - 分片原样追加;快照之后的第一条分片属于下一条消息,累计基线重置。
//   - 累计快照以已打印文本为前缀时只打印新增部分;完全重复则不打印。
//   - 快照与前缀不符时按新消息完整打印,避免静默丢文本。
func (d *streamDisplay) showIncremental(text string, snapshot bool) {
	if !snapshot {
		if d.closed {
			d.acc = ""
			d.closed = false
		}
		d.write(text)
		d.acc += text
		return
	}

	switch {
	case d.acc == "":
		d.write(text)
	case strings.HasPrefix(text, d.acc):
		d.write(text[len(d.acc):])
	default:
		d.write(text)
	}
	d.acc = text
	d.closed = true
	// 一条消息以累计快照收尾;模型未给尾换行时补上消息分隔。
	if !d.lastNL {
		d.write("\n")
	}
}

// write —— 写人读输出并记录是否以换行结尾。
func (d *streamDisplay) write(s string) {
	if s == "" {
		return
	}
	io.WriteString(d.w, s)
	d.lastNL = strings.HasSuffix(s, "\n")
}

// Finish —— 流结束:先处理尾部合法但未换行的 JSON 事件;最后一条人读消息
// 没有换行时补一个(避免终端提示符粘在模型输出后面)。不完整 JSON 仍由 showLine 忽略。
func (d *streamDisplay) Finish() {
	if len(d.buf) > 0 {
		line := d.buf
		d.buf = nil
		d.showLine(line)
	}
	if !d.lastNL {
		d.write("\n")
	}
}
