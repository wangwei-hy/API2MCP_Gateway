#Requires -Version 5.1
<#
.SYNOPSIS
    API2MCP Gateway Windows 质量门禁脚本（与 scripts/quality-gate.sh 语义对齐）。

.DESCRIPTION
    在 Windows PowerShell 5.1+ 上执行质量门禁，作为 scripts/quality-gate.sh 的等价实现。
    报告写入 <ReportDir>/<level>-yyyyMMdd-HHmmss.log（UTF-8）。

    步骤：
      commit        : go.mod 检查 -> 收集 .go 清单 -> gofmt -l -> go build ./... -> go test ./...
      merge/release : commit 步骤 + go vet ./... + go test -race ./...
      release       : merge 步骤 + INTEGRATION_TEST_CMD / E2E_TEST_CMD（仅环境变量存在时执行）
      govulncheck   : 未安装时显式记录为「未执行」，非阻断，且不得视为通过

    退出码：
      0  成功
      1  Go 格式检查失败（含实际纳入的 .go 清单为空）
      2  缺少 go.mod
      其他 失败步骤自身的非 0 退出码

.NOTES
    已知环境限制（见 docs/plan/implementation-plan-v0.1.md §2.1）：
      - 本机无 bash/WSL，故以本脚本作为 Windows 主入口；CI 仍使用 .sh。
      - 本机无 cgo/gcc，`go test -race ./...` 会真实失败；脚本不得跳过或改写为通过。
      - 本机未安装 govulncheck，报告显式记录「未执行」，不得视为通过。
#>
[CmdletBinding()]
param(
    [ValidateSet('commit', 'merge', 'release')]
    [string]$Level = 'commit',

    [string]$ReportDir = 'artifacts/quality-gate'
)

# 保持非终止错误语义，避免原生命令的 stderr 中断门禁。
$ErrorActionPreference = 'Continue'
$OutputEncoding = [System.Text.Encoding]::UTF8
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch { }

$script:ReportFile = $null

function Write-ReportLine {
    param([AllowEmptyString()][string]$Message = '')
    Write-Host $Message
    if ($script:ReportFile) {
        Add-Content -LiteralPath $script:ReportFile -Value $Message -Encoding UTF8
    }
}

function Write-ReportBlock {
    param([AllowEmptyString()][string]$Text = '')
    if ([string]::IsNullOrEmpty($Text)) { return }
    Write-Host $Text
    if ($script:ReportFile) {
        Add-Content -LiteralPath $script:ReportFile -Value $Text -Encoding UTF8
    }
}

function ConvertTo-ProcessArgument {
    param([AllowEmptyString()][string]$Argument)
    if ([string]::IsNullOrEmpty($Argument)) { return '""' }
    if ($Argument -match '[\s"]') {
        return '"' + ($Argument -replace '"', '\"') + '"'
    }
    return $Argument
}

