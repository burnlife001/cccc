package main

// cli.go —— 命令分发:version/list/which/export/<profile>(含 -c/-p 透传)
// 及代码调研 research_codes。数据源只有一个:<exeDir>/profiles.json(明文,见 src/profiles)。
// 没有加密、主密码、DPAPI、公共机闸门或 kdbx。

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"ccc/src/base"
	"ccc/src/openrouter"
	"ccc/src/paths"
	"ccc/src/profiles"
	"ccc/src/runner"
	"ccc/src/syswin"
)

// settingsFilePlaceholder —— `cccc which` 打印用:settings 实际写进一个临时文件,
// 以 `--settings <路径>` 传给 claude(见 runner 包 exec.go 的 PrepareSettingsArg)。
// which 只打印占位串:既不把 token 打到终端,也不泄露临时文件路径。
const settingsFilePlaceholder = "<temp-settings-file:redacted>"

// Dispatch 是 cli 的唯一对外入口。main 把 os.Args[1:] 传进来。
// 返回 exit code:0 成功;非 0 失败。
func Dispatch(args []string) int {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return 2
	}

	// 函数式写法:cccc 'research_codes("prompt")' → research_codes "prompt"
	if prompt, ok := researchCallArg(args[0]); ok {
		return cmdResearchCodes(append([]string{prompt}, args[1:]...))
	}

	// 子命令优先
	switch args[0] {
	case "version", "-v", "--version":
		fmt.Printf("cccc %s\n", version)
		return 0
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return 0
	case "list", "ls":
		return cmdList(args[1:])
	case "which":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "cccc: usage: cccc which <profile> [args...]")
			return 2
		}
		return cmdWhich(args[1], args[2:])
	case "export":
		raw, profile, perr := parseExportArgs(args[1:])
		if perr != nil {
			fmt.Fprintln(os.Stderr, perr)
			return 2
		}
		return cmdExport(profile, raw)
	case "models":
		// OpenRouter 低价清单生成(公开目录,不需要 api key)
		return openrouter.CmdModels(args[1:])
	case "install":
		return cmdInstall()
	// 多 CLI 任务调度(保留名,先于 profile 兜底)
	case "run":
		return cmdRun(args[1:])
	case "resume":
		return cmdResume(args[1:])
	case "watch":
		return cmdWatch(args[1:])
	case "pool":
		return cmdPool(args[1:])
	case "research_codes":
		return cmdResearchCodes(args[1:])
	}

	// 默认:<profile>(含 -c/-p 透传)
	// 机器托管调用方(Paperclip agent command)以 `cccc --print --output-format stream-json ...`
	// 形式 spawn,首参是 flag 而不是 profile。cccc 必须能兜底取 profile,否则
	// cmdProfile 会把 "--print" 当 profile 去找,直接报 profile not found。
	// runner.ResolveMachineManagedProfile 同时把来源是 args 的 profile token 从 rest 中剥掉,
	// 避免 cccc 把它当 userArg 透传给底层 claude 污染 prompt。
	if name, newArgs := runner.ResolveMachineManagedProfile(args); name != "" {
		return cmdProfile(newArgs)
	}
	return cmdProfile(args)
}

// ----- 子命令实现 -----

// listEntry 描述一条 profile 列表行。
type listEntry struct {
	Name    string
	Model   string // profiles[].model
	Price   string // 可选:"0.05, 0.5"(输入 $/M, 输出 $/M)
	Context string // 可选:"1M/262K"(上下文 / 最大输出)
}

// listEntries 从 profiles.json 枚举 profile 行。
func listEntries() ([]listEntry, error) {
	names, sources, err := profiles.ListProfilesRich()
	if err != nil {
		return nil, err
	}
	entries := make([]listEntry, 0, len(names))
	for i, n := range names {
		entries = append(entries, listEntry{
			Name:    n,
			Model:   sources[i].Model,
			Price:   sources[i].Price,
			Context: sources[i].Context,
		})
	}
	return entries, nil
}

// listMinWidths —— list 各列的最小宽度(内容更长时按实际长度撑开)。
var listMinWidths = struct{ Name, Model, Price, Context int }{
	Name: 24, Model: 20, Price: 12, Context: 10,
}

