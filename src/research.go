package main

// research.go —— 代码调研命令 research_codes(<prompt>)。
// 把用户问题包装成只读调研任务，复用 run/supervise 的调度、事件与日志。
// 不落 task.md 文件：prompt 直接来自 argv，工作目录取当前目录。

import (
	"fmt"
	"os"
	"strings"

	"ccc/src/pool"
	"ccc/src/scheduler"
)

// researchDirective 固定约束：查代码统一走 codebase-memory-mcp，只读，结论带证据。
const researchDirective = `你是代码调研 agent，只读，不要修改任何文件。
查代码统一用 codebase-memory-mcp：以 search_graph / search_code 为主，必要时用 get_file_outline / get_code_snippet；不要按文件全量 grep/read。
结论先行，每条结论附 file:line 证据；不确定就直说，不编造。不贴大段源码，同一事实只说一次。

调研问题：`

// buildResearchPrompt 把用户问题包装成调研任务正文。
func buildResearchPrompt(prompt string) string {
	return researchDirective + "\n" + strings.TrimSpace(prompt) + "\n"
}

// cmdResearchCodes 解析 `cccc research_codes "<prompt>" [--quiet] [--backend a,b]`。
// 退出码与 run 一致：0=awaiting_review 2=用法错误 3=blocked 4=failed
// 5=waiting_quota 6=recovery_needed。
func cmdResearchCodes(args []string) int {
	opts, positional, err := parseTaskFlags(args, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "cccc: usage: cccc research_codes \"<prompt>\" [--quiet] [--backend a,b]")
		return 2
	}
	if strings.TrimSpace(positional[0]) == "" {
		fmt.Fprintln(os.Stderr, "cccc: research_codes: prompt must not be empty")
		return 2
	}
	// 与 run 一致：--backend 全未知直接报用法错误，不建 run 目录。
	cfg, cerr := scheduler.LoadConfig(scheduler.ConfigPathFn())
	if cerr != nil {
		fmt.Fprintln(os.Stderr, cerr)
		return 2
	}
	if backendUsageError(scheduler.New(cfg, nil, clockFn()), opts.backends) {
		return 2
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	// 每次调用生成新 id，避免同一问题被上次未验收的任务挡在 non-terminal 检查。
	id := pool.TaskID(fmt.Sprintf("research_codes-%d", clockFn().Now().UnixNano()))
	task := pool.Task{
		ID:      id,
		Path:    "research_codes://" + id,
		Prompt:  buildResearchPrompt(positional[0]),
		WorkDir: wd,
	}
	fmt.Fprintf(os.Stderr, "cccc: research task %s\n", id)
	return supervise(task, opts, false)
}

// researchCallArg 兼容 `cccc 'research_codes("prompt")'` 这种函数式写法；
// 普通形式 `cccc research_codes "prompt"` 不走这里。
func researchCallArg(arg string) (string, bool) {
	if !strings.HasPrefix(arg, "research_codes(") || !strings.HasSuffix(arg, ")") {
		return "", false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(arg, "research_codes("), ")")
	if len(inner) >= 2 && (inner[0] == '"' && inner[len(inner)-1] == '"' ||
		inner[0] == '\'' && inner[len(inner)-1] == '\'') {
		inner = inner[1 : len(inner)-1]
	}
	return inner, true
}
