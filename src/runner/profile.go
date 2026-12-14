package runner

// profile.go —— 机器托管调用的 profile 解析(自 cli.go 移入,步骤11 测试归位:
// 计划 §5 三选一优先级 1,被测符号随测试包走)。

import (
	"os"
	"strings"
)

// HasHeadlessClaudeFlags 检测 args 中是否有 claude 自带的 headless 旗标
// (--print / --output-format,含 --output-format=xxx)。机器托管调用方
// (Paperclip agent command 等)以这种形式调用,没有 cccc 约定的 -p,
// 但同样不是交互会话。
func HasHeadlessClaudeFlags(args []string) bool {
	for _, a := range args {
		if a == "--print" || a == "--output-format" ||
			strings.HasPrefix(a, "--output-format=") {
			return true
		}
	}
	return false
}

// ResolveMachineManagedProfile 仅在"首参是 flag 且携带 claude headless 旗标"时生效,
// profile 来源优先级:CCC_PROFILE(env)> args 末尾非 flag token。
// 设计动机:机器托管调用方(Paperclip agent command)以
// `cccc --print --output-format stream-json ... [profile]` 形式 spawn,profile 放在
// extraArgs 末尾,这是本次调用的明确意图。
// CCC_PROFILE 仍是最高优先级,方便 CI/测试注入。env 路径让 Paperclip 走普通字符串
// 字段(Command + Extra Args),规避 UI 把 env 值打码为 ***REDACTED*** 后回写丢失的坑。
// 返回 (profile, argsForCmdProfile):若来源是 args,该 token 已从结果中移除,
// 避免 cccc 把 profile 当成 userArg 透传给底层 claude 污染 prompt。
func ResolveMachineManagedProfile(args []string) (string, []string) {
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") {
		return "", nil
	}
	if !HasHeadlessClaudeFlags(args) {
		return "", nil
	}
	name := os.Getenv("CCC_PROFILE")
	out := args
	if name == "" {
		// 机器托管调用方显式把 profile 放在 argv 末尾。
		// Paperclip 把 extraArgs 追加在末尾;从前往后扫会把 --output-format
		// 的值 "stream-json" 误当 profile,故只取末尾。
		last := args[len(args)-1]
		if !strings.HasPrefix(last, "-") && !isFlagValueAt(args, len(args)-1) {
			name = last
			out = args[:len(args)-1]
		}
	}
	if name == "" {
		return "", nil
	}
	return name, append([]string{name}, out...)
}

// isFlagValueAt 判断 args[idx] 是不是前一个 flag 的取值(而不是 profile 名)。
// 典型: `--print --output-format stream-json` 末尾的 "stream-json" 是旗标取值。
func isFlagValueAt(args []string, idx int) bool {
	if idx <= 0 || idx >= len(args) {
		return false
	}
	switch args[idx-1] {
	case "-p", "--prompt", "--output-format", "--model", "--settings", "--permission-mode", "--effort":
		return true
	}
	return false
}
