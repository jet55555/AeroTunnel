@echo off
chcp 65001 >nul
cd /d "%~dp0"
rem Requires aerotunnel-client-windows-amd64.exe (new build) in this folder.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0update-client.ps1" -InstallDir "%~dp0."
echo.
pause
