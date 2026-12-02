@echo off
rem Double-click: opens the SyncForever window. With arguments: runs a command, e.g. SyncForever.bat status
setlocal
set "PY=py -3"
set "PYW=pyw -3"
where py >nul 2>nul || ( set "PY=python" & set "PYW=pythonw" )
%PY% --version >nul 2>nul
if errorlevel 1 (
  echo Python is not installed. Install it from https://www.python.org/downloads/ ^(tick "Add python.exe to PATH"^), then run this again.
  pause
  exit /b 1
)
if "%~1"=="" (
  %PY% -c "import tkinter" >nul 2>nul
  if errorlevel 1 (
    echo This Python has no window support ^(tkinter^). Reinstall Python from python.org with "tcl/tk and IDLE" ticked.
    pause
    exit /b 1
  )
  start "" %PYW% "%~dp0SyncForever.pyw"
  exit /b 0
)
%PY% "%~dp0syncforever.py" %*
echo.
pause
