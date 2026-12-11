# 03.ccc_settings.ps1
# 数据源 = cccc.exe (Go 单 exe,读明文 profiles.json 并合成 settings JSON)
#   - profile 列表: cccc list       → 解析 [profiles] <name> 行
#   - profile 设置: cccc export <name> → 拿到合成 settings JSON 字符串
# 切换行为: 合成 settings JSON + current_Model_Provider 覆盖 → merge-write ~/.claude/settings.json
# 旧的 ~/.claude/settings.json merge 行为不变(同名键递归覆盖)
# 菜单尾注:Get-CccProfileMeta(cccc list --tsv)拿 price/context, 在名字后显示 【context】【price】
#   (公共实现见 cccc_common.ps1)
#
# 数据源只有明文 profiles.json;没有任何加密/凭据链。
# 整个脚本纯 PowerShell + cccc.exe,无外部脚本语言链依赖。
#
# 用法:  pwsh -NoProfile -ExecutionPolicy Bypass -File 03.ccc_settings.ps1
[CmdletBinding()]
param(
    [string]$CccExe     = '',   # 默认: <ScriptDir>\..\dst\cccc.exe
    [string]$SettingsPath = (Join-Path $env:USERPROFILE '.claude/settings.json')
)

$ErrorActionPreference = "Stop"
# 双向 UTF-8: 输出给原生进程的管道 + 读取原生进程的 stdout
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
try { [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch { }

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path

# 公共工具: cccc.exe 解析 / FAIL/STDERR 包装 / settings json 合并等。
# 公共实现统一放在 cccc_common.ps1。
. (Join-Path $PSScriptRoot 'cccc_common.ps1')

# ---------- ccc export <name> --raw -> settings JSON 字符串 ----------
# 失败(非零 exit)→ 抛错由调用方处理。
# & 捕获的 stdout 是字符串数组;Out-String 拼成单串,后续 ConvertFrom-Json 直接吃。
#
# --raw 的理由:本函数的 JSON 是给脚本合并写盘的,不是给人看的。
# 脱敏值 (***REDACTED***) 会让 claude 拿假 token 认证,所以这里必须取明文。
function Get-CccSettings {
    param([Parameter(Mandatory)][string]$Profile)
    $exe = Get-CccExe -CccExe $CccExe -Require
    $stdout = & $exe export $Profile --raw | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "ccc export $Profile failed (exit=$LASTEXITCODE)"
    }
    return $stdout
}

# ---------- settings.json 当前 provider ----------
function Get-CurrentProvider {
    if (Test-Path -LiteralPath $SettingsPath) {
        try {
            $j = Get-Content -LiteralPath $SettingsPath -Raw | ConvertFrom-Json
            return $j.current_Model_Provider
        } catch { return $null }
    }
    return $null
}

# ---------- 菜单 ----------
# 排版(分隔线 / 头部信息块 / 尾注【context】【price】按列对齐 / [current] / 0. exit)
# 走 cccc_common.ps1 的共用实现。
function Show-Menu {
    param($Entries, [string]$Current, [hashtable]$Meta)

    Write-MenuHeader -Title 'Claude Code Settings Switcher (cccc.exe)' -Info ([ordered]@{
        cccc   = (Get-CccExe -CccExe $CccExe -Require)
        target = $SettingsPath
        effect = '写 ~/.claude/settings.json(明文)'
        tail   = '【context】【price $/M】(仅 openrouter 系有元数据时显示)'
    })

    Write-MenuRows -Entries $Entries -Current $Current -Meta $Meta
    Write-MenuFooter
    return (Read-MenuChoice -Entries $Entries)
}

# ---------- 切换 ----------
function Switch-Configuration {
    param($Selected)

    if ([string]::IsNullOrEmpty($Selected)) { return }

    try {
        # 拿 settings JSON: 走 ccc export,不再走旧的 compose 脚本
        $sourceJson = Get-CccSettings -Profile $Selected | ConvertFrom-Json

        # ccc 合成的 JSON 不含 current_Model_Provider(ps1 旧菜单用此字段标记当前选择),
        # 由 ps1 在写盘前盖一层,让 Get-CurrentProvider 的 [current] 标记继续工作。
        if ($sourceJson.PSObject.Properties.Name -contains 'current_Model_Provider') {
            $sourceJson.current_Model_Provider = $Selected
        } else {
            $sourceJson | Add-Member -NotePropertyName 'current_Model_Provider' -NotePropertyValue $Selected
        }

        $SettingsDir = Split-Path -Parent $SettingsPath
        if ($SettingsDir -and -not (Test-Path -LiteralPath $SettingsDir)) {
            New-Item -Path $SettingsDir -ItemType Directory -Force | Out-Null
        }

        # 已有 settings.json 完整保留, source 同名键递归覆盖; 其余键原样保留。
        # 写盘走 common 的 Write-SettingsJson -Merge 版 (settings_local 旧行为本就 merge,
        # 与 manager 的 -Merge 缺省(=覆盖)刻意不同,见整改建议 §3.2).
        Write-SettingsJson -SourceJson $sourceJson -Path $SettingsPath -Merge

        Write-Host ""
        Write-Host "Switched to: $Selected" -ForegroundColor Green
        Write-Host "settings.json merged with existing keys preserved" -ForegroundColor Green
    }
    catch {
        Write-Host ""
        Write-Host "Failed to switch: $_" -ForegroundColor Red
    }
}

# ============== main ==============
# dot-source 时只加载函数, 供测试 harness 复用
if ($MyInvocation.InvocationName -eq '.') { return }

Write-Host "Loading profiles from ccc list ..." -ForegroundColor Green

try {
    $Profiles = Get-CccProfiles -CccExe $CccExe
    if (-not $Profiles -or $Profiles.Count -eq 0) {
        throw "no profiles from ccc list (check <exeDir>/profiles.json)"
    }

    $Current = Get-CurrentProvider

    $Meta = Get-CccProfileMeta -CccExe $CccExe   # name->@{Model;Price;Context}; 失败则空表(降级不显示)

    while ($true) {
        try { Clear-Host } catch { }   # 重定向/管道下无控制台, 忽略
        $sel = Show-Menu -Entries $Profiles -Current $Current -Meta $Meta
        if ($null -eq $sel) { break }
        Switch-Configuration $sel
        $Current = Get-CurrentProvider   # 刷新 [current] 标记
        Pause
    }
}
catch {
    Write-Host ""
    Write-Host "FATAL: $_" -ForegroundColor Red
    Fail-And-Exit 1
}