// dashIfEmpty —— 缺值显示 "-",不显示空列。
func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// listColumnWidths 按实际内容算列宽(至少 listMinWidths)。
// 模型 id 可能很长(50+ 字符),写死宽度会把后面的列顶歪。
func listColumnWidths(entries []listEntry) (name, model, price, context int) {
	name, model = listMinWidths.Name, listMinWidths.Model
	price, context = listMinWidths.Price, listMinWidths.Context
	for _, e := range entries {
		if n := len(e.Name); n > name {
			name = n
		}
		if n := len(e.Model); n > model {
			model = n
		}
		if n := len(e.Price); n > price {
			price = n
		}
		if n := len(e.Context); n > context {
			context = n
		}
	}
	return name, model, price, context
}

// cmdList —— `cccc list [--tsv]`。
//
// 默认按列对齐打印(供人看);--tsv 输出 "name<TAB>model<TAB>price<TAB>context"
// (缺值留空、不做对齐/补 dash),供脚本精确解析 —— price 含空格,按空格切会碎,
// 所以用 tab。
//
// 退出码:0 = 列出来了(即使一个都没有);1 = profiles.json 读不出来。
func cmdList(args []string) int {
	return base.RunOrExit(func() error {
		tsv := false
		for _, a := range args {
			switch a {
			case "--tsv":
				tsv = true
			default:
				return fmt.Errorf("unknown list flag %q (usage: cccc list [--tsv])", a)
			}
		}

		entries, err := listEntries()
		if err != nil {
			fmt.Fprintln(os.Stderr, "(no profiles installed)")
			fmt.Fprintln(os.Stderr, "  check "+profiles.ProfilesPath()+
				" (copy profiles.example.json for the shape)")
			fmt.Fprintln(os.Stderr, "  warn: "+err.Error())
			return &base.ExitCodeErr{Code: 1}
		}
		if len(entries) == 0 {
			fmt.Fprintln(os.Stderr, "(no profiles installed)")
			fmt.Fprintln(os.Stderr, "  add providers[].profiles[] entries to "+profiles.ProfilesPath())
			return nil
		}
		if tsv {
			for _, e := range entries {
				fmt.Printf("%s\t%s\t%s\t%s\n", e.Name, e.Model, e.Price, e.Context)
			}
			return nil
		}
		wn, wm, wp, _ := listColumnWidths(entries)
		for _, e := range entries {
			fmt.Printf("[profiles] %-*s %-*s %-*s %s\n",
				wn, e.Name,
				wm, dashIfEmpty(e.Model),
				wp, dashIfEmpty(e.Price),
				dashIfEmpty(e.Context))
		}
		return nil
	})
}

// ----- install 子命令 (`cccc install`) -----

// cmdInstall 把当前 exe 符号链接到 ~/.local/bin/cccc.exe,
// 并把该目录追加到 HKCU\Environment\Path(已存在则 no-op)。Windows-only。
func cmdInstall() int {
	return base.RunOrExit(func() error {
		if !base.IsWindows() {
			return errors.New("install: this command is Windows-only in this build")
		}

		// 1. 在 ~/.local/bin/cccc.exe 处建符号链接指向当前 exe
		src := paths.ExeRealPath()
		if src == "" {
			return errors.New("install: cannot resolve current exe path")
		}
		linkRes, err := syswin.InstallLink(src)
		if err != nil {
			return err
		}
		if linkRes.Action == "self-install" {
			fmt.Printf("[install] exe: %s [self-install]\n", linkRes.DstPath)
		} else {
			fmt.Printf("[install] exe: %s [%s -> %s]\n", linkRes.DstPath, linkRes.Action, linkRes.Target)
		}

		// 2. 追加 ~/.local/bin 到 HKCU\Environment\Path(严格 add-only)
		binDir, err := syswin.InstallLocalBinDir()
		if err != nil {
			return err
		}
		pathRes, err := syswin.InstallAppendToUserPath(binDir)
		if err != nil {
			return err
		}
		if pathRes.Added {
			fmt.Printf("[install] PATH: %s [added]\n", binDir)
			fmt.Fprintln(os.Stderr, "[install] open a new terminal to pick up the new PATH")
		} else {
			fmt.Printf("[install] PATH: %s [already present]\n", binDir)
		}

		// 3. 数据文件提示(不自动创建,避免把示例 token 写进用户目录)
		profilesPath := profiles.ProfilesPath()
		if _, statErr := os.Stat(profilesPath); errors.Is(statErr, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr,
				"[install] profiles.json not found at %s — copy profiles.example.json there and fill in your apikeys\n",
				profilesPath)
		} else if statErr != nil {
			return fmt.Errorf("install: stat %s: %w", profilesPath, statErr)
		} else {
			fmt.Printf("[install] profiles.json: %s [present]\n", profilesPath)
		}

		fmt.Fprintln(os.Stderr, "[install] done — `cccc` is now callable from any new shell")
		return nil
	})
}

