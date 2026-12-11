package runner_test

// exec_test.go —— assembleArgs / strippedAnthropicEnv 表驱动测试。
// 满足 docs/go架构规范.md §6(runner 包 exec.go 的纯函数抽出来测;不真实 spawn)。
// 同时覆盖机器托管 profile 解析(HasHeadlessClaudeFlags/ResolveMachineManagedProfile,
// 自 cli.go 移入 runner —— 计划 §5 三选一优先级 1,被测符号随测试包走)。

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"ccc/src/base"
	"ccc/src/runner"
)

// TestSpawnInteractiveExitCode —— spawnInteractive 必须把子进程退出码包装成
// *base.ExitCodeErr 返回(交给 base.RunOrExit 透传),而不是自己 os.Exit —— 后者会跳过调用方
// defer,把 %TEMP% 里的明文 settings 留在盘上。
// 用 cmd.exe 的 `exit /b <n>` 造确定退出码(Windows-only)。
func TestSpawnInheritExitCode(t *testing.T) {
	if !base.IsWindows() {
		t.Skip("cmd.exe /c exit /b is Windows-only")
	}
	cases := []struct {
		name     string
		code     string
		wantNil  bool
		wantCode int
	}{
		{name: "zero exit returns nil", code: "0", wantNil: true},
		{name: "exit 7 propagates code 7", code: "7", wantCode: 7},
		{name: "exit 4 propagates code 4", code: "4", wantCode: 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := runner.SpawnInherit("cmd.exe", nil, []string{"/c", "exit", "/b", c.code}, nil)
			if c.wantNil {
				if err != nil {
					t.Fatalf("exit %s: got err %v; want nil", c.code, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("exit %s: got nil; want *base.ExitCodeErr{%d}", c.code, c.wantCode)
			}
			var ec *base.ExitCodeErr
			if !errors.As(err, &ec) {
				t.Fatalf("exit %s: err type = %T (%v); want *base.ExitCodeErr", c.code, err, err)
			}
			if ec.Code != c.wantCode {
				t.Errorf("exit %s: Code = %d; want %d", c.code, ec.Code, c.wantCode)
			}
		})
	}
}

func TestAssembleArgs(t *testing.T) {
	tests := []struct {
		name string
		opts runner.ExecOptions
		want []string
	}{
		{
			name: "settings_only",
			opts: runner.ExecOptions{SettingsPath: "C:/x/p.json"},
			want: []string{"--settings", "C:/x/p.json"},
		},
		{
			name: "settings_plus_user",
			opts: runner.ExecOptions{
				SettingsPath: "C:/x/p.json",
				UserArgs:     []string{"--max-turns", "5"},
			},
			want: []string{"--settings", "C:/x/p.json", "--max-turns", "5"},
		},
		{
			name: "headless_stream_json",
			opts: runner.ExecOptions{
				SettingsPath: "p.json",
				Headless:     true,
				UserArgs:     []string{"-p", "task"},
			},
			want: []string{"--settings", "p.json", "--output-format", "stream-json", "--verbose", "-p", "task"},
		},
		{
			name: "settings_file_path_only",
			opts: runner.ExecOptions{SettingsPath: `C:/tmp/cccc-settings-1.json`},
			want: []string{"--settings", `C:/tmp/cccc-settings-1.json`},
		},
		{
			name: "no_settings",
			opts: runner.ExecOptions{UserArgs: []string{"--help"}},
			want: []string{"--help"},
		},
		{
			// effort 归 settings 模板管;用户自带的 --effort 作为透传参数原样追加。
			name: "user_effort_passes_through",
			opts: runner.ExecOptions{
				SettingsPath: "C:/x/p.json",
				UserArgs:     []string{"--effort", "low"},
			},
			want: []string{"--settings", "C:/x/p.json", "--effort", "low"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := runner.AssembleArgs(tc.opts)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("runner.AssembleArgs(%+v)\n got=%v\nwant=%v", tc.opts, got, tc.want)
			}
		})
	}
}

func TestHasHeadlessClaudeFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"paperclip_spawn", []string{"--print", "--output-format", "stream-json", "--verbose"}, true},
		{"output_format_eq", []string{"--output-format=stream-json"}, true},
		{"print_only", []string{"--print", "-p", "task"}, true},
		{"interactive_none", nil, false},
		{"interactive_other_flags", []string{"--model", "x", "--add-dir", "/repo"}, false},
		{"similar_but_not_headless", []string{"--output-formats"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := runner.HasHeadlessClaudeFlags(tc.args); got != tc.want {
				t.Fatalf("runner.HasHeadlessClaudeFlags(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestResolveMachineManagedProfile(t *testing.T) {
	headless := []string{"--print", "--output-format", "stream-json", "--verbose"}
	prevProfile := os.Getenv("CCC_PROFILE")
	t.Cleanup(func() {
		os.Setenv("CCC_PROFILE", prevProfile)
	})
	os.Unsetenv("CCC_PROFILE")

	// No env, trailing token is a flag → no profile (avoids mistaking
	// "stream-json" the value of --output-format for a profile name).
	if name, out := runner.ResolveMachineManagedProfile(headless); name != "" || out != nil {
		t.Fatalf("expected empty when env unset and tail is a flag, got (%q,%v)", name, out)
	}
	// Same, without the trailing --verbose flag: "stream-json" is --output-format's
	// value, not a profile name.
	noTrailer := []string{"--print", "--output-format", "stream-json"}
	if name, out := runner.ResolveMachineManagedProfile(noTrailer); name != "" || out != nil {
		t.Fatalf("flag value must not be treated as profile, got (%q,%v)", name, out)
	}
	// First arg not a flag → not a machine-managed call.
	if name, out := runner.ResolveMachineManagedProfile(append([]string{"minimax"}, headless...)); name != "" || out != nil {
		t.Fatalf("positional first arg must not trigger fallback, got (%q,%v)", name, out)
	}
	// Non-flag token at end is the profile, must be stripped from the returned args.
	os.Unsetenv("CCC_PROFILE")
	withProfile := append(append([]string{}, headless...), "minimax")
	name, out := runner.ResolveMachineManagedProfile(withProfile)
	if name != "minimax" {
		t.Fatalf("rest-token fallback name=%q", name)
	}
	wantOut := append([]string{"minimax"}, headless...) // profile prepended, trailing token removed
	if !reflect.DeepEqual(out, wantOut) {
		t.Fatalf("rest-token fallback out=%v want=%v", out, wantOut)
	}
	// CCC_PROFILE env wins, no stripping.
	os.Setenv("CCC_PROFILE", "minimax")
	name, out = runner.ResolveMachineManagedProfile(headless)
	if name != "minimax" || !reflect.DeepEqual(out, append([]string{"minimax"}, headless...)) {
		t.Fatalf("CCC_PROFILE fallback out=%v", out)
	}
	// Explicit argv tail is used when CCC_PROFILE is unset.
	os.Unsetenv("CCC_PROFILE")
	withTail := append(append([]string{}, headless...), "deepseek_flash")
	name, out = runner.ResolveMachineManagedProfile(withTail)
	if name != "deepseek_flash" {
		t.Fatalf("tail profile, got %q", name)
	}
	if !reflect.DeepEqual(out, append([]string{"deepseek_flash"}, headless...)) {
		t.Fatalf("tail out=%v", out)
	}
	// CCC_PROFILE wins over tail.
	os.Setenv("CCC_PROFILE", "minimax")
	name, out = runner.ResolveMachineManagedProfile(withTail)
	if name != "minimax" {
		t.Fatalf("CCC_PROFILE must beat tail, got %q", name)
	}
}

func TestStrippedAnthropicEnv(t *testing.T) {
	// 构造一个 env 列表，覆盖各种 ANTHROPIC_* 前缀 + 杂项。
	in := []string{
		"PATH=/usr/bin",
		"ANTHROPIC_BASE_URL=https://evil.example",
		"ANTHROPIC_AUTH_TOKEN=stolen",
		"ANTHROPIC_API_KEY=sk-leak",
		"ANTHROPIC_MODEL=MiniMax-M3",
		"CLAUDECODE=1",
		"CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST=1",
		"HOME=/home/user",
		"USERPROFILE=C:\\Users\\yg",
		"ANTHROPIC_LOG=debug",
		"=orphan_no_key",
	}
	got := runner.StrippedAnthropicEnvFrom(in)
	want := []string{
		"PATH=/usr/bin",
		"HOME=/home/user",
		"USERPROFILE=C:\\Users\\yg",
		"=orphan_no_key",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("strippedAnthropicEnv\ngot =%v\nwant=%v", got, want)
	}
	// 关键不变量:返回切片中任何元素都不是 ANTHROPIC_ 开头。
	for _, kv := range got {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			continue
		}
		if strings.HasPrefix(kv[:eq], "ANTHROPIC_") {
			t.Fatalf("found leaked ANTHROPIC_ key: %q", kv)
		}
	}
}

// ----- T1: findClaude 解析白名单(表格.md #1) -----

// TestIsRelativeRef —— 相对路径形态识别(不看文件系统,纯字符串)。
func TestIsRelativeRef(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"claude", false},
		{"./claude.exe", true},
		{".\\claude.exe", true},
		{"../evil/claude", true},
		{"..\\evil\\claude", true},
		{"..", true},
		{"...", false},     // "..." 是普通文件名
		{".hidden", false}, // ".hidden" 是普通文件名(以 . 开头但不是 ./)
		{"/abs/claude", false},
		{`C:\abs\claude`, false},
	}
	for _, c := range cases {
		if got := runner.IsRelativeRef(c.in); got != c.want {
			t.Errorf("runner.IsRelativeRef(%q) = %v; want %v", c.in, got, c.want)
		}
	}
}

