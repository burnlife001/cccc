// Package backend —— 三个 CLI(claude / codebuddy / cursor)的非交互适配器。
//
// 契约:每个后端把 Request 翻译成 runner.ProcessSpec(正文一律走 stdin,
// argv 不含任务书与 token),并按 result.is_error + 错误文本分类失败
// (classify.go),不得仅凭退出码。
package backend

import (
	"fmt"

	"ccc/src/runner"
)

// Route —— 一条可执行路线:后端 + 账户 + 模型。Profile 仅 Claude 用
// (profiles.json 里的 profile 名,渲染 settings 临时文件)。
type Route struct {
	Name    string
	Backend string // claude / codebuddy / cursor
	Account string // 额度排除单位:同账户任一路线 quota/auth → 整个账户排除
	Profile string
	Model   string
}

// Request —— 一次任务执行的全部输入。
type Request struct {
	TaskID  string
	Prompt  string // 任务书正文(task.md 全文),走 stdin
	WorkDir string // 工作目录(绝对路径)
	Route   Route
}

// AssistantTextMode —— assistant 文本事件的人读呈现语义。
//
// 三个 CLI 的 stream-json 里 assistant 事件含义不同:
//
//   - claude / codebuddy:每条 assistant 事件 = 一条**完整独立**的消息。
//     两条内容相同的消息是两次真实输出,不得跨事件去重。
//   - cursor(--stream-partial-output):同一条消息先来一堆分片事件,
//     末尾再来一条**累计快照**(整条消息全文)。累计快照是重复,不得再打印一遍。
type AssistantTextMode int

const (
	// AssistantTextWhole —— 每条事件是一条完整消息:原样打印,不跨事件去重。
	AssistantTextWhole AssistantTextMode = iota
	// AssistantTextIncremental —— 事件可能是分片,也可能是累计快照:
	// 按累计前缀去重,只打印相对上一条的新增部分。
	AssistantTextIncremental
)

// Command —— Build 的产物:进程规格 + 清理函数(如 Claude settings 临时文件)。
type Command struct {
	Spec    runner.ProcessSpec
	Cleanup func() error
	// TextMode —— assistant 文本事件语义(默认 AssistantTextWhole)。
	TextMode AssistantTextMode
}

// Outcome —— 一次执行的分类输入:退出码 + stream-json 最后一条 result 事件
// 的 is_error / 错误文本 + stderr 尾部。
type Outcome struct {
	ExitCode   int
	IsError    bool
	ResultText string
	StderrTail string
}

// FailureKind —— 失败分类,调度器据此决定换路/重试/失败。
type FailureKind int

const (
	Success   FailureKind = iota
	Quota                 // 额度耗尽(429 insufficient_quota / 402 / out of usage)→ 排除账户
	Auth                  // 401/403/未登录 → 排除账户
	Transient             // 临时 429/overloaded/超时 → 同路线退避重试
	Other                 // 其它 → 直接失败
)

func (k FailureKind) String() string {
	switch k {
	case Success:
		return "success"
	case Quota:
		return "quota"
	case Auth:
		return "auth"
	case Transient:
		return "transient"
	case Other:
		return "other"
	}
	return fmt.Sprintf("FailureKind(%d)", int(k))
}

// Backend —— 一个 CLI 后端的适配器。
type Backend interface {
	Name() string
	Build(Request) (Command, error)
	Classify(Outcome) FailureKind
}

// Factory —— 按名取后端。变量形式:集成测试可整体替换为假后端
// (不产生真实模型请求)。
var Factory = func(name string) (Backend, error) {
	switch name {
	case "claude":
		return Claude{}, nil
	case "codebuddy":
		return CodeBuddy{}, nil
	case "cursor":
		return Cursor{}, nil
	}
	return nil, fmt.Errorf("unknown backend %q (want claude|codebuddy|cursor)", name)
}
