@echo off
setlocal enabledelayedexpansion
rem App deployment standard v2.4 wrapper: /quiet skips the final pause.
rem %~dp0 is captured before any shift, because shift moves %0 as well.
set "HERE=%~dp0"
set "QUIET="
set "ARGS="
if /I "%~1"=="/quiet" (
    set "QUIET=1"
    shift
)
:collect
if "%~1"=="" goto run
set "ARGS=!ARGS! %1"
shift
goto collect
:run
powershell -NoProfile -ExecutionPolicy Bypass -File "!HERE!scripts\uninstall.ps1" !ARGS!
set "RC=!ERRORLEVEL!"
if not defined QUIET pause
exit /b !RC!
