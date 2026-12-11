package runner

// exec.go —— 唯一允许 import os/exec 的文件。
// 职责:查找 claude、剥离 ANTHROPIC_*、spawn、stdio 接线、解析 stream-json。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"ccc/src/base"
)

// ExecOptions 描述一次 claude 调用的全部参数组装上下文。
// 抽出来便于纯函数测试(go架构规范 §6)。
type ExecOptions struct {
	SettingsPath string   // --settings 的文件路径(生产路径:临时文件,argv 里只有路径)
	Headless     bool     // true → 加 stream-json、解析 text
	UserArgs     []string // 用户透传参数,原样追加(自带 --effort 也走这里)
}

// ExecResult 描述一次 headless 调用的产出。
type ExecResult struct {
	ExitCode int
	Text     string    // 拼好的纯文本回复
	Usage    UsageInfo // token 消耗统计(调用统计日志用,见 usagelog.go)
}

// UsageInfo —— 一次 headless 调用的 token 消耗统计。
//
// 取值口径:优先取 stream-json **result 事件**的 usage(一次调用的最终总量,
// claude 已按整轮聚合);result 缺 usage 时回退累加各 assistant 消息的
// message.usage。
type UsageInfo struct {
	Known               bool // 是否采到 usage(不可解析流 → false,调用方跳过日志的 token 字段)
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	TotalTokens         int // 四项之和
	DurationMs          int64
	ModelID             string // 首个 assistant 消息的 message.model;result 事件无此字段
}

// usageCounts —— stream-json 里 usage 对象的最小字段集。
type usageCounts struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

// total 四项之和(cache 也是真实计费/计量的 token,计入总量)。
func (u usageCounts) total() int {
	return u.InputTokens + u.OutputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}

// AssembleArgs 是"参数组装"的纯函数,不发起 spawn。
// 任何修改 spawn 参数都先动这里 + 写表驱动测试。
//
// 约定:
//   - 调用方决定是否传 -p <prompt>(放 UserArgs 最前)。
//   - 本函数只负责"claude 启动旗标 + settings + stream-json + 透传"。
//   - 旗标顺序与 headless-executor.ts 保持一致,便于交叉核对。
//   - effort 档位归 settings.json 模板管(settings.template.json 的顶层
//     "effort" 键),cccc 不再拼 --effort;用户命令行自带的 --effort 在
//     UserArgs 里原样透传。
//
// settings 一律传文件路径:argv 里不出现明文 token —— 内联 JSON 会把整份
// settings(含 ANTHROPIC_AUTH_TOKEN)塞进进程命令行,任何能读进程列表 / WMI
// 的人都能看到。临时文件在 PrepareSettingsArg 里创建,子进程退出后删除。
func AssembleArgs(opts ExecOptions) []string {
	var args []string
	if opts.SettingsPath != "" {
		args = append(args, "--settings", opts.SettingsPath)
	}
	if opts.Headless {
		args = append(args, "--output-format", "stream-json", "--verbose")
	}
	args = append(args, opts.UserArgs...)
	return args
}

// FindClaude 解析 claude 命令;Windows 上 .cmd/.bat 走 cmd.exe 包裹,.ps1 走 powershell -File。
// 直接 .exe / 无后缀直接 exec。
//
// 返回三个值:
//   - resolve:用于 exec.Command 的可执行文件路径(Windows 上是 cmd.exe / powershell.exe)
//   - prefix: 用于 spawn 的前缀参数(.cmd → ["cmd.exe","/c",claude];.ps1 → powershell 参数)
//   - 直接 exe 时 prefix 为空
//
// 查找失败返回 error,不会 fallback 到 PATH(避免歧义)。
//
// 表格.md #1 / T1 —— FindClaude 解析白名单校验(走 ValidateClaudeResolve)。
// 拒绝条件:相对路径(./ ../ .\ ..\)直接拒;LookPath 解析出的绝对路径必须落在
// ClaudeAllowDirsFn() 列出的目录之一内,否则拒并把违规路径 + 放行目录写入 stderr。
func FindClaude() (resolve string, prefix []string, err error) {
	name := os.Getenv("CCC_CLAUDE")
	if name == "" {
		name = "claude"
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return "", nil, fmt.Errorf("claude CLI not found in PATH (looked up %q). "+
			"Install: https://docs.claude.com/en/docs/claude-code/installation", name)
	}
	if vErr := ValidateClaudeResolve(name, resolved); vErr != nil {
		return "", nil, vErr
	}
	if base.IsWindows() {
		lower := strings.ToLower(resolved)
		switch {
		case strings.HasSuffix(lower, ".ps1"):
			ps, perr := exec.LookPath("powershell.exe")
			if perr != nil {
				return "", nil, errors.New("powershell.exe not found (required for .ps1 claude wrapper)")
			}
			return ps, []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", resolved}, nil
		case strings.HasSuffix(lower, ".cmd"), strings.HasSuffix(lower, ".bat"):
			cmd, perr := exec.LookPath("cmd.exe")
			if perr != nil {
				return "", nil, errors.New("cmd.exe not found (required for .cmd/.bat claude wrapper)")
			}
			return cmd, []string{"/c", resolved}, nil
		}
	}
	return resolved, nil, nil
}

