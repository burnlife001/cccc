# cccc_common.ps1 — cccc PS1 脚本的公共工具库
#
# 内容:
#   - cccc.exe 路径解析 / 路径兜底 (Get-CccExe)
#   - ccc list -> profile 名列表 (明文 profiles.json,无凭据交互) (Get-CccProfiles)
#   - ccc list --tsv -> profile 元数据 name->@{model;price;context} (Get-CccProfileMeta)
#   - settings.json 深合并 / 写盘 (Merge-JsonObject / Write-SettingsJson)
#   - 异常 / stderr 安全读取 (Fail-And-Exit / Read-StderrFile)
#   - 菜单 UI 排版 (Get-MenuRule / Get-DisplayWidth / Get-MenuRows / Write-MenuHeader /
#     Write-MenuRows / Write-MenuFooter / Read-MenuChoice)
#     —— 各调用脚本共用同一套渲染, 保证观感一致
#
# 用法: 三脚本头部各加一行
#   . (Join-Path $PSScriptRoot 'cccc_common.ps1')
#
# 路径约定: 本文件内的所有默认路径基于 $PSScriptRoot (= scripts/ 自身);
#   不得引用调用脚本的局部变量。
# 重要: $PSScriptRoot 在函数体内是 dot-source 调用方作用域求值,不是
#   绑定到本文件所在目录。当前成立是因为所有调用方与 common 同在 scripts/
#   目录;若调用方跨目录 dot-source 此文件(如 . 绝对路径/foo/bar/cccc_common.ps1),
#   $PSScriptRoot 会静默指向调用方,所有 <scripts/> 默认路径随即指错。

[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'

# ---------- 失败: 打印错误 -> 暂停 -> 退出 (避免双击运行时窗口闪退看不见错误) ----------
# 双 Pause 防护 (UserInteractive 才尝试, 异常吞掉).
function Fail-And-Exit {
    param([int]$Code)
    Write-Host ""
    Write-Host "=============================================" -ForegroundColor Red
    Write-Host " FAILED (exit=$Code). Press Enter to close..." -ForegroundColor Red
    Write-Host "=============================================" -ForegroundColor Red
    if ([Environment]::UserInteractive) {
        try { Pause } catch { }
    }
    exit $Code
}

# ---------- stderr 临时文件的安全读取 ----------
# 0 字节文件 Get-Content -Raw 返回 $null, 直接 .Trim() 会炸; 这里短路返回 ''.
# 所有 `2> $errFile` 模式都过这个函数.
function Read-StderrFile {
    param([Parameter(Mandatory)][string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) { return '' }
    $content = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 -ErrorAction SilentlyContinue
    if ($null -eq $content) { return '' }
    return $content.Trim()
}

# ---------- cccc.exe 统一调用口 ----------
# 收敛「stderr 重定向到临时文件 → finally 删文件」的重复样板。
# 返回 @{ Out = stdout 行; Rc = $LASTEXITCODE; ErrText = 清理后的 stderr 文本 }。
# -RedirectStderr 才重定向; 不带时保留宿主 stderr。
# -Exe: 显式指定 cccc.exe 路径(调用脚本自己解析出来的)。空 = 走 Get-CccExe
# 默认解析(= <scripts>\..\dst\cccc.exe)。

function Invoke-Ccc {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string[]]$Command,
        [switch]$RedirectStderr,
        [string]$Exe = ''
    )
    $exe = if ($Exe -ne '') { $Exe } else { Get-CccExe }
    $errFile = $null
    if ($RedirectStderr) {
        $errFile = Join-Path $env:TEMP ("ccc_err_{0}.txt" -f [guid]::NewGuid().ToString('N'))
    }
    try {
        if ($RedirectStderr) { $out = & $exe @Command 2> $errFile }
        else                 { $out = & $exe @Command }
        $rc = $LASTEXITCODE
        $errText = ''
        if ($RedirectStderr) { $errText = Read-StderrFile -Path $errFile }
        return @{ Out = $out; Rc = $rc; ErrText = $errText }
    } finally {
        if ($errFile) { Remove-CccTempFile -Path $errFile -Exe $exe }
    }
}

# Remove-CccTempFile —— 删临时文件。
# 整段包 try/catch:本函数在调用方的 finally 里跑,任何向外抛的异常都会
# 盖掉真正的原始异常($ErrorActionPreference='Stop')。所以这里只吞异常。
function Remove-CccTempFile {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [string]$Exe = ''
    )
    if (-not (Test-Path -LiteralPath $Path)) { return }
    try { Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue } catch { }
}

