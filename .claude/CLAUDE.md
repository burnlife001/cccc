# CLAUDE.md

## Project

`cccc` — Windows 单 exe Go 工具,管理 Claude Code CLI 的模型切换 / apikey 注入。
配套 PowerShell 脚本见 `scripts/`;profile 与 apikey **明文**存放在 `<exeDir>/profiles.json`
(示例见 `dst/profiles.example.json`)

- Target: Windows 11;PowerShell 仅作宿主壳。
- Module: `ccc` (go.mod);入口 `src/main.go` → `Dispatch(os.Args[1:])`;只读进程环境变量,没有 `.env` 文件机制。

## Build / Test

无 wrapper,标准 Go 工具链:

- 构建:`go build -o dst/cccc.exe ./src`(`main.go` 在 `src/`;改 src 后必编译 dst)
- 单测试:`go test ./src/<pkg> -run TestXxx`
- 全测:`go test ./...`
- 运行:`./dst/cccc.exe <args>`

不要修改 `go.sum`;新增依赖用 `go get`(当前仅标准库)。

## 数据源

数据源:`<exeDir>/profiles.json`(`CCC_PROFILES_PATH` 可覆盖;相对路径按 exeDir 解析)+
`<exeDir>/scheduler.json`(任务调度路线/人工额度;运行时覆盖写 `<exeDir>/runs/quota-state.json`,永不回写)。
profiles 结构:`providers[] {title, base_url, token, profiles[] {name, model, haiku?, sonnet?, opus?, price?, context?}}`。
改行为先改 `docs/archive.md`(架构事实源),再改代码。

## Source Layout (`src/`,9 包 + 根 main)

分层(无环):`base ← paths ← {profiles, runner, syswin} ← backend ← scheduler ← main/cli`;`syswin ← pool ← scheduler`。

- `main.go` — 入口 + panic 兜底
- `cli.go` — `Dispatch` 子命令解析与路由(`<profile>` / list / which / export / install / models / run / resume / watch / pool)
- `task.go` — 任务调度命令:supervisor 主循环、通知、watch、pool
- `base/` — 平台/网络/JSON 原语:`platform.go`(IsWindows)、`run.go`(`ExitCodeErr` + `RunOrExit`)、`jsonorder.go`(保序 JSON)、`httpsfetch.go`(最小 HTTPS GET,无 net/http)
- `paths/` — `paths.go`:ExeRealPath / ExeDir
- `profiles/` — `profiles.go`(读 profiles.json + profile 解析)、`settings.go` + `settings.template.json`(go:embed 模板 + 占位符渲染)
- `runner/` — `exec.go`(调用 claude:settings 写普通临时文件 `--settings <路径>`,**argv 里没有 token**,退出后删除;`ResolveCommand`/`SpawnStream` 通用流式进程层)、`usagelog.go`(headless 统计)、`profile.go`(机器托管 profile 解析)
- `backend/` — 三 CLI 适配器(claude/codebuddy/cursor):参数契约、stdin 正文、失败分类
- `pool/` — 文件任务池:task 加载、state.json 原子写、events.jsonl、supervisor 锁
- `scheduler/` — 确定性调度:候选过滤/排序、运行时额度覆盖、有限重试、`Clock` 抽象
- `openrouter/` — OpenRouter 公开模型目录 → 低价清单(`cccc models list`)
- `syswin/` — Windows 集成:`install.go`(符号链接 + PATH + reg* 原语)、`process.go`(进程存活判定)
- `*_test.go` — 与被测主体同包目录;根目录 `it_*.go` 是依赖 `Dispatch`/`cmd*` 内部符号的集成层。包→职责速查:`src/sourceMap.md`

## Conventions

- 用户项目级 CLAUDE.md 优先级高于本文件;用户全局 CLAUDE.md 见 `C:\Users\yg\.claude\CLAUDE.md`。
- 已知坑查 `~/.claude/windows-pitfalls.md`(Windows / PowerShell / subprocess / PATH 相关)。
- 改完 src 目录的源码必须编译(`dst/cccc.exe`)。
- 注释必须与代码同步:实现换了方案,同批改掉引用旧方案的注释。
- 改了功能，同步更新 `Readme.md`(sync-to-github-release.ps1 除外)。
- 改了架构，同步更新 `docs/archive.md`。
