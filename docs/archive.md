# cccc 架构 — 明文 profile 版

> Go / PS1 / 文档三侧唯一技术事实源。用户向说明见仓库根 `Readme.md`。

## 0. 总览

`cccc` 是 Windows 单 exe 的 Claude Code 启动器：

```
profiles.json (明文)  →  模板渲染 settings JSON  →  临时文件  →  claude --settings <路径>
```

没有加密、主密码、DPAPI、kdbx、公共机闸门、粉碎或受限 ACL。
token 以明文存放在 `<exeDir>/profiles.json`，这是本项目的明确取舍。

## 1. 包布局(`src/`)

| 包 | 职责 |
|---|---|
| `main` / `cli.go` | 入口与命令分发；`list` / `which` / `export` / `<profile>` / `install` / `models` / `run` / `resume` / `watch` / `pool` / `research_codes` |
| `main` / `task.go` | 任务调度命令：supervisor 主循环、通知、watch、pool |
| `main` / `research.go` | 代码调研命令 `research_codes`：包装 prompt 为只读调研任务，复用 `supervise` |
| `profiles` | 读 `profiles.json`；profile 解析；settings 模板加载与占位符渲染 |
| `runner` | 查找 claude、组装参数、写临时 settings 文件、spawn、解析 stream-json、调用统计；`ResolveCommand` / `SpawnStream` 通用流式进程层（`os/exec` 只在此包） |
| `backend` | 三 CLI 适配器（claude / codebuddy / cursor）：参数契约、stdin 正文、失败分类（`result.is_error` + 错误文本，不凭退出码） |
| `pool` | 文件任务池：task 加载、state.json 原子写、events.jsonl 序号事件、supervisor 锁 |
| `scheduler` | 确定性调度：候选过滤/排序、运行时额度覆盖、有限重试、`Clock` 抽象 |
| `paths` | exe 真实路径、exe 目录 |
| `syswin` | `install` 的符号链接 / 用户 PATH / 注册表原语；进程存活判定（PID 复用防护） |
| `openrouter` | OpenRouter 模型目录 → 低价清单 `.md` |
| `base` | 平台判定、统一错误出口、保序 JSON、最小 HTTPS GET |
| `internal/testkit` | 已删除 |

依赖方向：`base ← paths ← {profiles, runner, syswin} ← backend ← scheduler ← main/cli`；
`syswin ← pool ← scheduler`。无环。

## 2. profiles.json

位置：`CCC_PROFILES_PATH`（相对路径按 `<exeDir>` 解析）；未设置时
`<exeDir>/profiles.json`。示例见 `dst/profiles.templae.json`（zip 包内改名为
`profiles.example.json`）。`<exeDir>` = 实体 exe 所在目录：zip 安装时是解压目录，
自行构建时是 `dst/`。

```json
{
  "providers": [
    {
      "title": "openrouter",
      "base_url": "https://openrouter.ai/api",
      "token": "sk-or-...",
      "profiles": [
        {"name": "p1", "model": "vendor/model", "haiku": "", "sonnet": "", "opus": "",
         "price": "0.05, 0.5", "context": "262K/32K"}
      ]
    }
  ]
}
```

- `name` + `model` 非空才算合法 profile；非法项在 list/resolve 时跳过。
- `haiku` / `sonnet` / `opus` 缺省回落 `model`。
- 同一 provider 的所有 profile 共用 `token` / `base_url`。
- 同名 profile 取文件中第一个；列表顺序 = 文件顺序。
- `LoadProfileParts` 在 provider `token` 为空时直接报错。

## 3. settings 渲染

- 模板 = `src/profiles/settings.template.json`（`go:embed` 进 exe）；
  `<exeDir>/settings.template.json` 存在则优先，解析失败直接报错（不静默回退）。
- 占位符：`${TOKEN}` `${BASE_URL}` `${MODEL}` `${HAIKU}` `${SONNET}` `${OPUS}`；
  未解析的 `${...}` → 报错，不产出半成品。
- 渲染结果不含 `current_Model_Provider`（运行路径不需要；`export` 只输出模板内容）。

## 4. 启动路径

`cmdProfile`：

1. `profiles.ResolveProfileWithMeta` → settings 字节 + provider/model 元数据。
2. 交互 / headless 分支：
   - `cccc <profile>` / `--print` 透传 → `runner.SpawnInherit`；
   - `-p` → `runner.SpawnHeadless`（stream-json，回写纯文本 + 统计日志）。

settings 注入：`PrepareSettingsArg` 写 `os.CreateTemp` 临时文件（0600），
以 `--settings <路径>` 传给 claude；spawn 失败 / 正常退出 / 非零退出 / panic
都会删除临时文件。argv 里只有路径，没有 token。

## 5. 命令与退出码

