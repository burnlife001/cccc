## 适合谁：
- 希望自由切换模型和 apikey
- 能接受把 apikey 明文存在本机配置文件里

> **安全边界**：本版本已删除全部加密功能。`profiles.json` 里的 token 是**明文**，
> 没有主密码、DPAPI、kdbx、公共机闸门或粉碎删除。能读这个文件的人就能拿到
> apikey。公共机 / 多人共用电脑请勿使用本工具，或自行用磁盘加密保护该文件。

---

## 前置环境:
- 推荐：下载 Release 里的 `cccc-windows-amd64.zip`，解压运行 `install.ps1`（无需 Go、无需 clone）
- 自行构建（开发者）：Go 1.26+

---

## 快速开始

### 方式 A：下载安装（推荐）

1. 到 Gitee Releases 下载最新 `cccc-windows-amd64.zip` 并解压到任意目录（下面称「解压目录」）。
2. 双击解压目录里的 `install.ps1`（或 `pwsh -NoProfile -ExecutionPolicy Bypass -File install.ps1`）：
   - 在 `~\.local\bin\cccc.exe` 建符号链接，指向**解压目录**的 `cccc.exe`（解压目录不能删，链接随它而变）
   - 在**解压目录**生成 `profiles.json` / `scheduler.json` 模板（与实体 exe 同目录；程序只从这里读配置）
   - 追加 `~\.local\bin` 到用户 PATH
3. 编辑**解压目录**里的 `profiles.json`，填入你的 token / base_url / 模型。
4. 新开终端调用：
   ```bash
   cccc list
   cccc <profile> -p "say hello"
   ```

### 方式 B：自行构建（开发者）

1. clone 本仓库。
2. 构建：
   ```bash
   go build -o dst/cccc.exe ./src
   ```
3. 复制 `dst/profiles.templae.json` 为 `dst/profiles.json`，填入 token。
4. 安装（符号链接到 `~/.local/bin`、加 PATH）：
   ```bash
   ./dst/cccc.exe install
   ```

---

## profiles.json

位置：`<exeDir>/profiles.json`。`<exeDir>` = 实体 exe 所在目录：zip 安装时是解压目录，
自行构建时是 `dst/`；经符号链接调用也会解析到实体目录。可用 `CCC_PROFILES_PATH`
覆盖，相对路径按 exe 所在目录解析。文件不入库（见 `.gitignore`）。

```json
{
  "providers": [
    {
      "title": "openrouter",
      "base_url": "https://openrouter.ai/api",
      "token": "sk-or-...",
      "profiles": [
        {
          "name": "openrouter_qwen",
          "model": "qwen/qwen3.8-27b",
          "haiku": "可选三档覆盖",
          "sonnet": "可选三档覆盖",
          "opus": "可选三档覆盖",
          "price": "0.05, 0.5",
          "context": "262K/32K"
        }
      ]
    }
  ]
}
```

- `name` / `model` 必填；`haiku` / `sonnet` / `opus` 缺省回落 `model`。
- `price` / `context` 只用于 `cccc list` 展示。
- 同一个 provider 下的 profile 共用 `token` 和 `base_url`。
- 同名 profile 取文件中第一个。

---

## 命令

| 命令 | 作用 |
|---|---|
| `cccc <profile> [args...]` | 用该 profile 启动交互式 claude |
| `cccc <profile> -p "task"` | headless 单次调用 |
| `cccc list [--tsv]` | 列出 profile（表格 / TSV） |
| `cccc which <profile>` | 打印将要执行的命令行（settings 路径已脱敏） |
| `cccc export [--raw] <profile>` | 输出渲染后的 settings JSON（默认脱敏 token） |
| `cccc install` | 安装链接 / PATH（Windows） |
| `cccc models list --out <path>` | 拉取 OpenRouter 低价模型清单 |
| `cccc run <task.md> [--quiet] [--backend a,b]` | 按调度器执行一份任务书（`--backend` 也可写路由名，如 `cc-minimax`） |
| `cccc resume <task-id> [--wait\|--no-wait] [--quiet]` | 接管既有任务（崩溃恢复 / 额度刷新接续） |
| `cccc watch <task-id> [--follow-output]` | 只读跟随任务事件 |
| `cccc pool run <dir> [--pattern '*.task.md'] [--quiet]` | 按文件名顺序串行跑一批任务 |
| `cccc research_codes "<prompt>" [--quiet] [--backend a,b]` | 只读代码调研，prompt 直接来自 argv（无需 task.md） |
| `cccc version` | 版本 |

