@echo off
setlocal

set "ROOT_DIR=%~dp0.."
pushd "%ROOT_DIR%"

set "OUT_DIR=%OUT_DIR%"
if "%OUT_DIR%"=="" set "OUT_DIR=dist"
set "BIN_NAME=opensirius-server-linux-amd64"

if not exist "%OUT_DIR%" mkdir "%OUT_DIR%"

echo [build-artifact] vetting...
go vet ./...
if errorlevel 1 (
    popd
    exit /b 1
)

echo [build-artifact] building Linux x64 binary (%OUT_DIR%\%BIN_NAME%)...
set "CGO_ENABLED=0"
set "GOOS=linux"
set "GOARCH=amd64"
go build -trimpath -ldflags="-s -w" -o "%OUT_DIR%\%BIN_NAME%" .\cmd\server
if errorlevel 1 (
    popd
    exit /b 1
)

echo [build-artifact] done: %CD%\%OUT_DIR%\%BIN_NAME%
popd
endlocal