| 命令 | 说明 |
|---|---|
| `cccc <profile> [args...]` | 交互启动 |
| `cccc <profile> -p "..."` | headless 单次 |
| `cccc list [--tsv]` | 列表；读不出 profiles.json → exit 1 |
| `cccc which <profile>` | 打印命令行（settings 路径脱敏） |
| `cccc export [--raw] <profile>` | 输出 settings JSON（默认 token 脱敏） |
| `cccc install` | 链接 / PATH |
| `cccc models list --out <path>` | 生成 OpenRouter 清单 |
| `cccc run <task.md> [--quiet] [--backend a,b]` | 新建任务并执行（非终态已存在 → 6；终态 → 开新一代） |
| `cccc resume <task-id> [--wait\|--no-wait] [--quiet]` | 接管任务；锁存活 → 6；waiting_quota 到点接续 |
| `cccc watch <task-id> [--follow-output]` | 只读跟随事件，终态或 waiting_quota 停止 |
| `cccc pool run <dir> [--pattern] [--quiet]` | 串行跑一批；遇 blocked/failed/waiting_quota/recovery_needed 停止 |
| `cccc research_codes "<prompt>" [--quiet] [--backend a,b]` | 只读代码调研；prompt 来自 argv，构造内存任务后走 `supervise` |
| `cccc version` / `help` | — |

`base.RunOrExit`：普通错误 exit 1；`ErrProfileNotFound` exit 3；`ExitCodeErr` 透传。
用法错误 exit 2；子进程退出码原样透传。

任务调度退出码：`0`=awaiting_review，`2`=用法错误，`3`=blocked，`4`=failed，
`5`=waiting_quota，`6`=recovery_needed。

## 5.1 任务调度(run/resume/watch/pool)

- **数据源**：`<exeDir>/scheduler.json`（路线 + 人工额度 + notify，示例
  `dst/scheduler.template.json`）；运行时覆盖 `<exeDir>/runs/quota-state.json`
  （按账户 `{remaining, reset_at, reason}`，原子替换，`now >= reset_at` 自动失效，
  quota 覆盖继承路线配置的 reset_at；**永不修改** `scheduler.json`）。
- **运行目录**：`<exeDir>/runs/<task-id>/`（任务 ID = 规范化绝对路径 SHA-256
  前 12 位十六进制）：`state.json`（临时文件 + Sync + Rename 原子替换）、
  `events.jsonl`（序号单调，Append 先落盘再返回）、`attempt-N.stdout.log` /
  `attempt-N.stderr.log`（实时写入）、`supervisor.lock`（PID + 进程启动时间，
  `O_CREATE|O_EXCL`；持有者存活 → 第二个 supervisor 退出 6；已死 → 接管并记
  `interrupted`；启动时间不符 = PID 复用判死）。
- **状态机**：`pending → claimed → running → awaiting_review|blocked|failed`；
  `running ⇄ waiting_quota`（`wait_until` 到点由 `resume --wait` 接续）；
  终态 → `claimed` 开新一代（attempt / 事件序号继续）。子进程退出只到
  `awaiting_review`，验收归主 agent。
- **后端契约**：任务书正文走 stdin（200KB 不进 argv；codebuddy 2.185.0 /
  cursor-agent 2026.11.17 实测支持）；Claude 复用 settings 临时文件（模板缺
  `defaultMode: bypassPermissions` 时追加 `--dangerously-skip-permissions`）；
  CodeBuddy `--permission-mode bypassPermissions`；Cursor `--trust --force` +
  `%LOCALAPPDATA%/cursor-agent/agent.cmd` 官方回退（禁止 cursor GUI）+ 净 env
  （MSYSTEM/EXEPATH/SHELL）。失败分类以最后一条 `result` 事件的 `is_error` +
  错误文本为准：quota(429 额度/402) / auth(401/403) / transient(429 限流/529)
  / other。
- **assistant 文本语义**（`backend.AssistantTextMode`，人读输出的去重口径）：
  - `AssistantTextWhole`（claude / codebuddy，默认）：每条 assistant 事件是一条
    **完整独立**的消息，原样打印一行；两条同文消息是两次真实输出，不去重。
  - `AssistantTextIncremental`（cursor，`--stream-partial-output`）：分片带
    `timestamp_ms` 且无 `model_call_id`；中间累计快照带 `model_call_id`，最终
    快照缺省 `timestamp_ms`。分片原样拼接；仅对快照按累计前缀去重，快照之后的
    第一条分片视为新消息。不得靠前缀猜测分片类型（重复/前缀相似分片均合法）。
    每条消息以累计快照收尾；快照无尾换行时补消息分隔，失配则完整打印以避免
    静默丢文本。`Finish` 还会处理尾部合法但无换行的 JSON。`--quiet` 不挂人读输出，
    终端只有 `[event]` 事件行。
- **调度**：候选 = backend 白名单 → 排除覆盖封禁账户 → 排除 remaining==0 未到期；
  已知可用(remaining>0)优先，同组 priority 升序（0 最高） → remaining 降序 → name 升序；
  未知额度只在没有已知可用候选时启用。尝试上限 3 次（每次 spawn 计一次）；
  transient 同路线退避 5s/20s；quota/auth 排除整个账户立即换路；无候选 →
  `waiting_quota`（最早刷新点，退出 5，不前台盲睡）或 `blocked`（退出 3）。
  时间全部经 `Clock` 接口（测试 fake clock）。
