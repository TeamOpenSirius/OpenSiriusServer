@echo off
setlocal

set "ROOT_DIR=%~dp0.."
pushd "%ROOT_DIR%"

set "CFG=%~1"
if "%CFG%"=="" (
    if not "%CONFIG_PATH%"=="" (
        set "CFG=%CONFIG_PATH%"
    ) else (
        set "CFG=config.yaml"
    )
)

echo [run-dev] starting OpenSiriusServer with config: %CFG%
go run .\cmd\server -config "%CFG%"
set "RC=%ERRORLEVEL%"

popd
endlocal & exit /b %RC%
