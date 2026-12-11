# install.ps1 — cccc 压缩包一键安装（用户侧，解压后双击运行）
#
# 职责：
#   1. 在 ~\.local\bin\cccc.exe 建符号链接，指向「本脚本所在目录」的 cccc.exe。
#      用户可把 zip 解压到任意目录，链接随解压目录而变，不写死路径。
#   2. 从本目录模板生成 profiles.json / scheduler.json 到「实体 exe 所在目录」
#      （即本脚本所在目录，符号链接指向的目标），已存在则不覆盖。
#      cccc 运行时 ExeRealPath() 解析符号链接到实体 exe，配置从实体目录读取；
#      若生成到 ~\.local\bin 会与实体 exe 分离，程序读不到。
#   3. 把 ~\.local\bin 追加到用户 PATH（HKCU，幂等）
#   4. 运行 cccc version 自检
#
# 双击运行：结束后 pause；被其它脚本/agent 调用时直接结束（看 UserInteractive）。
# 用法：pwsh -NoProfile -ExecutionPolicy Bypass -File install.ps1

[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
try { [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch { }

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path

function Write-Step { param([string]$Text) Write-Host "  [*] $Text" -ForegroundColor Cyan }
function Write-Ok   { param([string]$Text) Write-Host "  [ok] $Text" -ForegroundColor Green }
function Write-Warn { param([string]$Text) Write-Host "  [!] $Text" -ForegroundColor Yellow }

function Stop-WithError {
    param([string]$Text, [int]$Code = 1)
    Write-Host ""
    Write-Host "  [x] $Text" -ForegroundColor Red
    if ([Environment]::UserInteractive) {
        try { Pause } catch { }
    }
    exit $Code
}

function Test-SamePath {
    param([string]$A, [string]$B)
    if (-not $A -or -not $B) { return $false }
    return [string]::Equals($A.TrimEnd('\','/'), $B.TrimEnd('\','/'), [StringComparison]::OrdinalIgnoreCase)
}

$binDir      = Join-Path $HOME '.local\bin'
$exeSrc      = Join-Path $ScriptDir 'cccc.exe'
$exeDst      = Join-Path $binDir 'cccc.exe'
$profilesSrc = Join-Path $ScriptDir 'profiles.example.json'
$profilesDst = Join-Path $ScriptDir 'profiles.json'
$schedSrc    = Join-Path $ScriptDir 'scheduler.template.json'
$schedDst    = Join-Path $ScriptDir 'scheduler.json'

Write-Host ""
Write-Host "======== cccc installer ========" -ForegroundColor Cyan
Write-Host ""

# 1) cccc.exe 必须与 install.ps1 同目录（从完整压缩包解压）
if (-not (Test-Path -LiteralPath $exeSrc)) {
    Stop-WithError "未找到 cccc.exe（应与 install.ps1 同目录）。请从完整压缩包解压后重试。"
}

# 2) 建目录 + 在 bin 建符号链接指向解压目录的实体 exe（随解压目录而变）
#    - 已是指向同一目标的符号链接 → no-op
#    - 指向别处的符号链接 / 普通文件残留 → 删除后重建
Write-Step "安装 cccc.exe -> $exeDst (链接 -> $exeSrc)"
New-Item -ItemType Directory -Path $binDir -Force | Out-Null
if (Test-Path -LiteralPath $exeDst) {
    $dstItem = Get-Item -LiteralPath $exeDst -Force
    $isLink = [bool]($dstItem.Attributes -band [IO.FileAttributes]::ReparsePoint)
    $curTarget = if ($isLink) { $dstItem.Target } else { $null }
    if ($isLink -and (Test-SamePath $curTarget $exeSrc)) {
        Write-Ok "符号链接已指向当前解压目录（跳过）"
    } else {
        $dstItem.Delete()
        New-Item -ItemType SymbolicLink -Path $exeDst -Target $exeSrc | Out-Null
        Write-Ok "已重建符号链接 -> $exeSrc"
    }
} else {
    New-Item -ItemType SymbolicLink -Path $exeDst -Target $exeSrc | Out-Null
    Write-Ok "已创建符号链接 -> $exeSrc"
}

# 3) 生成配置模板到实体 exe 所在目录（= 解压目录，符号链接的目标）
#    目标不存在才生成，绝不覆盖用户已填的
if ((Test-Path -LiteralPath $profilesSrc) -and -not (Test-Path -LiteralPath $profilesDst)) {
    Write-Step "生成 profiles.json 模板 -> $profilesDst"
    Copy-Item -LiteralPath $profilesSrc -Destination $profilesDst -Force
    Write-Ok "已生成 $profilesDst（请填入 token / base_url / 模型）"
}
if ((Test-Path -LiteralPath $schedSrc) -and -not (Test-Path -LiteralPath $schedDst)) {
    Write-Step "生成 scheduler.json 模板 -> $schedDst"
    Copy-Item -LiteralPath $schedSrc -Destination $schedDst -Force
    Write-Ok "已生成 $schedDst（多 CLI 任务调度用）"
}

# 4) 追加用户 PATH（幂等；大小写不敏感判断）
Write-Step "追加 PATH: $binDir"
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if ($userPath -and ($userPath -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ieq $binDir.TrimEnd('\') })) {
    Write-Ok "PATH 已包含 $binDir（跳过）"
} else {
    $newPath = if ([string]::IsNullOrEmpty($userPath)) { $binDir } else { "$userPath;$binDir" }
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    Write-Ok "已写入用户 PATH（新开终端生效）"
}

# 5) 自检（走符号链接调用，确认解析链可用）
Write-Step "自检"
$verOut = & $exeDst version 2>$null
if ($LASTEXITCODE -eq 0 -and $verOut) {
    Write-Ok "版本：$($verOut -join ' ')"
} else {
    Write-Warn "自检未通过，请手动运行 `"$exeDst`" 查看原因"
}

Write-Host ""
Write-Host "安装完成。下一步：" -ForegroundColor Green
Write-Host "  1. 编辑 $profilesDst 填入你的 token"
Write-Host "  2. 新开一个终端，运行  cccc list  验证"
Write-Host ""

if ([Environment]::UserInteractive) {
    Write-Host "按 Enter 关闭..." -ForegroundColor DarkGray
    try { Pause } catch { }
}
