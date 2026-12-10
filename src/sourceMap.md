# src/ 包地图

一眼定位：改哪个功能 → 去哪个包；写哪个测试 → 放哪个目录。

## 分层（无环，箭头 = 依赖方向）

```
main/cli → runner ─┐
        ↘ syswin ──┤
         openrouter┤
          profiles ┴→ paths → base
main → backend → scheduler → {pool, runner}
                 pool → syswin
```

`base ← paths ← {profiles, runner, syswin} ← backend ← scheduler ← main/cli`；
`syswin ← pool ← scheduler`。

## 包 → 职责 → 关键文件

| 包 | 干什么 | 关键文件 |
|---|---|---|
| 根 `main` | 入口 + 子命令路由 + 任务 supervisor | `main.go`、`cli.go`、`task.go` |
| `base/` | 平台/网络/JSON/错误出口（无业务） | `platform.go`、`run.go`、`jsonorder.go`、`httpsfetch.go` |
| `paths/` | exe 真实路径 / exe 目录 | `paths.go` |
| `profiles/` | 读明文 `profiles.json` + settings 模板渲染 | `profiles.go`、`settings.go`、`settings.template.json` |
| `runner/` | 拉起子进程（argv 无 token）+ 通用流式进程层 + usagelog | `exec.go`、`usagelog.go`、`profile.go` |
| `backend/` | 三 CLI 适配器（claude/codebuddy/cursor）+ 失败分类 | `backend.go`、`claude.go`、`codebuddy.go`、`cursor.go`、`classify.go` |
| `pool/` | 文件任务池：任务/状态/事件/锁 | `task.go`、`store.go`、`events.go`、`lock.go` |
| `scheduler/` | 确定性调度：选路/额度覆盖/重试/时钟 | `scheduler.go`、`policy.go`、`quota.go`、`clock.go` |
| `openrouter/` | OpenRouter 公开模型目录 → 低价清单 | `openrouter.go` |
| `syswin/` | 安装：符号链接 + 用户 PATH；进程存活判定 | `install.go`、`process.go` |

## 测试归位规则

| 文件模式 | 位置 | 含义 |
|---|---|---|
| `it_*.go` | `src/` 根 | **集成层**：依赖 `Dispatch`/`cmd*` 内部符号 |
| 其余 `*_test.go` | 与被测主体同包 | 包级单元/契约测试 |

新测试先问一句：**被测符号在哪个包？** 在 `cli.go` 内部 → 根目录 `it_` 前缀；在别的包 → 进那个包。

## 数据源

- `<exeDir>/profiles.json`（明文）—— profile/token 唯一来源。
- `<exeDir>/scheduler.json` —— 任务调度路线与人工额度（运行时覆盖写
  `<exeDir>/runs/quota-state.json`，永不回写 scheduler.json）。
- `<exeDir>/runs/<task-id>/` —— 任务状态、事件、attempt 日志、supervisor 锁。