// ClaudeAllowDirsFn —— 返回 claude 解析路径的放行目录列表(白名单)。
// 默认实现 = computeClaudeAllowDirs()(USERPROFILE\.local\bin、paths.ExeDir()、
// %ProgramFiles%*、npm 全局 prefix);测试可覆盖为 stub。
// 重置回生产实现用 RestoreClaudeAllowDirsFn(测试 t.Cleanup 用)。
var ClaudeAllowDirsFn = func() []string { return computeClaudeAllowDirs() }

// RestoreClaudeAllowDirsFn —— 测试 helper:把 ClaudeAllowDirsFn 还原为生产实现。
func RestoreClaudeAllowDirsFn() {
	ClaudeAllowDirsFn = func() []string { return computeClaudeAllowDirs() }
}

// computeClaudeAllowDirs —— 实际从环境变量拼白名单目录列表;找不到的目录跳过。
// Windows:USERPROFILE\.local\bin、paths.ExeDir()、%ProgramFiles% / %ProgramFiles(x86)% 及其
// nodejs 子目录;Unix:~/.local/bin、paths.ExeDir()、NPM_CONFIG_PREFIX 或 npm root -g。
func computeClaudeAllowDirs() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		if d := filepath.Dir(exe); d != "" {
			dirs = append(dirs, d)
		}
	}
	if up := os.Getenv("USERPROFILE"); up != "" {
		dirs = append(dirs, filepath.Join(up, ".local", "bin"))
	}
	if up := os.Getenv("HOME"); up != "" {
		dirs = append(dirs, filepath.Join(up, ".local", "bin"))
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		dirs = append(dirs, pf)
		dirs = append(dirs, filepath.Join(pf, "nodejs"))
	}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		dirs = append(dirs, pf86)
		dirs = append(dirs, filepath.Join(pf86, "nodejs"))
	}
	if npmPrefix := os.Getenv("NPM_CONFIG_PREFIX"); npmPrefix != "" {
		dirs = append(dirs, npmPrefix)
	}
	return dirs
}

// ValidateClaudeResolve —— T1 表格.md #1: FindClaude 解析白名单校验(纯函数,可单测)。
//
// rawName 是用户传入的原始字符串(CCC_CLAUDE env 值,或 "claude" 默认);
// resolved 是 exec.LookPath 的解析结果(Windows 上是绝对路径或 cmd.exe 包装器)。
//
// 规则:
//   - rawName 看起来像相对路径(. 或 .. 起头)→ 直接拒(避免 PATH/CWD 解析歧义)
//   - resolved 非绝对路径 → 拒(避免 LookPath 未解析干净的边角)
//   - resolved 必须落在 ClaudeAllowDirsFn() 任一目录内;不在 → 拒,
//     错误消息必须含:违规路径 + 放行目录列表(base.RunOrExit 把 error 透传到 stderr + 退出码 ≠ 0)
func ValidateClaudeResolve(rawName, resolved string) error {
	if IsRelativeRef(rawName) {
		return fmt.Errorf("claude: relative path %q rejected "+
			"(use absolute path or bare name in PATH whitelist)", rawName)
	}
	if resolved == "" {
		return fmt.Errorf("claude: empty resolved path for %q", rawName)
	}
	if !filepath.IsAbs(resolved) {
		return fmt.Errorf("claude: resolved path %q is not absolute; refused", resolved)
	}
	allowed := ClaudeAllowDirsFn()
	for _, d := range allowed {
		if d == "" {
			continue
		}
		if PathHasPrefix(resolved, d) {
			return nil
		}
	}
	return fmt.Errorf("claude: %s not in allowlist (allowed: %s)",
		resolved, strings.Join(allowed, string(os.PathListSeparator)))
}

