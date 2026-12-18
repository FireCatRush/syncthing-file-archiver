@echo off
setlocal
chcp 65001 >nul
pushd "%~dp0" || exit /b 1
if exist ".\server.exe" if exist ".\client.exe" (
    echo 两种角色需要分别解压到不同的目录。
    goto fail
)
if exist ".\server.exe" (
    ".\server.exe"
) else if exist ".\client.exe" (
    ".\client.exe"
) else (
    echo 请先完整解压对应角色的压缩包。
    goto fail
)
if errorlevel 1 goto fail
popd
exit /b 0
:fail
pause
popd
exit /b 1