启动 claude 时 settings JSON 写入临时文件，以 `--settings <路径>` 传入，argv 里没有 token；
子进程退出后临时文件删除。

---

## 多 CLI 任务调度

以 `task.md` 为入口，在 Claude Code、CodeBuddy CLI、Cursor CLI 之间按额度与刷新时间
调度**非交互**任务。任务书正文就是完整 prompt，工作目录默认文件所在目录。

- 路线 / 额度人工维护在 `<exeDir>/scheduler.json`（模板 `dst/scheduler.template.json`；zip 安装时 `<exeDir>` 是解压目录）；
  运行时错误写 `<exeDir>/runs/quota-state.json` 覆盖，**永不修改** `scheduler.json`。

### scheduler.json 字段

每条路线一个对象，`name`、`model` 必填；`backend`、`account` 可省略：

| 字段 | 必填 | 说明 |
|---|---|---|
| `name` | 是 | 路线名，全局唯一；同时用于推导 `backend` |
| `backend` | 否 | `claude` / `codebuddy` / `cursor`；省略时按名字前缀推导 |
| `account` | 否 | 额度账户；省略时等于 `backend` |
| `claude_profile` | claude 路线必填 | `claude` 后端的 profile 名 |
| `model` | 是 | 传给后端的模型 id |
| `priority` | 否 | 16 级，0 最高 15 最低，缺省 15 |
| `quota` | 否 | `{"remaining": n, "reset_at": "..."}`，人工维护的剩余额度 |

`backend` 推导规则（大小写不敏感）：`cc-` → `claude`，`cb-` → `codebuddy`，
`cur-` → `cursor`。显式写出的 `backend` / `account` 永远优先于推导。因此最小写法：

```json
{"name":"cb-glm","model":"glm-5.3-flash","priority":0}
```

等价于 `backend`、`account` 都为 `codebuddy`。前缀推导不出且未显式写 `backend`
时会报错 `backend is required (or use a cc-/cb-/cur- name prefix)`。

`--backend` 的取值既可以是后端类型（`claude` / `codebuddy` / `cursor`），也可以是
`scheduler.json` 里的路由名（如 `cc-minimax`），大小写不敏感；多个值用逗号分隔。
全部取值都不存在时报用法错误（退出码 `2`），不会写成 `blocked`；部分不存在时
忽略未知值继续。

### 候选排序

`priority` 相同**不报错**，也不会按文件里的书写顺序决定。比较逐级进行，结果确定：

1. 已知有额度（`remaining > 0`）的路由整组排在「额度未知」组之前；
2. `priority` 升序：`0` 最高、`15` 最低，缺省 `15`；
3. `remaining` 降序：剩余多的在前，额度未知视为 `-1`；
4. `name` 字典序升序 —— **同优先级即按路由名排序**。

路由名强制唯一（重复 `name` 会报 `duplicate route name`），所以第 4 级必定分出先后，
数组下标与文件位置从不参与排序。想要明确的先后关系，请给不同的 `priority`；
`priority` 只校验落在 `0..15`，重复值合法。

- 每次运行在 `<exeDir>/runs/<task-id>/` 下写 `state.json`、`events.jsonl`、
  `attempt-N.stdout.log` / `attempt-N.stderr.log`（子进程输出**实时**落盘）。
- 状态机：`pending → claimed → running → awaiting_review|blocked|failed`，
  外加 `waiting_quota`（额度耗尽，等到 `wait_until`）。子进程退出只到
  `awaiting_review`，验收归主 agent。
