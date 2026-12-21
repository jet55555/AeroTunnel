@echo off
chcp 65001 >nul
cd /d "%~dp0"
rem Default: auto-download GitHub latest Release and upgrade in place (data preserved).
rem Offline: update-client.bat -NewExe .\aerotunnel-client-windows-amd64.exe
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0update-client.ps1" -InstallDir "%~dp0." %*
echo.
pause