- **通知**：`scheduler.json` 的可信 `notify.argv`（字符串数组，不经 shell）
  经 stdin 收单条事件 JSON；事件先落盘再通知；失败保序暂停、
  `last_notified_seq` 不前移，resume 时补发 `seq > last_notified_seq`。
  agent 唤醒路径是常驻命令本身（`run --quiet` / `resume --wait` / `watch`
  每条事件一行 `[event] <json>`），notify 只是可选外部通知。
- **限制**：关闭终端即终止 supervisor；不迁移进行中的交互会话；无并发 worker /
  常驻服务 / `--detach`。

## 6. 环境变量

只读进程环境，不装载任何 `.env` 文件。已知变量：

- `CCC_PROFILES_PATH`：覆盖 profiles.json 位置（相对路径按 exeDir 解析）
- `CCC_CLAUDE`：覆盖 claude 可执行文件位置
- `CCC_PROFILE`：机器托管调用的 profile 注入（最高优先级）
- `CCC_USAGE_LOG=0`：关闭 headless 统计日志

## 7. 安全边界

- `profiles.json` 是**明文**：同用户 / 拿到文件的人可直接读取 token。
- 临时 settings 文件是明文，仅靠系统临时目录权限；进程被强杀可能残留。
- 无粉碎：删除 `profiles.json` 后，文件系统 / 备份 / 卷影副本仍可能保留内容。
- 需要保密时：用 BitLocker / EFS 等磁盘加密，或改用外部密钥管理；本工具不提供。

## 8. 变更记录

### 2026-12-12 · 代码调研命令 research_codes

- 新增 `src/research.go` 与 `cccc research_codes "<prompt>" [--quiet] [--backend a,b]`：
  prompt 直接来自 argv，前置只读调研约束（统一用 codebase-memory-mcp 的
  `search_graph` / `search_code`，结论附 `file:line` 证据），构造内存 `pool.Task`
  后复用 `supervise`；不落 task.md，工作目录取调用时 cwd。
- 每次调用按时间戳生成新 task-id 并在 stderr 打印，避免同一问题被上次未验收
  任务挡住；`--backend` 全未知时与 `run` 一样先报用法错误，不建 run 目录。
- 兼容函数式写法 `cccc 'research_codes("prompt")'`；帮助文本同步。

### 2026-11-29 · 人读输出去重 + 白名单分隔符归一

- 新增 `backend.AssistantTextMode`：`AssistantTextWhole`（claude / codebuddy，
  每条事件一条完整消息，不去重）与 `AssistantTextIncremental`（cursor，
  分片 + 累计快照，按累计前缀去重）。`src/task.go` 的 `streamDisplay` 按模式
  分别处理；`--quiet` 行为不变（只输出 `[event]` 事件行）。
- `runner.PathHasPrefix` 两边先 `filepath.Clean`：Windows 下正斜杠与反斜杠
  是同一分隔符，`CCC_CLAUDE=D:/tmp/x/claude.exe` 不再被白名单误拒。
- supervisor 锁接管后先记录 `interrupted`，再检查旧 child；即使 child 存活、
  resume 以 6 拒绝，也保留崩溃诊断，且不会重复启动 child。

### 2026-11-29 · 多 CLI 任务调度

- 新增 `run` / `resume` / `watch` / `pool` 命令与 `src/backend`、`src/pool`、
  `src/scheduler` 三包；`runner` 增加 `ResolveCommand` / `SpawnStream` 通用
  流式进程层（stdin 支持，`os/exec` 仍只在 runner）。
- 新数据源：`<exeDir>/scheduler.json`（人工路线/额度）与 `<exeDir>/runs/`
  （状态/事件/attempt 日志/quota-state.json 覆盖）。

### 2026-11-08 · 删除右键菜单 / .env / modelPicker

- 删除 `src/syswin/rightmenu.go` 与安装时的右键菜单写入；注册表旧条目不再由 cccc 管理。
- 删除 `.env` 机制：`LoadDotEnv`、`CURRENT_MODEL` 持久化、`cccc last` 子命令，
  以及机器托管 profile 解析里的 `CURRENT_MODEL` 回退。状态只存在于 `profiles.json`。
- 删除 settings 模板里的 `modelPicker` 块、openrouter 特判与 `IsOpenRouter`。
- PowerShell 脚本同步删除 `.env` 读写助手与启动回填逻辑。

### 2026-11-08 · 删除全部加密功能

- 删除 `src/cred`、`src/kdbx`、`src/kdbxedit`、`src/secure`、`src/statemachine`、
  `src/internal/testkit` 与 `src/base/dpapi.go`。
- 删除 `ccc cred` / `ccc kdbx` / `ccc publicMachine` / `ccc setMode` /
  `ccc filePulverizer` 命令与对应测试、PS 菜单、`docs/安全切换逻辑.md`。
- 数据源改为 `<exeDir>/profiles.json`（明文）；settings 渲染逻辑移入
  `src/profiles`。
- 依赖收敛为标准库（`go.sum` 清空）。

### 2026-11-04 · src 拆包重构

扁平 22 文件 → 10 子包（历史）。
