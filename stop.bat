@echo off
echo ========================================
echo fk150 Stop Script
echo ========================================
echo.

taskkill /IM fk150.exe /F >nul 2>nul

if %ERRORLEVEL% equ 0 (
    echo [OK] fk150.exe stopped.
) else (
    echo [INFO] fk150.exe is not running.
)

echo.
pause