// TestPathHasPrefix —— 大小写/分隔符处理(Windows 不敏感,Unix 严格)。
func TestPathHasPrefix(t *testing.T) {
	if base.IsWindows() {
		if !runner.PathHasPrefix(`C:\Program Files\nodejs\claude.cmd`, `C:\Program Files\nodejs`) {
			t.Error("windows: same-case prefix should match")
		}
		if !runner.PathHasPrefix(`c:\program files\nodejs\claude.cmd`, `C:\Program Files\nodejs`) {
			t.Error("windows: case-insensitive prefix should match")
		}
		if runner.PathHasPrefix(`C:\evil\claude.cmd`, `C:\Program Files\nodejs`) {
			t.Error("windows: different parent should NOT match")
		}
		// 分隔符形态不一致(正斜杠 vs 反斜杠)仍应判定为同一目录:
		// CCC_CLAUDE / 白名单目录都可能是另一种形态,不能因此误拒。
		if !runner.PathHasPrefix(`D:/tmp/cccc/bin/fake-claude.exe`, `D:\tmp\cccc\bin`) {
			t.Error("windows: forward-slash resolved under backslash dir should match")
		}
		if !runner.PathHasPrefix(`D:\tmp\cccc\bin\fake-claude.exe`, `D:/tmp/cccc/bin`) {
			t.Error("windows: backslash resolved under forward-slash dir should match")
		}
		if runner.PathHasPrefix(`D:/tmp/cccc/bin-backup/fake-claude.exe`, `D:\tmp\cccc\bin`) {
			t.Error("windows: sibling dir with same prefix should NOT match")
		}
	} else {
		if !runner.PathHasPrefix("/usr/local/bin/claude", "/usr/local/bin") {
			t.Error("unix: same-case prefix should match")
		}
		if runner.PathHasPrefix("/USR/LOCAL/BIN/claude", "/usr/local/bin") {
			t.Error("unix: case-sensitive should NOT match different case")
		}
	}
}