// PathHasPrefix —— 路径前缀匹配(Windows 大小写不敏感,Unix 严格)。
//
//	resolved == d       → true(目录本身)
//	resolved = d + sep + ... → true
//
// 两边先 filepath.Clean:Windows 下正斜杠与反斜杠是同一个分隔符,
// `D:/tmp/x/claude.exe` 与 `D:\tmp\x` 必须判定为同一目录,否则白名单会
// 误拒同目录下的可执行文件(CCC_CLAUDE 常写成正斜杠形态)。
func PathHasPrefix(resolved, dir string) bool {
	resolved = filepath.Clean(resolved)
	dir = filepath.Clean(dir)
	if base.IsWindows() {
		resolved = strings.ToLower(resolved)
		dir = strings.ToLower(dir)
	}
	if resolved == dir {
		return true
	}
	sep := string(os.PathSeparator)
	if strings.HasPrefix(resolved, dir+sep) {
		return true
	}
	return false
}

// IsRelativeRef —— 检测形如 "./xxx" "../xxx" ".\xxx" "..\xxx" 的相对路径引用。
// 注意:仅看字符串形态,不读文件系统 —— 配置文件里的值也能安全调用。
func IsRelativeRef(s string) bool {
	if len(s) < 2 || s[0] != '.' {
		return false
	}
	// ".x" (普通文件名以 . 开头,如 .hidden) 不算相对路径
	if s[1] != '.' && s[1] != '/' && s[1] != '\\' {
		return false
	}
	if s[1] == '.' {
		// ".." 或 "../xxx" 或 "..\xxx"
		if len(s) == 2 {
			return true
		}
		if s[2] == '/' || s[2] == '\\' {
			return true
		}
		return false
	}
	// "./xxx" 或 ".\\xxx"
	return true
}

// strippedAnthropicEnv 返回剥掉 ANTHROPIC_* 与宿主 Claude 会话痕迹后的环境副本。
// Windows env 大小写不敏感;逐 key 大写比较以稳妥处理。
//
// drop 表说明:
//   - CLAUDECODE: 宿主 claude 会话标记,透传会让子 claude 误以为自己在嵌套会话里
//   - CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST: 由宿主机(如 Cowork/desktop)设置,
//     透传后子 claude 会把认证委托给"宿主",忽略 --settings 里的 env token,
//     直接报 "Not logged in · Please run /login"(2026-10 实测复现)
func strippedAnthropicEnv() []string {
	return StrippedAnthropicEnvFrom(os.Environ())
}

