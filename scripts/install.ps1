<#
.SYNOPSIS
  Install the build in dist\ for this account and start it.
  App deployment standard v2.4 - https://github.com/dgtvan/local-app-deployment-strategy
.DESCRIPTION
  Sync Desktop is a resident app: it must already be listening when the phone
  sends, so it starts at sign-in through the HKCU Run value.
#>
[CmdletBinding()]
param(
    [switch]$NoStart,
    [switch]$Force
)

. (Join-Path $PSScriptRoot 'common.ps1')

Write-Host "Installing $AppName"

# 1. A build must exist.
$exe = Join-Path $DistDir $ExeName
if (-not (Test-Path $exe)) {
    Write-Host "No build found at $exe. Run build.cmd first."
    exit 1
}

# 2. Prerequisites: the app is a single static binary, so there is nothing to provision.
# 3. Components: none required (see dist\requirements.json).
$reqPath = Join-Path $DistDir 'requirements.json'
if (Test-Path $reqPath) {
    $req = Get-Content $reqPath -Raw | ConvertFrom-Json
    foreach ($component in @($req.components)) {
        if (-not $component) { continue }
        $versionDir = Join-Path $RootDir "components\$($component.id)\$($component.version)"
        if (-not (Test-Path $versionDir)) {
            Write-Host "Required component $($component.id) $($component.version) is not installed."
            Write-Host "Run its install.cmd first: $($component.install)"
            exit 1
        }
    }
}

# 4. Stop the running app, asking first.
Stop-App -Force:$Force
Remove-LegacyInstall -Force:$Force

# 5. Mirror the build into the app folder.
#    The guard matters: /MIR on a wrong path would delete the data folder with it.
$leaf   = Split-Path -Leaf $AppDir
$parent = Split-Path -Leaf (Split-Path -Parent $AppDir)
$grand  = Split-Path -Leaf (Split-Path -Parent (Split-Path -Parent $AppDir))
if ($leaf -ne 'app' -or $parent -ne $AppId -or $grand -ne $Publisher) {
    Write-Host "Refusing to mirror into $AppDir (expected ...\$Publisher\$AppId\app)."
    exit 1
}
New-Item -ItemType Directory -Path $AppDir -Force | Out-Null
Write-Step "Copying the build to $AppDir"
$null = robocopy $DistDir $AppDir /MIR /NFL /NDL /NJH /NJS /NP
if ($LASTEXITCODE -ge 8) {
    Write-Host "Copy failed (robocopy exit code $LASTEXITCODE)."
    exit 1
}
$global:LASTEXITCODE = 0

# 6. Register: Start Menu shortcut and, as a resident app, the Run value.
New-Item -ItemType Directory -Path $StartMenuDir -Force | Out-Null
$shell    = New-Object -ComObject WScript.Shell
$shortcut = $shell.CreateShortcut($ShortcutPath)
$shortcut.TargetPath       = Get-LaunchTarget
$shortcut.Arguments        = Get-LaunchArguments
$shortcut.WorkingDirectory = $AppDir
$shortcut.IconLocation     = Get-LaunchTarget
$shortcut.Description      = "Receive photos and videos from the PhotoSync app"
$shortcut.Save()
Write-Step "Start Menu shortcut: $ShortcutPath"

New-Item -Path $RunKey -Force | Out-Null
Set-ItemProperty -Path $RunKey -Name $AppId -Value (Get-LaunchCommand)
Write-Step "Starts at sign-in (HKCU Run value $AppId)"

# 7. Clean up anything an older install method left behind.
$legacyStartup = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Startup\$AppName.lnk"
if (Test-Path $legacyStartup) {
    Remove-Item -Force $legacyStartup
    Write-Step "Removed a Startup-folder shortcut."
}
$legacyTask = Get-ScheduledTask -TaskName $AppId -ErrorAction SilentlyContinue
if ($legacyTask) {
    Unregister-ScheduledTask -TaskName $AppId -Confirm:$false
    Write-Step "Removed a scheduled task."
}
$legacyUninstall = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\$AppId"
if (Test-Path $legacyUninstall) {
    Remove-Item -Recurse -Force $legacyUninstall
    Write-Step "Removed the old Settings > Apps entry."
}
# v2.0-2.1 kept the app outside the publisher folder.
$legacyAppDir = Join-Path $env:LOCALAPPDATA "$AppId\app"
if (Test-Path $legacyAppDir) {
    Remove-Item -Recurse -Force $legacyAppDir
    Write-Step "Removed the old install at $legacyAppDir"
}
# Settings used to be written to Roaming by the pre-standard build.
$legacySettings = Join-Path $env:APPDATA "$AppId\config.json"
if (Test-Path $legacySettings) {
    New-Item -ItemType Directory -Path $DataDir -Force | Out-Null
    $target = Join-Path $DataDir 'settings.json'
    if (-not (Test-Path $target)) {
        Copy-Item $legacySettings $target
        Write-Step "Brought the old settings over from $legacySettings"
    }
}

# 8. Start it.
if ($NoStart) {
    Write-Host "Installed. Not started (-NoStart)."
    exit 0
}
Start-Process -FilePath (Get-LaunchTarget) `
    -ArgumentList "--data-dir", $DataDir -WorkingDirectory $AppDir
Write-Host "Installed and running. Data folder: $DataDir"
exit 0