# ---------- cccc.exe 路径解析 ----------
# 默认: <PSScriptRoot>\..\dst\cccc.exe (= 仓库内 dst/cccc.exe).
# 覆盖: -CccExe <path> 显式指定 (存在则解析后返回).
# -Require: 既找不到显式路径也找不到 dst/ 时 Fail-And-Exit 1;
#           不带 -Require 时 fallback 到 'cccc' (走 PATH).
# 调用方:
#   - 交互脚本可调 `-CccExe $CccExe -Require`;不带 -Require 时走 PATH 兜底
function Get-CccExe {
    [CmdletBinding()]
    param(
        [string]$CccExe,
        [switch]$Require
    )

    # 1) 显式覆盖优先: -CccExe 非空且存在 -> 解析后返回
    if ($CccExe -ne '' -and $null -ne $CccExe) {
        if (Test-Path -LiteralPath $CccExe) {
            return (Resolve-Path -LiteralPath $CccExe).Path
        }
        if ($Require) {
            Write-Host "cccc.exe not found at -CccExe '$CccExe'" -ForegroundColor Red
            Fail-And-Exit 1
        }
        return 'cccc'   # 非 Require: fallback 走 PATH
    }

    # 2) 默认: <PSScriptRoot>\..\dst\cccc.exe
    $candidate = Join-Path $PSScriptRoot '..\dst\cccc.exe'
    $resolved = Resolve-Path -LiteralPath $candidate -ErrorAction SilentlyContinue
    if ($resolved) { return $resolved.Path }

    if ($Require) {
        Write-Host "cccc.exe not found under $PSScriptRoot\..\dst\" -ForegroundColor Red
        Write-Host "build it first:  go build -o dst/cccc.exe ./src" -ForegroundColor Red
        Fail-And-Exit 1
    }
    return 'cccc'   # 走 PATH (install 后 ~/.local/bin 在 PATH 里)
}

# ---------- ccc list -> profile 名列表 ----------
# 跑 ccc list, 解析 stdout 的 [profiles] <name> 行.
# -CccExe: 调用方透传它的 $CccExe 形参;
#          留空走 Get-CccExe 的 <PSScriptRoot>\..\dst\cccc.exe 探测 + Require(默认不存在就退出).
function Get-CccProfiles {
    [CmdletBinding()]
    param([string]$CccExe)

    $exe = Get-CccExe -CccExe $CccExe -Require
    $res = Invoke-Ccc -Command @('list') -RedirectStderr -Exe $exe
    if ($res.Rc -ne 0) {
        Write-Host "ccc list exit=$($res.Rc)" -ForegroundColor Red
        if ($res.ErrText) { Write-Host $res.ErrText -ForegroundColor Red }
        Fail-And-Exit $res.Rc
    }

    $names = New-Object System.Collections.ArrayList
    foreach ($line in ($res.Out -split "`n")) {
        if ($line -match '^\[profiles\]\s+(\S+)') {
            [void]$names.Add($Matches[1])
        }
    }
    return ,$names
}

# ---------- ccc list --tsv -> profile 元数据 (name -> @{Model;Price;Context}) ----------
# 跑 `ccc list --tsv`, 每行 "name<TAB>model<TAB>price<TAB>context"(缺值留空),
# 按 tab 切成 name 键的哈希表. 供菜单在名字后展示 【context】【price】.
# 与 Get-CccProfiles 的关系: 那个只取名字(走默认表格 + [profiles] 前缀), 这个取整行元数据
# (走 --tsv, 无前缀、不做空格对齐). price 里带空格("0.05, 0.5"), 按空格切会碎,
# 所以 --tsv 用 tab 分隔, 这里按 tab 精确切.
# 降级: 退出码非 0 / 无输出 -> 返回空哈希表(菜单只显示名字, 不阻断选模型).
function Get-CccProfileMeta {
    [CmdletBinding()]
    param([string]$CccExe)

    $exe = Get-CccExe -CccExe $CccExe -Require
    $meta = @{}

    $errFile = Join-Path $env:TEMP ("ccc_meta_err_{0}.txt" -f [guid]::NewGuid().ToString('N'))
    try {
        $stdout = & $exe list --tsv 2> $errFile
        $rc = $LASTEXITCODE
        if ($rc -ne 0) { return $meta }
    } finally {
        Remove-CccTempFile -Path $errFile -Exe $exe
    }

    foreach ($line in ($stdout -split "`n")) {
        if ($line -notmatch '\S') { continue }
        $parts = $line -split "`t"
        if ($parts.Count -lt 1 -or $parts[0] -eq '') { continue }
        $name    = $parts[0]
        $model   = if ($parts.Count -ge 2) { $parts[1] } else { '' }
        $price   = if ($parts.Count -ge 3) { $parts[2] } else { '' }
        $context = if ($parts.Count -ge 4) { $parts[3] } else { '' }
        $meta[$name] = @{ Model = $model; Price = $price; Context = $context }
    }
    return $meta
}

