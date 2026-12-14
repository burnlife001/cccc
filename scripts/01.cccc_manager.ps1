# 01.cccc_manager.ps1 — cccc 管理菜单
#
# 菜单:
#   1. 安装到 "~\.local\bin\cccc.exe"(符号链接)→ Go 侧 `cccc install`
#   2. 安装全局技能 cccc(junction → 仓库内 cccc/)→ ~/.claude/skills 与 ~/.codebuddy/skills
#   3. 拉取模型清单(按输入价 in 升序,只保留上下文 ≥256K 的模型)
#      → <脚本目录>\openrouter-models.md
#
# 清单只是参考:把想要的 model id 手工填进 <exeDir>/profiles.json 的
# providers[].profiles[] 即可(明文配置,没有 kdbx/凭据写入)。
#
# 数据源与格式化全部走 Go 侧:`cccc install` / `cccc models list --out <md>`。
#
# 用法:  pwsh -NoProfile -ExecutionPolicy Bypass -File 01.cccc_manager.ps1
[CmdletBinding()]
param(
    [string]$CccExe = '',   # 默认: <ScriptDir>\..\dst\cccc.exe (不存在走 PATH)
    [string]$MdPath = ''    # 清单路径;默认 <ScriptDir>\openrouter-models.md
)

$ErrorActionPreference = "Stop"
# 双向 UTF-8: 输出给原生进程的管道 + 读取原生进程的 stdout
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
try { [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch { }

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path

# 公共工具: cccc.exe 定位 / 错误退出。
. (Join-Path $PSScriptRoot 'cccc_common.ps1')

function Get-MdFilePath {
    if ($MdPath -ne '') { return $MdPath }
    return (Join-Path $ScriptDir 'openrouter-models.md')
}

function Invoke-PullModels {
    $exe = Get-CccExe -CccExe $CccExe -Require
    $mdPath = Get-MdFilePath
    Write-Host "正在拉取 OpenRouter 模型清单 (按输入价 in 升序, 上下文 >=256K) ..." -ForegroundColor Cyan
    Write-Host ""

    $res = Invoke-Ccc -Command @('models', 'list', '--out', $mdPath) -RedirectStderr -Exe $exe
    if ($res.Rc -ne 0) {
        Write-Host "拉取失败 (exit=$($res.Rc)):" -ForegroundColor Red
        if ($res.ErrText) { Write-Host $res.ErrText -ForegroundColor Red }
        else { $res.Out | ForEach-Object { Write-Host "  $_" } }
        return
    }
    if ($res.Out) { $res.Out | ForEach-Object { Write-Host "  $_" } }
    Write-Host ""
    Write-Host "[ok] 清单已生成: $mdPath" -ForegroundColor Green
    Write-Host "     把想要的 model id 填进 <exeDir>/profiles.json 的 providers[].profiles[]" -ForegroundColor DarkGray
}

# ---------- 安装全局技能 ----------
# 源: <ScriptDir>\..\cccc (仓库内 skill 目录, 含 SKILL.md)
# 目标: ~/.claude/skills/cccc 与 ~/.codebuddy/skills/cccc
# 目录链接走 junction (mklink /J 语义, 无需管理员/开发者模式);已存在的链接重链到本仓库,
# 真实目录/文件一律跳过, 绝不删用户数据。
function Invoke-InstallSkill {
    $src = (Resolve-Path -LiteralPath (Join-Path $ScriptDir '../cccc')).Path
    if (-not (Test-Path -LiteralPath (Join-Path $src 'SKILL.md'))) {
        Write-Host "技能源缺少 SKILL.md: $src" -ForegroundColor Red
        return
    }

    $links = @(
        (Join-Path $HOME '.claude/skills/cccc'),
        (Join-Path $HOME '.codebuddy/skills/cccc')
    )
    foreach ($link in $links) {
        try {
            $parent = Split-Path -Parent $link
            if ($parent -and -not (Test-Path -LiteralPath $parent)) {
                New-Item -ItemType Directory -Path $parent -Force | Out-Null
            }

            # 只删链接本身: DirectoryInfo.Delete() 不跟进 junction 目标。
            $item = Get-Item -LiteralPath $link -Force -ErrorAction SilentlyContinue
            if ($item) {
                if (-not $item.LinkType) {
                    Write-Host "  [skip] 真实目录/文件,未改动: $link" -ForegroundColor Yellow
                    continue
                }
                $item.Delete()
            }

            New-Item -ItemType Junction -Path $link -Target $src -ErrorAction Stop | Out-Null
            Write-Host "  [ok] $link -> $src" -ForegroundColor Green
        } catch {
            Write-Host "  [fail] $link : $($_.Exception.Message)" -ForegroundColor Red
        }
    }
    Write-Host ""
    Write-Host "[done] 全局技能 cccc 已指向仓库 skill 源(改 SKILL.md 即时生效)" -ForegroundColor Green
}

# ---------- 安装 ----------
# PATH(持久)与符号链接全部由 Go 侧 `cccc install` 负责, 本脚本不做二次判断;
# 当前会话看不到新 PATH 时按 Go 提示重开终端即可。
function Invoke-Install {
    $exe = Get-CccExe -CccExe $CccExe -Require
    Write-Host "正在安装: 符号链接 → ~\.local\bin\cccc.exe (+ 追加用户 PATH) ..." -ForegroundColor Cyan
    Write-Host ""

    $res = Invoke-Ccc -Command @('install') -RedirectStderr -Exe $exe
    if ($res.Rc -ne 0) {
        Write-Host "安装失败 (exit=$($res.Rc)):" -ForegroundColor Red
        if ($res.ErrText) { Write-Host $res.ErrText -ForegroundColor Red }
        else { $res.Out | ForEach-Object { Write-Host "  $_" } }
        return
    }
    if ($res.Out) { $res.Out | ForEach-Object { Write-Host "  $_" } }
    Write-Host ""
    Write-Host "[ok] 已安装到 ~\.local\bin\cccc.exe (符号链接, dst 重新 build 后自动跟随)" -ForegroundColor Green
}

# ============== main ==============
while ($true) {
    try { Clear-Host } catch { }
    Write-Host "======== cccc manager ========" -ForegroundColor Cyan
    Write-Host ""
    Write-Host "  1. 安装到 `"~\.local\bin\cccc.exe`"(符号链接)"
    Write-Host "  2. 安装全局技能 cccc(符号链接 → 仓库 cccc/)"
    Write-Host "  3. 拉取模型清单 → openrouter-models.md"
    Write-Host "  0. 退出"
    Write-Host ""
    $choice = Read-Host "请选择 (0-3)"
    switch ($choice) {
        "1" { Invoke-Install; Pause }
        "2" { Invoke-InstallSkill; Pause }
        "3" { Invoke-PullModels; Pause }
        "0" { exit 0 }
        default { }
    }
}
