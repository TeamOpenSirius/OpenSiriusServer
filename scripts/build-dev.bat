@echo off
setlocal enabledelayedexpansion

set "ROOT_DIR=%~dp0.."
pushd "%ROOT_DIR%"

if not exist dist mkdir dist

echo [build-dev] running go vet...
go vet ./...
if errorlevel 1 (
    popd
    exit /b 1
)

echo [build-dev] building local dev binary...
go build -o dist\opensirius-server.exe .\cmd\server
if errorlevel 1 (
    popd
    exit /b 1
)

echo [build-dev] done: %CD%\dist\opensirius-server.exe
popd
endlocal
