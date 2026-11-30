@echo off
setlocal
"%~dp0HiringPlugMigration.exe" --pilot --workspace "%LOCALAPPDATA%\HiringPlugMigration\pilot-v2" %*
if errorlevel 1 pause
