# Baut SDR-Nanny fuer Windows in den Ordner fertig\sdr-nanny. Aufruf im Projektordner:
#   powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version 2.2
param([string]$Version = "dev")
$ErrorActionPreference = "Stop"
$env:GOEXPERIMENT = "simd"; $env:GOOS = "windows"; $env:GOARCH = "amd64"
$out = "fertig\sdr-nanny"
New-Item -ItemType Directory -Force "$out\Lizenzen" | Out-Null
go build -trimpath -ldflags "-s -w -X main.build=$Version" -o "$out\sdr-nanny.exe" .
if ($LASTEXITCODE -ne 0) { exit 1 }
Copy-Item LIESMICH.md, NOTICE.md, LICENSE, "packaging\*.bat" $out
if (-not (Test-Path "$out\sdr-nanny.conf")) { Copy-Item packaging\sdr-nanny.conf $out }
Copy-Item internal\xiph\LICENSE "$out\Lizenzen\goxiph-LICENSE.txt"
Copy-Item internal\xiph\NOTICE "$out\Lizenzen\goxiph-NOTICE.txt"
