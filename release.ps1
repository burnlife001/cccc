# release.ps1 — cccc 发布入口（仓库根目录）
#
# 菜单：
#   1. 发布到 Gitee     —— CI 构建后只发 Gitee Release
#   2. 发布到 GitHub    —— CI 构建后只发 GitHub Release
#   3. 同时发布          —— CI 构建后发 Gitee + GitHub Release
#   0. 退出
#
# 发布链路：本脚本不构建、不打 tag、不推 tag。只做两件事：
#   1) 把当前 HEAD 推到需要的远端（Gitee 用 origin，GitHub 用 github）—— CI 的 checkout 输入；
#   2) gh workflow run release.yml -f version=... -f target=... 触发远程 CI。
# 真正的编译/打包/建 Release 全在 GitHub Actions（windows-latest + Go 1.26）完成。
# tag 由各平台 Release 创建时自动生成，不需要本地 git tag。
#
# 前置：
#   - git remote：origin → Gitee，github → GitHub（见 $GiteeRemote / $GithubRemote）
#   - gh 已登录 GitHub（gh auth status）
#   - GitHub 仓库 secret：GITEE_TOKEN（发 Gitee 时才需要）
#
# 用法：pwsh -NoProfile -ExecutionPolicy Bypass -File release.ps1

[CmdletBinding()]
param(
    [string]$GiteeRemote  = 'origin',
    [string]$GithubRemote = 'github',
    [string]$Workflow     = 'release.yml'
)

$ErrorActionPreference = 'Stop'
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
try { [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch { }

$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
$WorkflowPath = Join-Path $RepoRoot ".github/workflows/$Workflow"

function Write-Step { param([string]$Text) Write-Host "  [*] $Text" -ForegroundColor Cyan }
function Write-Ok   { param([string]$Text) Write-Host "  [ok] $Text" -ForegroundColor Green }
function Write-Warn { param([string]$Text) Write-Host "  [!] $Text" -ForegroundColor Yellow }
function Fail {
    param([string]$Text, [int]$Code = 1)
    Write-Host ""
    Write-Host "  [x] $Text" -ForegroundColor Red
    if ([Environment]::UserInteractive) { try { Pause } catch { } }
    exit $Code
}

$Targets = @{
    '1' = @{ Name = 'Gitee';          Value = 'gitee'; Push = @($GiteeRemote) }
    '2' = @{ Name = 'GitHub';         Value = 'github'; Push = @($GithubRemote) }
    '3' = @{ Name = 'Gitee + GitHub'; Value = 'both';   Push = @($GiteeRemote, $GithubRemote) }
}

function Invoke-Publish {
    param([hashtable]$Plan)

    Write-Host ""
    Write-Host "发布目标：$($Plan.Name)" -ForegroundColor Cyan

    # 1) 前置检查
    foreach ($remote in $Plan.Push) {
        $url = (& git -C $RepoRoot remote get-url $remote 2>$null) -join ''
        if (-not $url) { Fail "缺少远端 '$remote'，先 git remote add $remote <地址>" }
    }
    if (-not (Test-Path -LiteralPath $WorkflowPath)) { Fail "找不到 workflow：$WorkflowPath" }
    $ghAuth = & gh auth status 2>&1
    if ($LASTEXITCODE -ne 0) { Fail "gh 未登录 GitHub，先 gh auth login" }

    Push-Location $RepoRoot
    try {
        # 2) 工作区必须干净（避免发布未提交的改动）
        $dirty = & git status --porcelain
        if ($dirty) { Fail "工作区有未提交改动，先提交或 stash 再发布" }

        # 3) 版本号
        $ver = (Read-Host "版本号（x.y.z，回车取消）").Trim()
        if ($ver -eq '') { Write-Host "已取消" -ForegroundColor DarkGray; return }
        if ($ver -notmatch '^\d+\.\d+\.\d+$') { Fail "版本号格式应为 x.y.z（如 1.0.2）" }
        $tag = "v$ver"
        if (& git rev-parse -q --verify "refs/tags/$tag" 2>$null) {
            Fail "tag $tag 已存在（本地）。本次流程不推 tag，请换版本号或先删本地 tag"
        }

        # 4) 推当前 HEAD 到需要的远端（CI checkout 的输入；分支取当前分支）
        $branch = (& git rev-parse --abbrev-ref HEAD) -join ''
        if ($branch -eq 'HEAD') { Fail "当前处于 detached HEAD，先切到分支" }
        foreach ($remote in $Plan.Push) {
            Write-Step "推送 $branch -> $remote"
            & git push $remote $branch
            if ($LASTEXITCODE -ne 0) { Fail "push $remote $branch 失败" }
        }

        # 5) 触发远程 CI（不推 tag：tag 由 Release 创建时生成）
        Write-Step "触发 GitHub Actions：version=$tag target=$($Plan.Value)"
        & gh workflow run $Workflow --repo burnlife001/cccc `
            -f version=$tag -f target=$($Plan.Value)
        if ($LASTEXITCODE -ne 0) { Fail "gh workflow run 失败" }
        Write-Ok "CI 已触发"

        Write-Host ""
        Write-Host "[ok] 发布已启动：CI 编译打包 zip → 发到 $($Plan.Name) Release" -ForegroundColor Green
        Write-Host "    进度：https://github.com/burnlife001/cccc/actions/workflows/$Workflow" -ForegroundColor DarkGray
    } finally {
        Pop-Location
    }
}

while ($true) {
    try { Clear-Host } catch { }
    Write-Host "======== cccc release ========" -ForegroundColor Cyan
    Write-Host ""
    Write-Host "  1. 发布到 Gitee"
    Write-Host "  2. 发布到 GitHub"
    Write-Host "  3. 同时发布到 Gitee + GitHub"
    Write-Host "  0. 退出"
    Write-Host ""
    $choice = (Read-Host "请选择 (0-3)").Trim()
    switch ($choice) {
        '1' { Invoke-Publish $Targets['1']; break }
        '2' { Invoke-Publish $Targets['2']; break }
        '3' { Invoke-Publish $Targets['3']; break }
        '0' { exit 0 }
        default { Write-Host "无效选择" -ForegroundColor Yellow }
    }
    if ([Environment]::UserInteractive) {
        Write-Host ""
        Read-Host "按 Enter 返回菜单" | Out-Null
    }
}
