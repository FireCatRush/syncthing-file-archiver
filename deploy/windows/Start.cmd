@echo off
setlocal
chcp 65001 >nul
if not exist "%~dp0SFA.exe" (
  echo 请先完整解压对应角色的压缩包，再双击 SFA.exe。
  pause
  exit /b 1
)
start "" "%~dp0SFA.exe"
