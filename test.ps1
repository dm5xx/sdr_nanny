# Runs every check before a delivery. In the project folder:
#   powershell -ExecutionPolicy Bypass -File test.ps1 [-SkipWsl] [-SkipUi] [-OpenWebRX http://server:8073]
# Suites run one after another: several of them are timing sensitive.
param([switch]$SkipWsl, [switch]$SkipUi, [string[]]$OpenWebRX = @())
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
$env:GOEXPERIMENT = "simd"
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { $env:PATH += ";$env:ProgramFiles\Go\bin" }
$failed = @()

function Invoke-Step([string]$name, [scriptblock]$body) {
    Write-Host "=== $name"
    & $body
    if ($LASTEXITCODE -ne 0) { $script:failed += $name }
}

Invoke-Step "code index" { python tools\gen_context.py --check }
Invoke-Step "go vet" { go vet ./... }
Invoke-Step "go test" { go test ./... }
if (-not $SkipWsl) { Invoke-Step "device scripts (WSL)" { wsl -d Debian -- bash test/run_wsl.sh @OpenWebRX } }
if (-not $SkipUi) { Invoke-Step "UI tests" { Push-Location web-tests; npm test; Pop-Location } }

if ($failed) { Write-Host "FAILED: $($failed -join ', ')"; exit 1 }
Write-Host "ALL PASSED"
