@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
set "HL_SETUP=%~f0"
set "HL_ROOT=%~dp0ROOT"
set "HL_MODE=MODE"
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -NonInteractive -Command "try { $content=[IO.File]::ReadAllText($env:HL_SETUP,[Text.Encoding]::UTF8); & ([ScriptBlock]::Create(($content -split '(?m)^#HL_ACTION\r?$',2)[1])) } catch { Write-Host $_.Exception.Message; exit 1 }"
set "result=%errorlevel%"
echo.
pause
exit /b %result%

#HL_ACTION
