package backend

// codebuddy.go —— CodeBuddy CLI 适配器。
//
// 参数契约:-p --model <model> --permission-mode bypassPermissions
// --tools default --output-format stream-json;正文走 stdin;
// env 剥离 ANTHROPIC_* / CLAUDECODE(复用 runner.StrippedAnthropicEnvFrom);
// 登录态用 CLI 已有登录,不经 profiles.json。

import (
	"os"
	"strings"

	"ccc/src/runner"
)

// CodeBuddy —— codebuddy 后端。
type CodeBuddy struct{}

func (CodeBuddy) Name() string { return "codebuddy" }

func (CodeBuddy) Build(req Request) (Command, error) {
	resolve, prefix, err := runner.ResolveCommand("codebuddy", nil)
	if err != nil {
		return Command{}, err
	}
	args := []string{
		"-p",
		"--model", req.Route.Model,
		"--permission-mode", "bypassPermissions",
		"--tools", "default",
		"--output-format", "stream-json",
	}
	return Command{
		Spec: runner.ProcessSpec{
			Resolve: resolve,
			Prefix:  prefix,
			Args:    args,
			Dir:     req.WorkDir,
			Env:     runner.StrippedAnthropicEnvFrom(os.Environ()),
			Stdin:   strings.NewReader(req.Prompt),
		},
	}, nil
}