// StrippedAnthropicEnvFrom 是可测版本——接受 env 输入而非读 os.Environ()。
func StrippedAnthropicEnvFrom(env []string) []string {
	const prefix = "ANTHROPIC_"
	drop := map[string]bool{
		"CLAUDECODE":                           true,
		"CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST": true,
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			out = append(out, kv)
			continue
		}
		k := kv[:eq]
		ku := strings.ToUpper(k)
		if strings.HasPrefix(ku, prefix) {
			continue
		}
		if drop[ku] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// PrepareSettingsArg —— 把 settings JSON 变成 "--settings <路径>" 的参数值。
//
// 不内联:内联会把整份 settings(含明文 token)塞进子进程的**命令行** ——
// 任何能读进程列表 / WMI 的人都能看到。改成"写临时文件 + 只传路径"。
//
// 临时文件:os.CreateTemp(默认 0600),子进程退出后删除。清理函数在**所有**
// 退出路径上都会跑:spawn 失败、正常退出、非零退出、panic。
func PrepareSettingsArg(settings []byte) (string, func() error, error) {
	if settings == nil {
		return "", func() error { return nil }, nil
	}
	f, err := os.CreateTemp("", "cccc-settings-*.json")
	if err != nil {
		return "", nil, fmt.Errorf("settings temp file: %w", err)
	}
	path := f.Name()
	cleanup := func() error {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove temp settings %s: %w", path, err)
		}
		return nil
	}
	if _, err := f.Write(settings); err != nil {
		f.Close()
		os.Remove(path)
		return "", nil, fmt.Errorf("settings temp file: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", nil, fmt.Errorf("settings temp file: close %s: %w", path, err)
	}
	return path, cleanup, nil
}

// SpawnInherit —— 全 stdio inherit,交互模式与机器托管透传(Paperclip)共用。
// 退出码经 base.ExitCodeErr 返回给 base.RunOrExit 透传,不直接 os.Exit。
//
// settings != nil:settings JSON 写进一个普通临时文件(os.CreateTemp,0600),
// 以 `--settings <路径>` 传给 claude(官方支持 file-or-json,见 claude --help);
// 子进程退出后临时文件被删除。argv 里**没有** token。
// 注意:文件内容是明文;进程被强杀时可能残留在 %TEMP%(明文取舍,见 Readme)。
// settings == nil:不注入(测试 / 无 settings 场景)。
// effort 档位归 settings.json 模板管,cccc 不拼 --effort。
//
// 命名管道方案已实证放弃:Node fs 在 Windows 管道上读不可靠
// (对自建 node 管道 readSync 同样挂起/EPIPE),claude 无法读取 —— 文件路径
// 是唯一验证过能读通的传法。
func SpawnInherit(resolve string, prefix, args []string, settings []byte) (retErr error) {
	settingsPath, cleanup, err := PrepareSettingsArg(settings)
	if err != nil {
		return err
	}
	defer func() {
		if err := cleanup(); err != nil {
			if retErr == nil {
				retErr = err
				return
			}
			var ec *base.ExitCodeErr
			if errors.As(retErr, &ec) {
				// base.RunOrExit 对 base.ExitCodeErr 只打印 ec.Err。把双重失败完整放进
				// 该字段,既保留子进程退出码,也不吞掉明文清理失败。
				retErr = &base.ExitCodeErr{Code: ec.Code, Err: fmt.Errorf(
					"%v; temp settings cleanup also failed: %w", retErr, err)}
				return
			}
			retErr = fmt.Errorf("%w (temp settings cleanup also failed: %v)", retErr, err)
		}
	}()
	execArgs := AssembleArgs(ExecOptions{
		SettingsPath: settingsPath,
		UserArgs:     args,
	})
	cmd := buildCmd(resolve, prefix, execArgs)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = strippedAnthropicEnv()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn claude: %w", err)
	}
	return waitChild(cmd)
}

// SpawnHeadless 用 stream-json 模式跑;收集 stdout 解析、stderr 过滤后直传。
// 退出码透传。session_id 由 cli 层决定是否落盘。
//
// settings != nil 时同样走临时文件(见 SpawnInherit)。
// cmd.Stdout 用 bytes.Buffer 承接(标准库内部 goroutine 拷贝,不算我们的)。
func SpawnHeadless(resolve string, prefix []string, opts ExecOptions, settings []byte) (result ExecResult, retErr error) {
	settingsPath, cleanup, err := PrepareSettingsArg(settings)
	if err != nil {
		return ExecResult{ExitCode: 1}, err
	}
	defer func() {
		if err := cleanup(); err != nil {
			switch {
			case retErr != nil:
				retErr = fmt.Errorf("%w (temp settings cleanup also failed: %v)", retErr, err)
			case result.ExitCode != 0:
				// 子进程已经失败:保留其退出码,同时把清理失败带到 stderr。
				retErr = &base.ExitCodeErr{Code: result.ExitCode, Err: err}
			default:
				result.ExitCode = 1
				retErr = err
			}
		}
	}()
	execOpts := opts
	execOpts.SettingsPath = settingsPath
	cmd := buildCmd(resolve, prefix, AssembleArgs(execOpts))

	// 收 stderr,等子进程退出后过滤再回写,避免和 stream-json 输出交杂
	var stderrBuf bytes.Buffer
	var stdoutAll bytes.Buffer
	cmd.Stderr = &stderrBuf
	cmd.Stdout = &stdoutAll
	cmd.Stdin = os.Stdin // 保留,以防后续 pipe 输入
	cmd.Env = strippedAnthropicEnv()

	if err := cmd.Start(); err != nil {
		return ExecResult{ExitCode: 1}, fmt.Errorf("spawn claude: %w", err)
	}
	runErr := cmd.Wait()

	exitCode := 0
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			flushStderr(&stderrBuf)
			return ExecResult{
				ExitCode: 1,
				Text:     stdoutAll.String(),
			}, fmt.Errorf("spawn claude: %w", runErr)
		}
	}

	flushStderr(&stderrBuf)
	textBuf, usage := ParseStreamJSON(stdoutAll.Bytes())
	return ExecResult{
		ExitCode: exitCode,
		Text:     textBuf.String(),
		Usage:    usage,
	}, nil
}