- 退出码：`0`=awaiting_review，`2`=用法错误，`3`=blocked，`4`=failed，
  `5`=waiting_quota，`6`=recovery_needed（锁被存活进程持有或恢复依据不足）。
- 实际执行尝试最多 3 次（每次 spawn 计一次）；transient 失败同路线退避 5s/20s；
  quota/auth 排除整个账户立即换路；等待额度刷新不计尝试，`run` 到点不盲睡，
  由 `resume --wait` 接续。
- agent 唤醒路径是常驻命令本身：`run --quiet` / `resume --wait` / `watch`
  每条事件一行 `[event] <json>`；`scheduler.json` 的 `notify.argv` 只是可选
  外部通知（stdin 收单条事件 JSON），失败会在恢复时按序补发。
- 终端人读输出按后端区分：Claude / CodeBuddy 每条 assistant 事件是一条完整
  独立的消息，原样打印一行；Cursor（`--stream-partial-output`）的分片带
  `timestamp_ms`，累计快照由 `model_call_id` 或缺失 `timestamp_ms` 识别。
  分片原样拼接，快照按累计前缀去重；每条消息以快照收尾，无尾换行时补消息分隔
  （不逐词换行、不重复全文）。`--quiet` 只输出 `[event]` 事件行。
- token 不进 argv / 事件 / 日志：Claude 用临时 settings 文件，Cursor 用
  `CURSOR_API_KEY` 或已登录态，CodeBuddy 用已有登录态。

**限制**：首版关闭终端即终止 supervisor（不迁移进行中的交互会话）；agent 侧用
Monitor / 后台运行保持进程常驻。

---

## 代码调研 research_codes

把问题直接交给调度器跑只读代码调研，不必先写 `task.md`：

```bash
cccc research_codes "找出 Dispatch 的路由分支，给出文件与行号"
cccc research_codes "scheduler 的候选排序规则是什么" --quiet --backend cc-minimax
```

- prompt 是唯一必填位置参数；`--quiet` 只输出 `[event]` 行，`--backend` 与 `run` 同义。
- 任务正文自动前置固定约束：统一用 `codebase-memory-mcp` 的 `search_graph` /
  `search_code` 查代码，只读不改文件，结论附 `file:line` 证据，不确定就直说。
- 工作目录 = 调用时的 cwd；不生成任务文件。每次调用生成新 task-id，并在 stderr
  打印 `cccc: research task <id>`，可用 `cccc watch <id>` 跟随、`cccc resume <id>` 接续。
- 调度、事件、attempt 日志、额度与退出码完全复用「多 CLI 任务调度」：`0`=
  awaiting_review（**不等于验收通过**），`2`=用法错误，`3`=blocked，`4`=failed，
  `5`=waiting_quota，`6`=recovery_needed。
- 也接受函数式写法：`cccc 'research_codes("prompt")'`。

---

## 管理 profile

`profiles.json` 是普通 JSON，直接用编辑器改即可，改完 `cccc list` 立即可见。
`scripts/02.cccc_settings.ps1`（交互菜单）可以把某个 profile 的 settings 合并写入
`~/.claude/settings.json`。

---

## OpenRouter 低价模型清单

`scripts/01.cccc_manager.ps1` 菜单 3 调用 `cccc models list` 生成
`scripts/openrouter-models.md`（按输入价升序，上下文 ≥256K）。把想要的模型 id
手工填进 `profiles.json` 的 `providers[].profiles[]`。

---

## 调用统计日志（headless）

`cccc <profile> -p "..."` 结束后追加一条统计记录：

- **位置**：`dst/logs/yyyy-mm-dd/provider-modelID.log`（日期分目录、供应商-模型分文件，JSONL）
- **字段**：`time`、`provider`、`profile`、`model`、`input_tokens` / `output_tokens` /
  `cache_read_tokens` / `cache_creation_tokens` / `total_tokens`、`mtks`、`duration_ms`
- **不记录**：IP、prompt 内容、apikey
- **开关**：`CCC_USAGE_LOG=0` 关闭
- **best-effort**：日志写失败只 warn，不影响调用结果
