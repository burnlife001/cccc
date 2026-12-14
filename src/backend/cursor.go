package backend

// cursor.go —— Cursor CLI(cursor-agent)适配器。
//
// 解析顺序:`agent`(PATH)→ %LOCALAPPDATA%/cursor-agent/agent.cmd(官方安装
// 路径);禁止回退 cursor GUI 命令。参数:-p --model <model>
// --output-format stream-json --stream-partial-output --trust --force
// --workspace <绝对 workdir>;正文走 stdin;env 额外清空 MSYSTEM/EXEPATH/SHELL
// (cursor-agent 在 git-bash 环境下会被这些变量带偏)。
//
// 认证:CURSOR_API_KEY 环境变量或 CLI 已登录态,不复用 profiles.json 的
// 第三方 Anthropic 端点。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ccc/src/runner"
)

// Cursor —— cursor 后端。
type Cursor struct{}

func (Cursor) Name() string { return "cursor" }

// cursorFallbackPathFn —— 官方安装路径(测试可覆盖)。
var cursorFallbackPathFn = func() string {
	if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
		return filepath.Join(lad, "cursor-agent", "agent.cmd")
	}
	return ""
}

func (Cursor) Build(req Request) (Command, error) {
	resolve, prefix, err := runner.ResolveCommand("agent", []string{cursorFallbackPathFn()})
	if err != nil {
		return Command{}, err
	}
	if !filepath.IsAbs(req.WorkDir) {
		return Command{}, fmt.Errorf("cursor backend: workdir %q must be absolute", req.WorkDir)
	}
	args := []string{
		"-p",
		"--model", req.Route.Model,
		"--output-format", "stream-json",
		"--stream-partial-output",
		"--trust",
		"--force",
		"--workspace", req.WorkDir,
	}
	return Command{
		Spec: runner.ProcessSpec{
			Resolve: resolve,
			Prefix:  prefix,
			Args:    args,
			Dir:     req.WorkDir,
			Env:     cleanCursorEnv(runner.StrippedAnthropicEnvFrom(os.Environ())),
			Stdin:   strings.NewReader(req.Prompt),
		},
		// --stream-partial-output:assistant 事件先来分片、末尾来一条整条消息
		// 的累计快照,人读输出必须按累计前缀去重(见 streamDisplay)。
		TextMode: AssistantTextIncremental,
	}, nil
}

// cleanCursorEnv —— 在 ANTHROPIC_* 剥离之上再清空 MSYSTEM/EXEPATH/SHELL
// (Windows env 大小写不敏感,逐 key 大写比较)。
func cleanCursorEnv(env []string) []string {
	drop := map[string]bool{"MSYSTEM": true, "EXEPATH": true, "SHELL": true}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			out = append(out, kv)
			continue
		}
		if drop[strings.ToUpper(kv[:eq])] {
			continue
		}
		out = append(out, kv)
	}
	return out
}