// waitChild 收尸并透传退出码。
func waitChild(cmd *exec.Cmd) error {
	if err := cmd.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return &base.ExitCodeErr{Code: ee.ExitCode()}
		}
		return fmt.Errorf("spawn claude: %w", err)
	}
	return nil
}

// flushStderr 把子进程 stderr 回写给用户;逐行过滤已知无害警告。
// 已知要过滤:[claude-code:unrecognized_model] — 自定义 model 名触发的无害告警,
// 重复刷屏但不影响调用。其它行原样回写(用户该看到的错误还得看到)。
func flushStderr(buf *bytes.Buffer) {
	if buf.Len() == 0 {
		return
	}
	scanner := bufio.NewScanner(buf)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "[claude-code:unrecognized_model]") {
			continue
		}
		fmt.Fprintln(os.Stderr, line)
	}
}

// buildCmd 拼接 exec.Cmd,prefix 与 args 拼在 resolve 之后。
func buildCmd(resolve string, prefix, args []string) *exec.Cmd {
	if len(prefix) > 0 {
		all := make([]string, 0, len(prefix)+len(args))
		all = append(all, prefix...)
		all = append(all, args...)
		return exec.Command(resolve, all...)
	}
	return exec.Command(resolve, args...)
}

// ----- 通用流式进程层(多 CLI 任务调度用;os/exec 仍只出现在本文件) -----

// LookPathFn —— exec.LookPath 的可覆盖版本,测试用 stub 模拟 PATH 命中/未命中。
var LookPathFn = exec.LookPath

// ProcessSpec 描述一次通用子进程调用。
// Env == nil 继承当前进程环境;Stdin == nil 为空输入(null device)。
type ProcessSpec struct {
	Resolve string    // 可执行文件(ResolveCommand 的返回,或调用方已解析的绝对路径)
	Prefix  []string  // 包裹前缀(.cmd → ["/c", 目标];.ps1 → powershell 参数)
	Args    []string  // 业务参数(正文一律走 Stdin,不进 argv)
	Dir     string    // 工作目录;空 = 继承
	Env     []string  // 完整环境;nil = 继承
	Stdin   io.Reader // nil = 空输入
	// OnStart 在子进程启动成功后、等待退出前调用(记录 child PID 用);nil 跳过。
	OnStart func(pid uint32)
}

// ResolveCommand 解析命令为可 spawn 的 (resolve, prefix)。
//
// 顺序:exec.LookPath(name) → 失败后按 fallbacks 顺序取第一个存在的绝对路径。
// .cmd/.bat 用 cmd.exe /c 包裹,.ps1 用 powershell -File 包裹(与 FindClaude 同一约定)。
// 最终路径非绝对 → 报错(拒绝 PATH/CWD 歧义)。
//
// 与 FindClaude 的差异:FindClaude 有白名单校验且只服务 claude;本函数是
// 通用解析,白名单/回退列表由调用方(backend 适配器)决定。
func ResolveCommand(name string, fallbacks []string) (resolve string, prefix []string, err error) {
	resolved, lerr := LookPathFn(name)
	if lerr != nil {
		resolved = ""
		for _, fb := range fallbacks {
			if fb == "" || !filepath.IsAbs(fb) {
				continue
			}
			if st, serr := os.Stat(fb); serr == nil && !st.IsDir() {
				resolved = fb
				break
			}
		}
		if resolved == "" {
			return "", nil, fmt.Errorf("command %q not found in PATH (fallbacks tried: %s)",
				name, strings.Join(fallbacks, ", "))
		}
	}
	if !filepath.IsAbs(resolved) {
		return "", nil, fmt.Errorf("command %q resolved to non-absolute path %q; refused", name, resolved)
	}
	lower := strings.ToLower(resolved)
	switch {
	case strings.HasSuffix(lower, ".cmd"), strings.HasSuffix(lower, ".bat"):
		cmdExe, perr := LookPathFn("cmd.exe")
		if perr != nil {
			return "", nil, errors.New("cmd.exe not found (required for .cmd/.bat wrapper)")
		}
		return cmdExe, []string{"/c", resolved}, nil
	case strings.HasSuffix(lower, ".ps1"):
		ps, perr := LookPathFn("powershell.exe")
		if perr != nil {
			return "", nil, errors.New("powershell.exe not found (required for .ps1 wrapper)")
		}
		return ps, []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", resolved}, nil
	}
	return resolved, nil, nil
}

