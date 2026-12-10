# release.ps1 — cccc 发布菜单（维护者侧）
#
# 菜单：
#   1. 本地构建   —— go build → dst\cccc.exe（注入 version=dev）
#   2. GitHub 发布 —— 打 tag vX.Y.Z → push Gitee(origin) + GitHub(github)
#                     → 触发 GitHub Actions 编译打包 zip 并发布到 Gitee Release
#   0. 退出
#
# 前置（一次性）：
#   - 本地加 GitHub 远程：git remote add github <GitHub 仓库 SSH 地址>
#   - GitHub 仓库 Settings → Secrets and variables → Actions → 新建 secret
#     GITEE_TOKEN（Gitee「私人令牌」，勾选 projects 权限）
#
# 发布链路：GitHub Actions（windows 原生编译 go 1.26）→ 打 zip → curl Gitee API
# 建 Release + 传附件。Gitee Go 内置 Go 只到 1.16，编译不了本项目，故 CI 放 GitHub。
#
# 用法：pwsh -NoProfile -ExecutionPolicy Bypass -File release.ps1

[CmdletBinding()]
param(
    [string]$GithubRemote = 'github'   # GitHub 远程名（双推用），可覆盖
)

$ErrorActionPreference = 'Stop'
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
try { [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch { }

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot  = Split-Path -Parent $ScriptDir   # scripts/ 上一级 = 仓库根

function Invoke-LocalBuild {
    Write-Host ""
    Write-Host "本地构建: go build -o dst\cccc.exe ./src" -ForegroundColor Cyan
    Push-Location $RepoRoot
    try {
        & go build -trimpath -ldflags "-s -w -X main.version=dev" -o dst\cccc.exe ./src
        if ($LASTEXITCODE -ne 0) { throw "go build 失败 (exit=$LASTEXITCODE)" }
        & .\dst\cccc.exe version
        if ($LASTEXITCODE -ne 0) { throw "cccc version 自检失败 (exit=$LASTEXITCODE)" }
        Write-Host ""
        Write-Host "[ok] dst\cccc.exe 构建完成" -ForegroundColor Green
    } finally {
        Pop-Location
    }
}

function Invoke-Publish {
    Write-Host ""

    # 1) 校验 GitHub 远程存在
    $ghUrl = (& git remote get-url $GithubRemote 2>$null) -join ''
    if (-not $ghUrl) {
        Write-Host "[x] 缺少 GitHub 远程 '$GithubRemote'" -ForegroundColor Red
        Write-Host "    先执行：git remote add $GithubRemote <GitHub 仓库 SSH 地址>" -ForegroundColor Yellow
        return
    }
    Write-Host "GitHub 远程: $ghUrl" -ForegroundColor DarkGray

    # 2) 版本号
    $ver = (Read-Host "版本号（x.y.z，回车取消）").Trim()
    if ($ver -eq '') {
        Write-Host "已取消" -ForegroundColor DarkGray
        return
    }
    if ($ver -notmatch '^\d+\.\d+\.\d+$') {
        Write-Host "[x] 版本号格式应为 x.y.z（如 1.2.3）" -ForegroundColor Red
        return
    }
    $tag = "v$ver"

    Push-Location $RepoRoot
    try {
        # 3) 工作区必须干净
        $dirty = & git status --porcelain
        if ($dirty) {
            Write-Host "[x] 工作区有未提交改动，先提交或 stash 再发布" -ForegroundColor Red
            return
        }

        # 4) tag 不能已存在
        if (& git rev-parse -q --verify "refs/tags/$tag" 2>$null) {
            Write-Host "[x] tag $tag 已存在，请换一个版本号" -ForegroundColor Red
            return
        }

        # 5) 打 tag
        & git tag $tag
        if ($LASTEXITCODE -ne 0) { throw "git tag $tag 失败" }
        Write-Host "[*] 已打 tag $tag" -ForegroundColor Cyan

        # 6) 先推 Gitee（让 Gitee 先有 tag，CI 建 release 时能关联），再推 GitHub 触发 CI
        & git push origin $tag
        if ($LASTEXITCODE -ne 0) { throw "push origin $tag 失败" }
        Write-Host "[*] 已推送 Gitee (origin)" -ForegroundColor Cyan

        & git push $GithubRemote $tag
        if ($LASTEXITCODE -ne 0) { throw "push $GithubRemote $tag 失败" }
        Write-Host "[*] 已推送 GitHub ($GithubRemote)，Actions 已触发" -ForegroundColor Cyan

        Write-Host ""
        Write-Host "[ok] 发布已启动：GitHub Actions 编译打包 zip → 自动发布到 Gitee Release" -ForegroundColor Green
        Write-Host "    查看进度：GitHub 仓库 → Actions / Gitee 仓库 → Releases" -ForegroundColor DarkGray
    } finally {
        Pop-Location
    }
}

# ============== main ==============
while ($true) {
    try { Clear-Host } catch { }
    Write-Host "======== cccc release ========" -ForegroundColor Cyan
    Write-Host ""
    Write-Host "  1. 本地构建"
    Write-Host "  2. GitHub 发布 zip（打 tag 双推触发 CI）"
    Write-Host "  0. 退出"
    Write-Host ""
    $choice = Read-Host "请选择 (0-2)"
    switch ($choice) {
        "1" { Invoke-LocalBuild; Pause }
        "2" { Invoke-Publish; Pause }
        "0" { exit 0 }
        default { }
    }
}
