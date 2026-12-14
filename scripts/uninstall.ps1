<#
.SYNOPSIS
  Remove Sync Desktop from this account, keeping its data.
  App deployment standard v2.4 - https://github.com/dgtvan/local-app-deployment-strategy
#>
[CmdletBinding()]
param(
    [switch]$NoDataWarning,
    [switch]$KeepDependencies,
    [switch]$Force
)

. (Join-Path $PSScriptRoot 'common.ps1')

Write-Host "Uninstalling $AppName"

# 1. Stop the running app, asking first.
Stop-App -Force:$Force
Remove-LegacyInstall -Force:$Force

# 2. Unregister.
if (Get-ItemProperty -Path $RunKey -Name $AppId -ErrorAction SilentlyContinue) {
    Remove-ItemProperty -Path $RunKey -Name $AppId
    Write-Step "Removed the sign-in entry."
}
if (Test-Path $ShortcutPath) {
    Remove-Item -Force $ShortcutPath
    Write-Step "Removed the Start Menu shortcut."
}
$legacyStartup = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Startup\$AppName.lnk"
if (Test-Path $legacyStartup) { Remove-Item -Force $legacyStartup }
if (Get-ScheduledTask -TaskName $AppId -ErrorAction SilentlyContinue) {
    Unregister-ScheduledTask -TaskName $AppId -Confirm:$false
}
$legacyUninstall = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\$AppId"
if (Test-Path $legacyUninstall) { Remove-Item -Recurse -Force $legacyUninstall }

# 3. Delete the installed build, and the app's own dependencies unless asked to keep them.
if (Test-Path $AppDir) {
    Remove-Item -Recurse -Force $AppDir
    Write-Step "Deleted $AppDir"
}
if (-not $KeepDependencies -and (Test-Path $DepsDir)) {
    Remove-Item -Recurse -Force $DepsDir
    Write-Step "Deleted $DepsDir"
}

# 4. Keep the data, and say where it is.
$dataExists = Test-Path $DataDir
if (-not $dataExists -and (Test-Path $AppRoot)) {
    if (-not (Get-ChildItem -Force $AppRoot)) {
        Remove-Item -Force $AppRoot
        if ((Test-Path $RootDir) -and -not (Get-ChildItem -Force $RootDir)) {
            Remove-Item -Force $RootDir
        }
    }
}
if (Test-Path $SharedDeps) {
    Write-Step "Kept shared dependencies: $SharedDeps"
}

if ($dataExists -and -not $NoDataWarning) {
    $destination = $null
    $settings = Join-Path $DataDir 'settings.json'
    if (Test-Path $settings) {
        try { $destination = (Get-Content $settings -Raw | ConvertFrom-Json).destination } catch { }
    }
    Write-Host ""
    Write-Host "WARNING: $AppName data was kept in $DataDir"
    Write-Host "         Delete that folder yourself if you no longer need it."
    if ($destination) {
        Write-Host "         Received photos and videos are in $destination and were not touched."
    }
}
exit 0