// parseExportArgs 解析 `cccc export [--raw] <profile>`( --raw 也可放在 profile 之后)。
// 返回 (raw, profile, err);err 非空 → 用法错(退出码 2)。
func parseExportArgs(sub []string) (raw bool, profile string, err error) {
	var names []string
	for _, a := range sub {
		if a == "--raw" {
			raw = true
			continue
		}
		names = append(names, a)
	}
	if len(names) != 1 {
		return false, "", errors.New("cccc: usage: cccc export [--raw] <profile>")
	}
	return raw, names[0], nil
}

// cmdExport 把 profile 的合成 settings JSON 打到 stdout(供外部工具消费)。
// 不落临时文件。
//
// 默认对 env.ANTHROPIC_AUTH_TOKEN 脱敏(***REDACTED***),只有显式 --raw 才输出
// 明文 —— profiles.json 本身是明文的,但没必要把 token 打到终端/日志里。
func cmdExport(profile string, raw bool) int {
	return base.RunOrExit(func() error {
		data, err := profiles.LoadProfile(profile)
		if err != nil {
			if errors.Is(err, base.ErrProfileNotFound) {
				avail := profiles.ListProfileNames()
				if hint := profiles.JoinNames(avail); hint != "" {
					return fmt.Errorf("cccc: %w: %s\nAvailable profiles: %s",
						base.ErrProfileNotFound, profile, hint)
				}
			}
			return err
		}
		if !raw {
			data, err = maskSettingsToken(data)
			if err != nil {
				return fmt.Errorf("export: mask token: %w", err)
			}
			// 自定义模板可能把 ${TOKEN} 放在别的键上,只脱敏 env 键不够 ——
			// 再把 token 值本身(JSON 转义形式)出现的地方全部抹掉。
			if _, token, _, _, perr := profiles.LoadProfileParts(profile); perr == nil && token != "" {
				data = []byte(strings.ReplaceAll(string(data),
					escapeJSONStringBody(token), "***REDACTED***"))
			}
		}
		_, err = os.Stdout.Write(data)
		return err
	})
}

// escapeJSONStringBody —— 字符串在 JSON 里的转义形式(不含两侧引号)。
// 用于在序列化后的 settings 里定位 token 的字节形态。
func escapeJSONStringBody(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return s
	}
	return string(b[1 : len(b)-1])
}

// maskSettingsToken —— 把 settings JSON 里 env.ANTHROPIC_AUTH_TOKEN 的值替换为
// ***REDACTED***,其余字段原样(保序,不重排 key)。解析失败(合成器 bug)直接报错,
// 不输出半成品。
func maskSettingsToken(data []byte) ([]byte, error) {
	doc, err := base.ParseOrderedJSON(data)
	if err != nil {
		return nil, err
	}
	env, ok := doc.Get("env")
	if !ok || env.Kind != base.JObject {
		return nil, errors.New("settings JSON missing env object")
	}
	if _, ok := env.Get("ANTHROPIC_AUTH_TOKEN"); ok {
		env.Set("ANTHROPIC_AUTH_TOKEN", base.Jstr("***REDACTED***"))
		doc.Set("env", env)
	}
	return base.MarshalOrderedDoc(doc), nil
}

