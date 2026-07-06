@echo off
echo ========================================
echo fk150 Build Script
echo ========================================
echo.

REM 检查 Go 是否安装
where go >nul 2>nul
if %ERRORLEVEL% neq 0 (
    echo [ERROR] Go not found. Please install Go from https://go.dev/dl/
    exit /b 1
)

echo [1/2] Building fk150.exe ...
go build -ldflags="-s -w" -o fk150.exe .

if %ERRORLEVEL% neq 0 (
    echo [ERROR] Build failed!
    exit /b 1
)

echo [2/2] Build complete!
echo.
echo Output: fk150.exe
echo.
echo Usage:
echo   fk150.exe              - Run server
echo   config.json            - Configuration file (optional)
echo.
echo Deploy:
echo   Copy fk150.exe and config.json to target server
echo   Run as Administrator (required for Hyper-V)
echo.
pause
