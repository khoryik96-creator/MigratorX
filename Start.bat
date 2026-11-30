@echo off
setlocal
"%~dp0HiringPlugMigration.exe" --workspace "%LOCALAPPDATA%\HiringPlugMigration\full-v2" %*
if errorlevel 1 pause