func cmdWhich(profile string, userArgs []string) int {
	return base.RunOrExit(func() error {
		// 只校验 profile 可解析(claude 不跑,不建管道)。
		if _, err := profiles.ResolveProfile(profile); err != nil {
			return err
		}

		resolve, prefix, err := runner.FindClaude()
		if err != nil {
			return err
		}
		args := runner.AssembleArgs(runner.ExecOptions{
			SettingsPath: settingsFilePlaceholder,
			UserArgs:     userArgs,
		})
		fmt.Fprint(os.Stdout, "[profiles] ")
		printCommand(os.Stdout, resolve, prefix, args)
		return nil
	})
}

// ----- profile 模式 -----

// cmdProfile 解析形如:
//
//	cccc <profile> [args...]                          → 交互透传
//	cccc <profile> -p "task" [args...]                 → headless 一次性
//	cccc <profile> -c -p "task" [args...]              → headless,claude 自带 -c 续接上次会话
//	cccc <profile> --print --output-format stream-json → 机器托管 headless,流式透传原始 stdout
func cmdProfile(args []string) int {
	profile := args[0]

	// 带元数据解析:供应商/模型ID 供 headless 分支写调用统计日志(dst/logs)。
	settings, meta, err := profiles.ResolveProfileWithMeta(profile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, base.ErrProfileNotFound) {
			return 3
		}
		return 1
	}

	rest := args[1:]
	// 检测 -p / --prompt 以决定 headless
	headless, promptIdx, promptErr := detectPrompt(rest)
	if promptErr != nil {
		fmt.Fprintln(os.Stderr, promptErr)
		return 2
	}

	// 机器托管调用方(如 Paperclip agent command)直接透传 claude 的 headless 旗标
	// (--print / --output-format stream-json),不带 cccc 约定的 -p。此时必须流式透传
	// 原始 stdout —— spawnHeadless 的整体缓冲会把 stream-json 事件攒到进程结束,
	// 且只回写提取后的纯文本,调用方既失去实时流也失去原始事件。
	if !headless && runner.HasHeadlessClaudeFlags(rest) {
		return base.RunOrExit(func() error {
			resolve, prefix, err := runner.FindClaude()
			if err != nil {
				return err
			}
			return runner.SpawnInherit(resolve, prefix, rest, settings)
		})
	}

	if !headless {
		// 交互模式:整组透传给 claude
		return base.RunOrExit(func() error {
			resolve, prefix, err := runner.FindClaude()
			if err != nil {
				return err
			}
			return runner.SpawnInherit(resolve, prefix, rest, settings)
		})
	}

	// headless 模式(-c 由 claude 自行处理,这里只透传)
	return base.RunOrExit(func() error {
		resolve, prefix, err := runner.FindClaude()
		if err != nil {
			return err
		}
		// 重组 UserArgs:把 -p 提到最前(顺序与 headless-executor.ts 对齐),剩余原样追加
		userArgs := arrangeHeadlessArgs(rest, promptIdx)

		start := time.Now()
		res, err := runner.SpawnHeadless(resolve, prefix, runner.ExecOptions{
			Headless: true,
			UserArgs: userArgs,
		}, settings)
		if err != nil {
			return err
		}
		// 调用统计日志(dst/logs/yyyy-mm-dd/provider-model.log)。
		// best-effort:失败只 warn,不影响下面的 stdout 回写与退出码。
		runner.LogHeadlessUsage(profile, meta, res.Usage, start)
		// 把纯文本回复打到 stdout
		if res.Text != "" {
			io.WriteString(os.Stdout, res.Text)
		}
		if res.ExitCode != 0 {
			// 透传非零退出码 —— 用 error 包装,避免直接 os.Exit 跳过外层收尾
			return &base.ExitCodeErr{Code: res.ExitCode}
		}
		return nil
	})
}

// detectPrompt 在 args 中查找 -p 或 --prompt;返回是否 headless + 该 flag 的索引(值在 idx+1)。
// 不允许 -p 在最后(无值)。
func detectPrompt(args []string) (headless bool, idx int, err error) {
	for i, a := range args {
		if a == "-p" || a == "--prompt" {
			if i+1 >= len(args) {
				return false, -1, fmt.Errorf("cccc: flag %q requires a value", a)
			}
			return true, i, nil
		}
		if strings.HasPrefix(a, "-p=") || strings.HasPrefix(a, "--prompt=") {
			return true, i, nil
		}
	}
	return false, -1, nil
}