function Invoke-NativeCapture {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [string[]]$Arguments = @()
    )

    $tmpDir = [System.IO.Path]::GetTempPath()
    $tmpOut = Join-Path $tmpDir ([System.IO.Path]::GetRandomFileName())
    $tmpErr = Join-Path $tmpDir ([System.IO.Path]::GetRandomFileName())

    $result = [pscustomobject]@{
        ExitCode = 1
        StdOut   = ''
        StdErr   = ''
        Error    = $null
    }

    $argList = @()
    foreach ($a in $Arguments) { $argList += (ConvertTo-ProcessArgument $a) }

    try {
        $proc = Start-Process -FilePath $FilePath -ArgumentList $argList -NoNewWindow -Wait -PassThru `
            -RedirectStandardOutput $tmpOut -RedirectStandardError $tmpErr
        $result.ExitCode = $proc.ExitCode
        if (Test-Path -LiteralPath $tmpOut) {
            $result.StdOut = [System.IO.File]::ReadAllText($tmpOut)
        }
        if (Test-Path -LiteralPath $tmpErr) {
            $result.StdErr = [System.IO.File]::ReadAllText($tmpErr)
        }
    } catch {
        $result.ExitCode = 1
        $result.Error = $_.Exception.Message
    } finally {
        Remove-Item -LiteralPath $tmpOut -Force -ErrorAction SilentlyContinue
        Remove-Item -LiteralPath $tmpErr -Force -ErrorAction SilentlyContinue
    }

    return $result
}

function Invoke-Step {
    param(
        [Parameter(Mandatory = $true)][string]$Label,
        [Parameter(Mandatory = $true)][string]$FilePath,
        [string[]]$Arguments = @(),
        [string]$DisplayCommand = ''
    )

    Write-ReportLine ("===== {0} =====" -f $Label)
    if ([string]::IsNullOrEmpty($DisplayCommand)) {
        $DisplayCommand = "{0} {1}" -f $FilePath, ($Arguments -join ' ')
    }
    Write-ReportLine ("+ {0}" -f $DisplayCommand)

    $r = Invoke-NativeCapture -FilePath $FilePath -Arguments $Arguments
    if ($r.Error) { Write-ReportLine ("执行异常：{0}" -f $r.Error) }
    if ($r.StdOut) { Write-ReportBlock $r.StdOut }
    if ($r.StdErr) { Write-ReportBlock $r.StdErr }
    Write-ReportLine ("退出码：{0}" -f $r.ExitCode)

    if ($r.ExitCode -ne 0) {
        Write-ReportLine ("质量门禁失败：{0}" -f $Label)
        exit $r.ExitCode
    }
}

function Get-GoFileManifest {
    $files = @()
    $gitSucceeded = $false

    try {
        $raw = & git ls-files "*.go" 2>$null
        $gitExit = $LASTEXITCODE
        if ($gitExit -eq 0) {
            $files = @($raw | Where-Object { -not [string]::IsNullOrWhiteSpace([string]$_) })
            $gitSucceeded = $true
        }
    } catch {
        $gitSucceeded = $false
    }

    $usedFallback = $false
    if (-not $gitSucceeded -or $files.Count -eq 0) {
        # 与 .sh 的 find 回退对齐：命令失败或输出为空均回退，并排除 vendor。
        $usedFallback = $true
        $files = @(
            Get-ChildItem -Path . -Recurse -Filter *.go -File -ErrorAction SilentlyContinue |
                Where-Object { $_.FullName -notmatch '[\\/]vendor[\\/]' } |
                ForEach-Object { $_.FullName }
        )
    }

    $files = @($files | ForEach-Object { [string]$_ } | Sort-Object -Unique)
    return [pscustomobject]@{
        Files        = $files
        UsedFallback = $usedFallback
    }
}

function Invoke-FormatCheck {
    param([string[]]$GoFiles)

    Write-ReportLine "===== Go 格式检查 ====="

    $batchSize = 100
    $sawOutput = $false
    $failedCode = 0

    for ($i = 0; $i -lt $GoFiles.Count; $i += $batchSize) {
        $end = [Math]::Min($i + $batchSize - 1, $GoFiles.Count - 1)
        $batch = @($GoFiles[$i..$end])

        Write-ReportLine ("+ gofmt -l {0}" -f ($batch -join ' '))
        $r = Invoke-NativeCapture -FilePath "gofmt" -Arguments (@("-l") + $batch)
        if ($r.Error) { Write-ReportLine ("执行异常：{0}" -f $r.Error) }
        if ($r.StdOut) { Write-ReportBlock $r.StdOut; $sawOutput = $true }
        if ($r.StdErr) { Write-ReportBlock $r.StdErr; $sawOutput = $true }
        Write-ReportLine ("退出码：{0}" -f $r.ExitCode)
        if ($r.ExitCode -ne 0) { $failedCode = $r.ExitCode }
    }

    if ($sawOutput -or $failedCode -ne 0) {
        Write-ReportLine "质量门禁失败：Go 格式检查"
        exit 1
    }
}

function Invoke-Govulncheck {
    param([string]$Level)

    $gv = Get-Command govulncheck -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -eq $gv) {
        Write-ReportLine "govulncheck 未安装：该项未执行，不能视为通过。"
        if ($Level -ne 'commit') {
            Write-ReportLine "govulncheck 为可选检查：merge/release 级按计划显式记录并降级为非阻断；结论不得标注为通过。"
        }
        return
    }

    if ($Level -eq 'commit') {
        # 与 .sh 一致：commit 级不执行 govulncheck，因此不会阻断 commit。
        Write-ReportLine "govulncheck 已安装：commit 级不阻断，本次不执行（merge/release 级执行）。"
        return
    }

    Invoke-Step -Label "依赖漏洞检查" -FilePath $gv.Source -Arguments @("./...") -DisplayCommand "govulncheck ./..."
}

function Invoke-ReleaseCommand {
    param(
        [Parameter(Mandatory = $true)][string]$EnvName,
        [Parameter(Mandatory = $true)][string]$Label
    )

    $value = [Environment]::GetEnvironmentVariable($EnvName, 'Process')
    if ([string]::IsNullOrWhiteSpace($value)) {
        Write-ReportLine ("未设置 {0}：{1}未配置，未执行。" -f $EnvName, $Label)
        return
    }

    Write-ReportLine ("已配置 {0}：执行{1}（受信任环境变量）。" -f $EnvName, $Label)

    # 环境变量是命令字符串；使用 -EncodedCommand 避免引号/空白被错误拆分。
    $encoded = [Convert]::ToBase64String([System.Text.Encoding]::Unicode.GetBytes($value))
    $psCmd = Get-Command powershell -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -ne $psCmd) { $psPath = $psCmd.Source } else { $psPath = 'powershell.exe' }

    Invoke-Step -Label $Label -FilePath $psPath `
        -Arguments @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $encoded) `
        -DisplayCommand $value
}

# ---------------------------------------------------------------------------
# 初始化报告
# ---------------------------------------------------------------------------
try {
    if (-not (Test-Path -LiteralPath $ReportDir)) {
        New-Item -ItemType Directory -Force -Path $ReportDir | Out-Null
    }
} catch {
    Write-Host ("错误：无法创建报告目录 {0}：{1}" -f $ReportDir, $_.Exception.Message)
    exit 2
}

$timestamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$script:ReportFile = Join-Path $ReportDir ("{0}-{1}.log" -f $Level, $timestamp)

Write-ReportLine ("质量门禁开始（级别：{0}）" -f $Level)
Write-ReportLine ("时间：{0}" -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'))
Write-ReportLine ("工作目录：{0}" -f (Get-Location).Path)
Write-ReportLine ""

# ---------------------------------------------------------------------------
# 前置：go.mod
# ---------------------------------------------------------------------------
if (-not (Test-Path -LiteralPath "go.mod" -PathType Leaf)) {
    Write-ReportLine "错误：当前目录不存在 go.mod，请在 Go 项目根目录运行。"
    Write-ReportLine "质量门禁失败：go.mod 检查"
    exit 2
}

# ---------------------------------------------------------------------------
# .go 文件清单（报告必须非空）
# ---------------------------------------------------------------------------
Write-ReportLine "===== 收集 .go 文件清单 ====="
Write-ReportLine '+ git ls-files "*.go"'
$manifest = Get-GoFileManifest

if ($manifest.UsedFallback) {
    Write-ReportLine "清单来源：git ls-files 命令失败或输出为空，已回退 Get-ChildItem -Recurse -Filter *.go -File（排除 vendor）。"
} else {
    Write-ReportLine "清单来源：git ls-files。"
}

Write-ReportLine "----- 实际纳入的 .go 清单 -----"
foreach ($f in $manifest.Files) { Write-ReportLine $f }
Write-ReportLine ("----- 实际纳入的 .go 清单结束（共 {0} 个）-----" -f $manifest.Files.Count)

if ($manifest.Files.Count -eq 0) {
    Write-ReportLine "质量门禁失败：Go 格式检查"
    Write-ReportLine "原因：实际纳入的 .go 清单为空，无法执行格式检查。"
    exit 1
}

# ---------------------------------------------------------------------------
# commit 级步骤
# ---------------------------------------------------------------------------
Invoke-FormatCheck -GoFiles $manifest.Files
Invoke-Step -Label "Go 编译检查" -FilePath "go" -Arguments @("build", "./...") -DisplayCommand "go build ./..."
Invoke-Step -Label "Go 单元测试" -FilePath "go" -Arguments @("test", "./...") -DisplayCommand "go test ./..."

# ---------------------------------------------------------------------------
# merge/release 级步骤
# ---------------------------------------------------------------------------
if ($Level -eq 'merge' -or $Level -eq 'release') {
    Invoke-Step -Label "静态检查" -FilePath "go" -Arguments @("vet", "./...") -DisplayCommand "go vet ./..."
    Invoke-Step -Label "竞态检测" -FilePath "go" -Arguments @("test", "-race", "./...") -DisplayCommand "go test -race ./..."
}

Invoke-Govulncheck -Level $Level

# ---------------------------------------------------------------------------
# release 级步骤
# ---------------------------------------------------------------------------
if ($Level -eq 'release') {
    Invoke-ReleaseCommand -EnvName 'INTEGRATION_TEST_CMD' -Label '集成测试'
    Invoke-ReleaseCommand -EnvName 'E2E_TEST_CMD' -Label '端到端测试'
}

# ---------------------------------------------------------------------------
# 成功
# ---------------------------------------------------------------------------
Write-ReportLine ""
Write-ReportLine ("质量门禁执行完毕。报告：{0}" -f [System.IO.Path]::GetFullPath($script:ReportFile))
exit 0
