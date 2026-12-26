# Baut SDR-Nanny fuer Windows in den Ordner fertig\sdr-nanny. Aufruf im Projektordner:
#   powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version 2.2
param([string]$Version = "dev", [string]$Out = "fertig\sdr-nanny") # -Out: anderer Ordner, z. B. solange das Programm laeuft
$ErrorActionPreference = "Stop"
$env:GOEXPERIMENT = "simd"; $env:GOOS = "windows"; $env:GOARCH = "amd64"
New-Item -ItemType Directory -Force "$out\Lizenzen" | Out-Null
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { $env:PATH += ";$env:ProgramFiles\Go\bin" }
go build -trimpath -ldflags "-s -w -X main.build=$Version" -o "$out\sdr-nanny-engine.exe" .
if ($LASTEXITCODE -ne 0) { exit 1 }

# Das Fenster (app/): Qt 6 aus MSYS2, siehe .claude/context/workflows.md
$qt = if ($env:MSYS2_UCRT64) { $env:MSYS2_UCRT64 } else { "C:\msys64\ucrt64" }
$env:PATH = "$qt\bin;$env:PATH"
cmake -S app -B app\build -G Ninja -DCMAKE_BUILD_TYPE=Release | Out-Null
if ($LASTEXITCODE -ne 0) { exit 1 }
cmake --build app\build --target sdr-nanny
if ($LASTEXITCODE -ne 0) { exit 1 }
# Airspy HF+: der Funkteil laedt die DLL zur Laufzeit, ohne sie fehlt nur dieses Geraet.
if (Test-Path "$qt\include\libusb-1.0\libusb.h") {
    cmake --build app\build --target airspyhf
    if ($LASTEXITCODE -ne 0) { exit 1 }
    Copy-Item app\build\airspyhf.dll $out
    Copy-Item app\airspyhf\LICENSE.BSD "$out\Lizenzen\airspyhf-LICENSE.txt"
} else {
    Write-Warning "libusb fehlt (pacman -S mingw-w64-ucrt-x86_64-libusb): das Paket enthaelt keine Unterstuetzung fuer den Airspy HF+"
}
Copy-Item app\build\sdr-nanny.exe $out
python packaging\deploy.py $out "$qt"
if ($LASTEXITCODE -ne 0) { exit 1 }
Copy-Item LIESMICH.md, NOTICE.md, LICENSE, "packaging\*.bat" $out
if (-not (Test-Path "$out\sdr-nanny.conf")) { Copy-Item packaging\sdr-nanny.conf $out }
Copy-Item internal\xiph\LICENSE "$out\Lizenzen\goxiph-LICENSE.txt"
Copy-Item internal\xiph\NOTICE "$out\Lizenzen\goxiph-NOTICE.txt"