// TestValidateClaudeResolve —— 表驱动覆盖 T1 验收的 5 类用例:
//  1. 白名单内 .exe 通过
//  2. 白名单外绝对路径拒绝(error 含路径 + 放行目录列表)
//  3. 裸名解析到白名单外拒绝
//  4. 相对路径拒绝(.\\foo / ..\\foo)
//  5. 拒绝消息含违规路径原文与放行目录列表
//
// 通过 stub runner.ClaudeAllowDirsFn 把白名单收敛到两个可控目录,
// 不依赖测试机的 USERPROFILE/ProgramFiles 等真实环境。
func TestValidateClaudeResolve(t *testing.T) {
	whitelist := []string{
		`C:\safe\bin`,
		`C:\Program Files\nodejs`,
	}
	stub := func() []string { return whitelist }
	t.Cleanup(runner.RestoreClaudeAllowDirsFn)
	runner.ClaudeAllowDirsFn = stub

	cases := []struct {
		name       string
		rawName    string
		resolved   string
		wantErrSub string // 子串;空 = 期望通过
	}{
		// 1) 白名单内 .exe 通过
		{
			name:     "absolute inside whitelist C:\\safe\\bin",
			rawName:  `C:\safe\bin\claude.exe`,
			resolved: `C:\safe\bin\claude.exe`,
		},
		{
			name:     "absolute inside whitelist Program Files\\nodejs",
			rawName:  `C:\Program Files\nodejs\claude.cmd`,
			resolved: `C:\Program Files\nodejs\claude.cmd`,
		},
		{
			name:     "bare name resolved into whitelist",
			rawName:  "claude",
			resolved: `C:\safe\bin\claude.exe`,
		},
		{
			name:     "subdir of whitelist",
			rawName:  `C:\safe\bin\sub\claude.exe`,
			resolved: `C:\safe\bin\sub\claude.exe`,
		},

		// 2) 白名单外绝对路径拒绝
		{
			name:       "absolute outside whitelist",
			rawName:    `C:\Users\victim\Downloads\evil-claude.exe`,
			resolved:   `C:\Users\victim\Downloads\evil-claude.exe`,
			wantErrSub: `C:\Users\victim\Downloads\evil-claude.exe`,
		},
		{
			name:       "absolute just outside (different parent)",
			rawName:    `C:\safe\evil\claude.exe`,
			resolved:   `C:\safe\evil\claude.exe`,
			wantErrSub: "not in allowlist",
		},

		// 3) 裸名解析到白名单外拒绝
		{
			name:       "bare name resolved outside whitelist",
			rawName:    "claude",
			resolved:   `C:\Users\victim\AppData\Local\Microsoft\WindowsApps\claude.exe`,
			wantErrSub: `C:\Users\victim\AppData\Local\Microsoft\WindowsApps\claude.exe`,
		},

		// 4) 相对路径拒绝
		{
			name:       "relative .\\evil\\claude",
			rawName:    `.\\evil\\claude.exe`,
			resolved:   `.\\evil\\claude.exe`,
			wantErrSub: "relative path",
		},
		{
			name:       "relative ./claude",
			rawName:    "./claude",
			resolved:   "./claude",
			wantErrSub: "relative path",
		},
		{
			name:       "relative ../claude",
			rawName:    "../claude.exe",
			resolved:   "../claude.exe",
			wantErrSub: "relative path",
		},
		{
			name:       "relative .. only",
			rawName:    "..",
			resolved:   "..",
			wantErrSub: "relative path",
		},

		// 边界:非绝对 resolved 也拒(防止 LookPath 漏解析的边角)
		{
			name:       "non-absolute resolved rejected",
			rawName:    "claude",
			resolved:   "claude", // 与 rawName 同,非绝对
			wantErrSub: "not absolute",
		},
		{
			name:       "empty resolved rejected",
			rawName:    "claude",
			resolved:   "",
			wantErrSub: "empty resolved",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := runner.ValidateClaudeResolve(c.rawName, c.resolved)
			if c.wantErrSub == "" {
				if err != nil {
					t.Fatalf("want pass, got error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want error containing %q, got nil", c.wantErrSub)
			}
			if !strings.Contains(err.Error(), c.wantErrSub) {
				t.Fatalf("error %q does not contain %q", err.Error(), c.wantErrSub)
			}
			// 5) 拒绝消息必须含放行目录列表(只对"不在白名单"类错误检查)
			if strings.Contains(c.wantErrSub, "not in allowlist") {
				for _, d := range whitelist {
					if !strings.Contains(err.Error(), d) {
						t.Errorf("error %q missing allowed dir %q", err.Error(), d)
					}
				}
			}
		})
	}
}