# ---------- 递归深合并 JSON ----------
# 先复制 target 全部键值, 再用 source 强制覆盖同名键 (同层递归合并对象).

function Merge-JsonObject {
    param([PSCustomObject]$Source, [PSCustomObject]$Target)

    $result = @{}

    foreach ($prop in $Target.PSObject.Properties) {
        $result[$prop.Name] = $prop.Value
    }

    foreach ($prop in $Source.PSObject.Properties) {
        $srcVal = $prop.Value
        $tgtVal = $result[$prop.Name]

        if ($srcVal -is [PSCustomObject] -and $tgtVal -is [PSCustomObject]) {
            $result[$prop.Name] = Merge-JsonObject -Source $srcVal -Target $tgtVal
        } else {
            $result[$prop.Name] = $srcVal
        }
    }

    return [PSCustomObject]$result
}

# ---------- 写 settings.json ----------
# 默认: 直接把 SourceJson 转 JSON 覆盖写到 Path.
# -Merge: 若 Path 存在, 读出 -> 与 SourceJson 深合并 -> 写盘 (整覆盖, 其它键原样保留).
# 写盘: ConvertTo-Json -Depth 10 | Set-Content -Encoding UTF8 -NoNewline.
function Write-SettingsJson {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]$SourceJson,
        [Parameter(Mandatory)][string]$Path,
        [switch]$Merge
    )

    $finalJson = $SourceJson
    if ($Merge -and (Test-Path -LiteralPath $Path)) {
        try {
            $targetJson = Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json
            $finalJson = Merge-JsonObject -Source $SourceJson -Target $targetJson
        } catch {
            $finalJson = $SourceJson   # 读旧文件失败 -> 退化为覆盖
        }
    }

    $dir = Split-Path -Parent $Path
    if ($dir -and -not (Test-Path -LiteralPath $dir)) {
        New-Item -Path $dir -ItemType Directory -Force | Out-Null
    }
    $finalJson | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath $Path -Encoding UTF8 -NoNewline
}

# ============== 菜单 UI 排版 (各调用脚本共用) ==============
# 统一观感: 56 列分隔线 + 头部信息块(label/value) + profile 列表(尾注【ctx】【price】
# 按列对齐) + 0. exit。

# ---------- 分隔线 ----------
# 三个菜单原本各自写死不同长度 (56/42/53), 统一到这里。
function Get-MenuRule { return ('=' * 56) }

# ---------- 显示宽度 (控制台列数) ----------
# 【】是东亚全角字符, 占 2 列; ASCII 占 1 列。
# 用字符数算对齐会错位(【1M】与【131K】字符数差 2, 显示宽度也差 2,
# 但【】【】这类组合必须按列宽算, 否则含全角的尾注会偏)。
function Get-DisplayWidth {
    param([string]$Text)
    if ([string]::IsNullOrEmpty($Text)) { return 0 }
    $w = 0
    foreach ($ch in $Text.ToCharArray()) {
        $c = [int][char]$ch
        if (($c -ge 0x1100 -and $c -le 0x115F) -or
            ($c -ge 0x2E80 -and $c -le 0xA4CF) -or
            ($c -ge 0xAC00 -and $c -le 0xD7A3) -or
            ($c -ge 0xF900 -and $c -le 0xFAFF) -or
            ($c -ge 0xFE30 -and $c -le 0xFE6F) -or
            ($c -ge 0xFF00 -and $c -le 0xFF60) -or
            ($c -ge 0xFFE0 -and $c -le 0xFFE6)) { $w += 2 } else { $w += 1 }
    }
    return $w
}

