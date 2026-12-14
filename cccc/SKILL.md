---
name: cccc
description: Use when operating the cccc CLI (Windows Go tool, NOT the older ccc) — launching Claude Code with a profiles.json profile, scheduling unattended tasks across claude/codebuddy/cursor CLIs, or running read-only code research via research_codes. Triggers: cccc, cccc run/resume/watch/pool, research_codes, 代码调研, task.md, task-id, scheduler.json, awaiting_review, 模型切换, 任务调度, 额度换路.
---

# cccc 操作

Windows 单 exe Go CLI。在仓库根目录（含 `src/`、`dst/`、`scripts/` 的那一层）构建 `go build -o dst/cccc.exe ./src`，安装链接 `~/.local/bin/cccc.exe`。
事实源：仓库 `docs/archive.md`（架构）、`Readme.md`（用法）。

## 三种用法

1. **profile 启动**：`cccc <profile> [-p "prompt"] [claude args...]` — 把 profiles.json 的 token/base_url/模型渲染成临时 settings 注入 claude。配套：`list` / `which <profile>` / `export <profile>` / `install` / `models list`。
2. **任务调度**：task.md 全文即 prompt，在 claude / codebuddy / cursor 间按额度与优先级调度**非交互**任务。
3. **代码调研**：`cccc research_codes "<prompt>" [--quiet] [--backend a,b]` — prompt 直接来自 argv，无需 task.md；只读调研，复用同一套调度器。

## 任务调度命令

| 命令 | 说明 |
|---|---|
| `cccc run <task.md> [--quiet] [--backend a,b]` | 新建执行；任务已非终态 → 6，改用 resume |
| `cccc resume <task-id> [--wait\|--no-wait] [--quiet]` | 接管/恢复；锁被存活 supervisor 持有 → 6；上一 child 仍存活 → 6（不得起第二个 child） |
| `cccc watch <task-id> [--follow-output]` | 只读跟随事件，终态或 waiting_quota 停 |
| `cccc pool run <dir> [--pattern '*.task.md'] [--quiet]` | 按文件名串行批量；遇非 0 即停并以该码退出 |

退出码：`0`=awaiting_review `2`=用法错误 `3`=blocked `4`=failed `5`=waiting_quota `6`=recovery_needed。

## 代码调研命令

| 命令 | 说明 |
|---|---|
| `cccc research_codes "<prompt>" [--quiet] [--backend a,b]` | 只读代码调研；prompt 来自 argv，工作目录 = cwd，不落 task.md |

- 任务正文前置固定约束：统一用 `codebase-memory-mcp` 的 `search_graph` / `search_code` 查代码  （必要时 `get_file_outline` / `get_code_snippet`），只读不改文件，结论附 `file:line` 证据，  不确定就直说。禁止按文件全量 grep/read。
- stderr 打印 `cccc: research task <id>`；`cccc watch <id>` 跟随，`cccc resume <id>` 接续。
  每次调用生成新 id，同一问题可重复跑。
- 退出码与 `run` 相同：`0`=awaiting_review（退出 0 ≠ 验收通过）`2`=用法错误 `3`=blocked
  `4`=failed `5`=waiting_quota `6`=recovery_needed。
- 函数式写法等价：`cccc 'research_codes("prompt")'`。
- 调研输出500字以内，结果清晰
- `--backend` 全未知 → 退出 2，不建 run 目录。

## 关键规则

- 子进程退出只到 `awaiting_review`——**退出 0 ≠ 验收通过**，验收归主 agent。
- agent 唤醒路径 = 常驻命令本身：Monitor/后台跑 `run --quiet` / `resume --wait` / `watch`，每条事件一行 `[event] <json>`。**不要轮询 state.json**。
- task-id = 规范化绝对路径（Windows 小写）SHA-256 前 12 位。运行目录 `<exeDir>/runs/<task-id>/`：`state.json`、`events.jsonl`、`attempt-N.stdout.log`（实时落盘）、`supervisor.lock`（PID+启动时间）。
- 路线/额度人工维护在 `<exeDir>/scheduler.json`（模板 `dst/scheduler.template.json`）；运行时覆盖写 `runs/quota-state.json`，**永不改 scheduler.json**。
- `notify.argv` 只是可选外部通知（argv 直执行、stdin 收单条事件 JSON）；失败保序暂停，resume 时补发 `seq > last_notified_seq`，不重复。
- 任务书正文走 **stdin**，不进 argv；Claude token 走临时 settings 文件（argv 只有路径）。
- 额度耗尽 → waiting_quota（退出 5，**不前台盲睡**）；到点 `resume --wait` 接续。尝试上限 3 次；quota/auth 排除整个账户立即换路；transient 退避 5s/20s。
- 人读输出：claude/codebuddy 每条 assistant 消息一行；cursor（--stream-partial-output）分片+累计快照**已去重**。`--quiet` 只有事件行。

## 常见错误

| 错误 | 后果 / 正确做法 |
|---|---|
| 对非终态任务再 `run` | 退出 6 → 用 `resume` |
| 强杀 supervisor 后立即 resume，旧 child 还活着 | 退出 6 → 先按 **PID**（核对启动时间）结束旧 child，禁按进程名批量 kill |
| 把 awaiting_review 当"任务通过" | 只代表子进程成功退出；交付物需主 agent 验收 |
| 轮询 state.json 等结果 | 用 `watch` / 后台 `run --quiet` 的事件行 |
| 手改 runs/ 下的 state.json | 状态机由持锁 supervisor 独占写；恢复依据不足会退出 6 |
| 改完 src 不编译 | 必须 `go build -o dst/cccc.exe ./src`；全量验证 `go test -count=1 ./... && go vet ./...` |