// TestParseStreamJSONUsage —— usage 采集的三条路径:
//  1. result 事件自带 usage → 直接采用(整轮聚合口径);
//  2. result 缺 usage → 回退累加 assistant 消息的 usage;
//  3. 完全没有 usage → Known=false(调用方跳过 token 字段)。
//
// 顺带锁定:modelID 取首个 assistant 的 message.model、duration_ms 取 result。
func TestParseStreamJSONUsage(t *testing.T) {
	// 1) result 自带 usage(优先口径)
	in := []string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"model":"vendor/Model-A","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","message":{"model":"vendor/Model-B","usage":{"input_tokens":20,"output_tokens":8}}}`,
		`{"type":"result","subtype":"success","result":"done","duration_ms":4321,` +
			`"usage":{"input_tokens":100,"output_tokens":50,"cache_creation_input_tokens":7,"cache_read_input_tokens":3}}`,
	}
	text, usage := runner.ParseStreamJSON([]byte(strings.Join(in, "\n")))
	if !usage.Known {
		t.Fatal("Known = false; want true (result 自带 usage)")
	}
	if usage.InputTokens != 100 || usage.OutputTokens != 50 ||
		usage.CacheCreationTokens != 7 || usage.CacheReadTokens != 3 {
		t.Errorf("usage = %+v; want result 事件的原始值(不与 assistant 累加混合)", usage)
	}
	if usage.TotalTokens != 160 {
		t.Errorf("TotalTokens = %d; want 160 (100+50+7+3)", usage.TotalTokens)
	}
	if usage.DurationMs != 4321 {
		t.Errorf("DurationMs = %d; want 4321", usage.DurationMs)
	}
	if usage.ModelID != "vendor/Model-A" {
		t.Errorf("ModelID = %q; want 首个 assistant 的 model", usage.ModelID)
	}
	if !strings.Contains(text.String(), "hi") {
		t.Errorf("text = %q; want contains \"hi\"", text.String())
	}

	// 2) result 缺 usage → assistant 累加回退
	in = []string{
		`{"type":"assistant","message":{"model":"vendor/Model-A","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":2}}}`,
		`{"type":"assistant","message":{"usage":{"input_tokens":30,"output_tokens":8,"cache_creation_input_tokens":4}}}`,
		`{"type":"result","subtype":"success","result":"done","duration_ms":111}`,
	}
	_, usage = runner.ParseStreamJSON([]byte(strings.Join(in, "\n")))
	if !usage.Known {
		t.Fatal("Known = false; want true (assistant 累加回退)")
	}
	if usage.InputTokens != 40 || usage.OutputTokens != 13 ||
		usage.CacheReadTokens != 2 || usage.CacheCreationTokens != 4 {
		t.Errorf("fallback usage = %+v; want assistant 累加值", usage)
	}
	if usage.TotalTokens != 59 {
		t.Errorf("TotalTokens = %d; want 59 (40+13+2+4)", usage.TotalTokens)
	}
	if usage.DurationMs != 111 {
		t.Errorf("DurationMs = %d; want 111", usage.DurationMs)
	}

	// 3) 完全没有 usage → Known=false
	in = []string{`{"type":"result","subtype":"error_max_turns","result":""}`}
	_, usage = runner.ParseStreamJSON([]byte(strings.Join(in, "\n")))
	if usage.Known {
		t.Error("Known = true; want false (无 usage)")
	}
	if usage.TotalTokens != 0 || usage.ModelID != "" {
		t.Errorf("usage = %+v; want 零值", usage)
	}

	// 4) 不可解析行 / 空行不致命
	_, usage = runner.ParseStreamJSON([]byte("not-json\n\n"))
	if usage.Known {
		t.Error("garbage input: Known = true; want false")
	}
}
