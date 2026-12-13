<#
.SYNOPSIS
  Build PhotoSync But Free into dist\.
  App deployment standard v2.4 - https://github.com/dgtvan/local-app-deployment-strategy
#>
[CmdletBinding()]
param()

. (Join-Path $PSScriptRoot 'common.ps1')

Write-Host "Building $AppName"

# Nothing from an earlier build may survive into this one.
if (Test-Path $DistDir) { Remove-Item -Recurse -Force $DistDir }
New-Item -ItemType Directory -Path $DistDir | Out-Null

$go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $go) {
    $candidate = Join-Path $env:ProgramFiles 'Go\bin\go.exe'
    if (Test-Path $candidate) { $go = $candidate }
}
if (-not $go) {
    Write-Host "Go is not installed. Install it with: winget install GoLang.Go"
    exit 1
}

Write-Step "go build (release)"
Push-Location $RepoRoot
try {
    # -H windowsgui keeps a console window from appearing behind the tray icon.
    & $go build -trimpath -ldflags '-s -w -H windowsgui' -o (Join-Path $DistDir $ExeName) ./cmd/photosyncbutfree
    if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}

$exe = Join-Path $DistDir $ExeName
if (-not (Test-Path $exe)) {
    Write-Host "Build did not produce $exe"
    exit 1
}

# The app ships everything it needs in app\: no dependencies, no components.
@{ dependencies = @(); components = @() } | ConvertTo-Json |
    Set-Content -Path (Join-Path $DistDir 'requirements.json') -Encoding utf8

Write-Host "Built $([math]::Round((Get-Item $exe).Length / 1MB, 1)) MB -> $exe"
exit 0
