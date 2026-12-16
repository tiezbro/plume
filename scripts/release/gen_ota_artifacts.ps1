# Plume 离线与 CI 发版 OTA 产物与滚动差分生成器入口（Windows PowerShell）。
# 直接委托纯 Go 工具 internal/infra/platform/ota/otagen 执行，遵循 GOWORK=off。

$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Resolve-Path (Join-Path $ScriptDir "..\..")

Push-Location $RepoRoot
try {
    if (-not [string]::IsNullOrWhiteSpace($env:PLUME_OTAGEN_BIN) -and (Test-Path $env:PLUME_OTAGEN_BIN)) {
        & $env:PLUME_OTAGEN_BIN @args
    } else {
        $env:GOWORK = "off"
        $env:CGO_ENABLED = "0"
        & go run ./internal/infra/platform/ota/otagen @args
    }
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
} finally {
    Pop-Location
}
