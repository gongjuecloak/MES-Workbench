@echo off
setlocal
cd /d "%~dp0"
powershell.exe -NoProfile -File "%~dp0release-manager.ps1" %*
if errorlevel 1 echo FAILED
pause
