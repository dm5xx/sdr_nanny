@echo off
rem Startet SDR-Nanny und legt Protokoll und Aufnahmen der SunSDR-Sendungen in den Ordner Diagnose.
cd /d "%~dp0"
:laeuft
tasklist /fi "imagename eq sdr-nanny.exe" | findstr /i "sdr-nanny.exe" >nul
if errorlevel 1 goto start
echo SDR-Nanny laeuft noch. Bitte erst ganz beenden, dann hier eine Taste druecken.
pause >nul
goto laeuft
:start
if not exist Diagnose mkdir Diagnose
set "SDR_NANNY_RECORD=%~dp0Diagnose"
start "" sdr-nanny.exe