# ---------- 菜单行: 名字 + 尾注【ctx】【price】 ----------
# 尾注固定从第 45 列起(名字字段 PadRight 到 42 + 两个空格), 所有行的第一个【对齐。
# 名字太长(前缀+名字 > 42 列)时尾注只右移、不截断。
# 第二个【(price 的【)也要求对齐: ctx 标签宽度不一(【1M】/【131K】/【262K】),
# 所以先算出全部行的 ctx 标签最大显示宽度, 短的补空格,
# 第二个【便统一落在「较靠后的行」那一列。
# 纯 ctx 无 price 的行、以及非 openrouter 无尾注的行, 同样按此列位补齐。
function Get-MenuRows {
    param($Entries, [hashtable]$Meta)

    # 1) 每行的 ctx 标签 + 其最大显示宽度
    $ctxTags = @{}
    $maxCtxWidth = 0
    for ($i = 0; $i -lt $Entries.Count; $i++) {
        $name = $Entries[$i]
        $ctx = ''
        if ($Meta -and $Meta.ContainsKey($name)) {
            $ctx = $Meta[$name].Context
            # context 只取 '/' 前的部分(1M/944K → 1M)
            if ($ctx -match '^([^/]+)/') { $ctx = $Matches[1] }
        }
        $tag = ''
        if ($ctx) { $tag = "【$ctx】" }
        $ctxTags[$name] = $tag
        $w = Get-DisplayWidth $tag
        if ($w -gt $maxCtxWidth) { $maxCtxWidth = $w }
    }

    # 2) 逐行拼装
    $rows = New-Object System.Collections.ArrayList
    for ($i = 0; $i -lt $Entries.Count; $i++) {
        $name = $Entries[$i]
        $prefix = "  {0}. " -f ($i + 1)
        # 尾注统一从第 45 列开始(名字字段 PadRight 到 42 + 2 空格);名字超长时仅右移、不截断
        $nameField = ($prefix + $name).PadRight(42)

        $ctxTag = $ctxTags[$name]
        $priceTag = ''
        if ($Meta -and $Meta.ContainsKey($name)) {
            $price = $Meta[$name].Price
            if ($price) { $priceTag = "【$price】" }
        }

        $tail = ''
        if ($ctxTag -or $priceTag) {
            $pad = ' ' * [Math]::Max(0, $maxCtxWidth - (Get-DisplayWidth $ctxTag))
            $tail = "  $ctxTag$pad$priceTag"
        } else {
            $nameField = $nameField.TrimEnd()   # 无尾注的行不留行尾空格
        }

        [void]$rows.Add(@{ Name = $name; Line = $nameField; Tail = $tail })
    }
    return ,$rows
}

# ---------- 头部信息块 ----------
# 空行 + 标题(Cyan) + 分隔线 + 逐行 "  label    value"(DarkGray) + 可选提示行(Yellow) + 分隔线。
# -Info 用 [ordered]@{} 保证插入顺序; 键不带冒号, 本函数补。
# -Notice 非空时在信息块下方单起一行黄色提示(如 lan 的 DRY-RUN)。
function Write-MenuHeader {
    param(
        [Parameter(Mandatory)][string]$Title,
        [Parameter(Mandatory)]$Info,
        [string]$Notice = ''
    )
    Write-Host ""
    Write-Host $Title -ForegroundColor Cyan
    Write-Host (Get-MenuRule) -ForegroundColor Cyan
    foreach ($k in $Info.Keys) {
        Write-Host ("  {0,-10}{1}" -f ($k + ':'), $Info[$k]) -ForegroundColor DarkGray
    }
    if ($Notice -ne '') {
        Write-Host ("  {0,-10}{1}" -f ('mode:'), $Notice) -ForegroundColor Yellow
    }
    Write-Host (Get-MenuRule) -ForegroundColor Cyan
}

# ---------- profile 列表区 ----------
# 名字 + 尾注(DarkGray) + [current](Green), 行尾补色后由 Write-Host 换行。
function Write-MenuRows {
    param($Entries, [string]$Current, [hashtable]$Meta)

    $rows = Get-MenuRows -Entries $Entries -Meta $Meta
    for ($i = 0; $i -lt $rows.Count; $i++) {
        $name = $rows[$i].Name
        Write-Host $rows[$i].Line -NoNewline
        if ($rows[$i].Tail) { Write-Host $rows[$i].Tail -NoNewline -ForegroundColor DarkGray }
        if ($name -eq $Current) {
            Write-Host "  [current]" -ForegroundColor Green -NoNewline
        }
        Write-Host ""
    }
}

# ---------- 底部: 分隔线 + 0. exit ----------
function Write-MenuFooter {
    Write-Host (Get-MenuRule) -ForegroundColor Cyan
    Write-Host "  0. Exit"
    Write-Host ""
}

# ---------- 读取选择 ----------
# 返回选中的 profile 名; 0 / 非法输入返回 $null(调用方一律当退出处理, 三脚本语义一致)。
function Read-MenuChoice {
    param($Entries)
    $choice = Read-Host "Select profile (1-$($Entries.Count)) or 0 to exit"
    if ($choice -eq "0") { return $null }
    if ($choice -match "^\d+$") {
        $idx = [int]$choice
        if ($idx -ge 1 -and $idx -le $Entries.Count) { return $Entries[$idx - 1] }
    }
    Write-Host "Invalid choice" -ForegroundColor Red
    return $null
}
