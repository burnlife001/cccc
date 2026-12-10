package backend

// claude.go —— Claude Code CLI 适配器。
//
// 复用 cccc 现有 profile 体系:profiles.json 渲染 settings → 临时文件 →
// `--settings <路径>`(argv 无 token,见 runner/exec.go PrepareSettingsArg)。
// 任务书正文走 stdin(-p 不带值,claude 从 stdin 读 prompt)。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"ccc/src/profiles"
	"ccc/src/runner"
)

// Claude —— claude 后端。Route.Profile 必填(profiles.json 里的 profile 名)。
type Claude struct{}

func (Claude) Name() string { return "claude" }

// 测试注入点:命令解析与 profile 加载(集成测试替换,不触真实 CLI/profiles.json)。
var (
	findClaudeFn  = runner.FindClaude
	loadProfileFn = profiles.LoadProfile
)

func (Claude) Build(req Request) (Command, error) {
	if req.Route.Profile == "" {
		return Command{}, errors.New("claude backend: route.Profile is required")
	}
	settings, err := loadProfileFn(req.Route.Profile)
	if err != nil {
		return Command{}, fmt.Errorf("claude backend: load profile %q: %w", req.Route.Profile, err)
	}
	resolve, prefix, err := findClaudeFn()
	if err != nil {
		return Command{}, err
	}
	settingsPath, cleanup, err := runner.PrepareSettingsArg(settings)
	if err != nil {
		return Command{}, err
	}
	args := []string{"-p", "--settings", settingsPath, "--output-format", "stream-json", "--verbose"}
	// 权限放行来源:settings 里的 permissions.defaultMode=bypassPermissions;
	// 渲染结果不含时(自定义模板)追加兜底旗标,保证无人值守不被交互确认卡住。
	if !settingsBypassPermissions(settings) {
		args = append(args, "--dangerously-skip-permissions")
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
		Cleanup: cleanup,
	}, nil
}

// settingsBypassPermissions —— 渲染出的 settings 是否已含
// permissions.defaultMode == "bypassPermissions"。解析失败按不含处理(加兜底旗标)。
func settingsBypassPermissions(settings []byte) bool {
	var doc struct {
		Permissions struct {
			DefaultMode string `json:"defaultMode"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(settings, &doc); err != nil {
		return false
	}
	return doc.Permissions.DefaultMode == "bypassPermissions"
}