// arrangeHeadlessArgs 把 -p/-p= 提到最前,其余原序追加。
// 形式化为"先 [-p 或 -p=xxx],再剩余原序";与 headless-executor.ts
// 的 ['-p', processedPrompt, '--settings', ...] 一致。
func arrangeHeadlessArgs(args []string, promptIdx int) []string {
	if promptIdx < 0 {
		return append([]string(nil), args...)
	}
	out := make([]string, 0, len(args))
	promptArg := args[promptIdx]
	out = append(out, promptArg)
	// -p <v>:值在 idx+1;-p=value / --prompt=value 的值在同一参数里。
	separateValue := promptArg == "-p" || promptArg == "--prompt"
	if separateValue {
		out = append(out, args[promptIdx+1])
	}
	for i, a := range args {
		if i == promptIdx {
			continue
		}
		if separateValue && i == promptIdx+1 {
			continue
		}
		out = append(out, a)
	}
	return out
}

// printCommand 拼成可粘贴的命令行。prefix 与 args 用空格隔开,统一加双引号。
func printCommand(w io.Writer, resolve string, prefix, args []string) {
	parts := make([]string, 0, 1+len(prefix)+len(args))
	parts = append(parts, quoteArg(resolve))
	parts = append(parts, quoteArgs(prefix)...)
	parts = append(parts, quoteArgs(args)...)
	fmt.Fprintln(w, strings.Join(parts, " "))
}

func quoteArgs(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = quoteArg(s)
	}
	return out
}

func quoteArg(s string) string {
	if s == "" {
		return `""`
	}
	// 含空格 / 引号 / 路径分隔符时包双引号;内部双引号转义
	if !strings.ContainsAny(s, ` \t"'`) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// ----- 使用说明 -----

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "cccc — Go single-exe Claude Code launcher (plaintext profiles: <exeDir>/profiles.json).")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  cccc <profile> [args...]                spawn interactive claude with profile")
	fmt.Fprintln(w, "  cccc <profile> -p \"task\" [args...]       headless single-turn (-p required)")
	fmt.Fprintln(w, "  cccc <profile> -c -p \"task\" [args...]    headless, claude -c 续接上次会话")
	fmt.Fprintln(w, "  cccc list [--tsv]                        list profiles (default table; --tsv = name<TAB>model<TAB>price<TAB>context)")
	fmt.Fprintln(w, "  cccc which <profile> [args...]           print the spawn command line")
	fmt.Fprintln(w, "  cccc export [--raw] <profile>            print composed settings JSON to stdout (token masked unless --raw)")
	fmt.Fprintln(w, "  cccc install                             symlink exe to ~/.local/bin and add it to PATH (Windows)")
	fmt.Fprintln(w, "  cccc models list --out <path>            fetch OpenRouter catalog, write the low-price model list (.md table)")
	fmt.Fprintln(w, "  cccc run <task.md> [--quiet] [--backend a,b]   run a task via scheduler (--backend: backend type or route name; exit: 0=awaiting_review 3=blocked 4=failed 5=waiting_quota 6=recovery_needed)")
	fmt.Fprintln(w, "  cccc resume <task-id> [--wait|--no-wait] [--quiet]   resume an existing task")
	fmt.Fprintln(w, "  cccc watch <task-id> [--follow-output]   follow task events (read-only)")
	fmt.Fprintln(w, "  cccc pool run <dir> [--pattern '*.task.md'] [--quiet]   run a directory of tasks serially")
	fmt.Fprintln(w, "  cccc research_codes \"<prompt>\" [--quiet] [--backend a,b]   read-only code research via codebase-memory-mcp")
	fmt.Fprintln(w, "  cccc version                             print version")
	fmt.Fprintln(w, "  cccc help                                this message")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Profiles source: "+profiles.ProfilesPath()+
		" (plaintext; copy profiles.example.json for the shape)")
}
