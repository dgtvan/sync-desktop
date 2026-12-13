<#
.SYNOPSIS
  Build, uninstall and install in one go.
  App deployment standard v2.4 - https://github.com/dgtvan/local-app-deployment-strategy
#>
[CmdletBinding()]
param([switch]$Force)

. (Join-Path $PSScriptRoot 'common.ps1')

# A failed build stops everything before the installed app is touched.
& (Join-Path $PSScriptRoot 'build.ps1')
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

& (Join-Path $PSScriptRoot 'uninstall.ps1') -NoDataWarning -KeepDependencies -Force:$Force
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

& (Join-Path $PSScriptRoot 'install.ps1') -Force:$Force
exit $LASTEXITCODE