// SpawnStream 流式执行子进程:stdout/stderr 直接接调用方 writer(不缓冲,
// os/exec 内部 goroutine 实时拷贝),返回子进程退出码。
//
// 退出码语义:启动失败 → (1, err);子进程非零退出 → (code, nil),由上层
// 分类(额度/鉴权/临时/其它);正常退出 → (0, nil);等待阶段的非退出错误 → (1, err)。
func SpawnStream(spec ProcessSpec, stdout, stderr io.Writer) (int, error) {
	cmd := buildCmd(spec.Resolve, spec.Prefix, spec.Args)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env // nil → 继承当前环境
	cmd.Stdin = spec.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return 1, fmt.Errorf("spawn %s: %w", spec.Resolve, err)
	}
	if spec.OnStart != nil {
		spec.OnStart(uint32(cmd.Process.Pid))
	}
	if err := cmd.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		return 1, fmt.Errorf("spawn %s: %w", spec.Resolve, err)
	}
	return 0, nil
}

// streamEvent 是 stream-json 输出行最小子集。
// 完整 schema 远超此处;只取我们要的字段。
type streamEvent struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	Message json.RawMessage `json:"message,omitempty"`
}

// assistantText 从 assistant.message.content[].text 抽取所有 text 块,按出现顺序拼接。
func assistantText(msgRaw json.RawMessage) string {
	if len(msgRaw) == 0 {
		return ""
	}
	var msg struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(msgRaw, &msg); err != nil {
		return ""
	}
	var sb strings.Builder
	for _, c := range msg.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return sb.String()
}

// ParseStreamJSON 逐行解析;拼装所有 assistant text,并采集 usage 统计。
// 当 assistant 没有任何 text 输出时,回退到 result.result。
//
// usage 口径(见 UsageInfo):result 事件自带整轮聚合的 usage → 直接采用;
// 缺失时回退累加 assistant 消息的 message.usage(每条 assistant 一条 API
// 响应的消耗)。
func ParseStreamJSON(data []byte) (text bytes.Buffer, usage UsageInfo) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// 单行可能很大(一次 assistant 全部 content);放宽上限到 8MB。
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var fallback usageCounts // assistant 累加(result 缺 usage 时的回退)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev streamEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue // 不可解析行忽略(可能含进度前缀等),不致命
		}
		switch ev.Type {
		case "assistant":
			var msg struct {
				Model string       `json:"model"`
				Usage *usageCounts `json:"usage"`
			}
			if err := json.Unmarshal(ev.Message, &msg); err == nil {
				if usage.ModelID == "" && msg.Model != "" {
					usage.ModelID = msg.Model
				}
				if msg.Usage != nil {
					fallback.InputTokens += msg.Usage.InputTokens
					fallback.OutputTokens += msg.Usage.OutputTokens
					fallback.CacheCreationInputTokens += msg.Usage.CacheCreationInputTokens
					fallback.CacheReadInputTokens += msg.Usage.CacheReadInputTokens
				}
			}
			if t := assistantText(ev.Message); t != "" {
				text.WriteString(t)
				text.WriteByte('\n')
			}
		case "result":
			var r struct {
				Result     string       `json:"result"`
				Usage      *usageCounts `json:"usage"`
				DurationMs int64        `json:"duration_ms"`
			}
			if err := json.Unmarshal(line, &r); err == nil {
				if r.Usage != nil {
					usage.Known = true
					usage.InputTokens = r.Usage.InputTokens
					usage.OutputTokens = r.Usage.OutputTokens
					usage.CacheReadTokens = r.Usage.CacheReadInputTokens
					usage.CacheCreationTokens = r.Usage.CacheCreationInputTokens
					usage.TotalTokens = r.Usage.total()
				}
				usage.DurationMs = r.DurationMs
				if text.Len() == 0 && r.Result != "" {
					text.WriteString(r.Result)
					text.WriteByte('\n')
				}
			}
		}
	}
	if !usage.Known && fallback.total() > 0 {
		// result 无 usage → 用 assistant 累加回退
		usage.Known = true
		usage.InputTokens = fallback.InputTokens
		usage.OutputTokens = fallback.OutputTokens
		usage.CacheReadTokens = fallback.CacheReadInputTokens
		usage.CacheCreationTokens = fallback.CacheCreationInputTokens
		usage.TotalTokens = fallback.total()
	}
	return text, usage
}
