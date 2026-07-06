@echo off
echo ========================================
echo fk150 Start Script
echo ========================================
echo.

REM Check administrator privileges (Hyper-V requires it)
net session >nul 2>nul
if %ERRORLEVEL% neq 0 (
    echo [ERROR] Administrator required. Right-click and "Run as administrator".
    pause
    exit /b 1
)

REM Check if already running
tasklist /FI "IMAGENAME eq fk150.exe" 2>nul | find /I "fk150.exe" >nul
if %ERRORLEVEL% equ 0 (
    echo [WARN] fk150.exe is already running.
    pause
    exit /b 0
)

REM Check if exe exists
if not exist "fk150.exe" (
    echo [ERROR] fk150.exe not found. Run build.bat first.
    pause
    exit /b 1
)

REM Config check
if not exist "config.json" (
    echo [WARN] config.json not found, using defaults.
) else (
    echo [INFO] config.json found.
)

echo [1/2] Starting fk150.exe ...

REM Start in background, append log to fk150.log
start "" /B fk150.exe >> fk150.log 2>&1

REM Wait for startup
timeout /t 2 /nobreak >nul

REM Verify
tasklist /FI "IMAGENAME eq fk150.exe" 2>nul | find /I "fk150.exe" >nul
if %ERRORLEVEL% equ 0 (
    echo [2/2] fk150.exe started successfully.
    echo       Log: fk150.log
    echo       Stop: stop.bat
) else (
    echo [ERROR] Start failed. Check fk150.log
)

echo.
pause
