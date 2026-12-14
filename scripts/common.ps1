# Shared definitions for the deployment scripts.
# App deployment standard v2.4 - https://github.com/dgtvan/local-app-deployment-strategy

$ErrorActionPreference = 'Stop'

$AppId     = 'SyncDesktop'
$AppName   = 'Sync Desktop'
$Publisher = 'VanDang'
$ExeName   = 'syncdesktop.exe'

$RepoRoot   = Split-Path -Parent $PSScriptRoot
$DistDir    = Join-Path $RepoRoot 'dist'
$RootDir    = Join-Path $env:LOCALAPPDATA $Publisher
$AppRoot    = Join-Path $RootDir $AppId
$AppDir     = Join-Path $AppRoot 'app'
$DataDir    = Join-Path $AppRoot 'data'
$DepsDir    = Join-Path $AppRoot 'dependencies'
$SharedDeps = Join-Path $RootDir 'dependencies'

# The identity this app used before it was renamed to Sync Desktop.
$LegacyAppId   = 'PhotoSyncButFree'
$LegacyAppName = 'PhotoSync But Free'
$LegacyExeName = 'photosyncbutfree.exe'
$LegacyAppRoot = Join-Path $RootDir $LegacyAppId

$RunKey       = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$StartMenuDir = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs'
$ShortcutPath = Join-Path $StartMenuDir "$AppName.lnk"

# Every launch uses this exact command, with both paths written out in full.
function Get-LaunchTarget { Join-Path $AppDir $ExeName }
function Get-LaunchArguments { "--data-dir `"$DataDir`"" }
function Get-LaunchCommand { '"{0}" {1}' -f (Get-LaunchTarget), (Get-LaunchArguments) }

function Write-Step { param([string]$Message) Write-Host "  $Message" }

# Ask the running app to close and wait for its answer. Returns one of
# 'none', 'closed', 'refused', 'noanswer'.
function Request-AppExit {
    $running = Get-Process -Name ([IO.Path]::GetFileNameWithoutExtension($ExeName)) `
        -ErrorAction SilentlyContinue
    if (-not $running) { return 'none' }

    try {
        $exitEvent = [System.Threading.EventWaitHandle]::OpenExisting("Local\$AppId-Exit")
    } catch {
        return 'noanswer'   # running, but older than the close-request contract
    }
    $refused = $null
    try {
        $refused = [System.Threading.EventWaitHandle]::OpenExisting("Local\$AppId-ExitRefused")
    } catch { }

    $null = $exitEvent.Set()

    $deadline = (Get-Date).AddSeconds(10)
    while ((Get-Date) -lt $deadline) {
        if ($refused -and $refused.WaitOne(0)) { return 'refused' }
        $still = Get-Process -Id $running.Id -ErrorAction SilentlyContinue
        if (-not $still) { return 'closed' }
        Start-Sleep -Milliseconds 200
    }
    return 'noanswer'
}

# Stop the app before changing its files. Exits 3 if it is busy and -Force was not given.
function Stop-App {
    param([switch]$Force)

    switch (Request-AppExit) {
        'none'    { return }
        'closed'  { Write-Step "Closed the running app."; return }
        'refused' {
            if (-not $Force) {
                Write-Host "$AppName is busy (a transfer is in progress). Let it finish or close it, then run this again, or use -Force."
                exit 3
            }
        }
        'noanswer' {
            if (-not $Force) {
                Write-Host "$AppName did not answer the close request. Close it and run this again, or use -Force."
                exit 3
            }
        }
    }

    Write-Step "Forcing the app to close."
    Get-Process -Name ([IO.Path]::GetFileNameWithoutExtension($ExeName)) -ErrorAction SilentlyContinue |
        Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 500
}

# Remove the install made under the old PhotoSyncButFree identity and bring its data
# over. Without this, the old build keeps starting at sign-in and holding port 35722.
function Remove-LegacyInstall {
    param([switch]$Force)

    $legacyProcess  = Get-Process -Name ([IO.Path]::GetFileNameWithoutExtension($LegacyExeName)) `
        -ErrorAction SilentlyContinue
    $legacyRunValue = Get-ItemProperty -Path $RunKey -Name $LegacyAppId -ErrorAction SilentlyContinue
    $legacyShortcut = Join-Path $StartMenuDir "$LegacyAppName.lnk"
    if (-not $legacyProcess -and -not $legacyRunValue -and
        -not (Test-Path $LegacyAppRoot) -and -not (Test-Path $legacyShortcut)) { return }

    Write-Step "Removing the earlier $LegacyAppName install."

    if ($legacyProcess) {
        $closed = $false
        try {
            $exitEvent = [System.Threading.EventWaitHandle]::OpenExisting("Local\$LegacyAppId-Exit")
            $refused = $null
            try {
                $refused = [System.Threading.EventWaitHandle]::OpenExisting("Local\$LegacyAppId-ExitRefused")
            } catch { }
            $null = $exitEvent.Set()
            $deadline = (Get-Date).AddSeconds(10)
            while ((Get-Date) -lt $deadline) {
                if ($refused -and $refused.WaitOne(0)) { break }
                if (-not (Get-Process -Id $legacyProcess.Id -ErrorAction SilentlyContinue)) {
                    $closed = $true
                    break
                }
                Start-Sleep -Milliseconds 200
            }
        } catch { }
        if (-not $closed) {
            if (-not $Force) {
                Write-Host "$LegacyAppName is still running and did not close (it may be busy with a transfer)."
                Write-Host "Let it finish or close it, then run this again, or use -Force."
                exit 3
            }
            Get-Process -Id $legacyProcess.Id -ErrorAction SilentlyContinue |
                Stop-Process -Force -ErrorAction SilentlyContinue
            Start-Sleep -Milliseconds 500
        }
    }

    if ($legacyRunValue) { Remove-ItemProperty -Path $RunKey -Name $LegacyAppId }
    if (Test-Path $legacyShortcut) { Remove-Item -Force $legacyShortcut }

    # Settings and logs move across, so the destination folder and history survive.
    $legacyData = Join-Path $LegacyAppRoot 'data'
    if (Test-Path $legacyData) {
        if (-not (Test-Path $DataDir)) {
            New-Item -ItemType Directory -Path $AppRoot -Force | Out-Null
            Move-Item $legacyData $DataDir
            Write-Step "Moved the old data folder to $DataDir"
        } else {
            $legacySettings = Join-Path $legacyData 'settings.json'
            $target = Join-Path $DataDir 'settings.json'
            if ((Test-Path $legacySettings) -and -not (Test-Path $target)) {
                Copy-Item $legacySettings $target
                Write-Step "Brought the old settings over from $legacySettings"
            }
        }
    }

    if (Test-Path $LegacyAppRoot) {
        Remove-Item -Recurse -Force $LegacyAppRoot
        Write-Step "Deleted $LegacyAppRoot"
    }
}
