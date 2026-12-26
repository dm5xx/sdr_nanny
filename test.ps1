# Runs every check before a delivery. In the project folder:
#   powershell -ExecutionPolicy Bypass -File test.ps1 [-SkipWsl] [-SkipUi] [-SkipApp] [-OpenWebRX http://server:8073]
# Suites run one after another: several of them are timing sensitive.
param([switch]$SkipWsl, [switch]$SkipUi, [switch]$SkipApp, [string[]]$OpenWebRX = @())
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

if (-not $SkipApp) {
    Invoke-Step "window (Qt)" {
        $qt = if ($env:MSYS2_UCRT64) { $env:MSYS2_UCRT64 } else { "C:\msys64\ucrt64" }
        $env:PATH = "$qt\bin;$env:PATH"
        cmake -S app -B app\build -G Ninja -DCMAKE_BUILD_TYPE=Release | Out-Null
        cmake --build app\build | Out-Null
        if ($LASTEXITCODE -ne 0) { cmake --build app\build; return }
        $env:SDR_NANNY_ENGINE = "$PSScriptRoot\app\build\sdr-nanny-engine.exe"
        go build -o $env:SDR_NANNY_ENGINE .
        if ($LASTEXITCODE -ne 0) { return }
        # Three parts at the same time; each test has its own port and configuration.
        # Two at a time: each one simulates a whole RX888, that is about three cores.
        $parts = @("formats", "receiverCard", "showsTheRealFlexRadio", "keepsTheLevelSetByHand", "transmitterCard", "percentIsASlider", "looksLikeCaesar", "changingThePageLeavesTheSliders", "antennaNames", "ownAddresses", "receivesAndSetsGain", "showsSlices", "switchesDevices", "choosesOnTheMap", "marksWhatDoesNotWork"), @("savesAndRestarts", "repairsABadConfiguration", "closesWhileStopped", "tellsWhenTheEngineFailsToEnd", "doesNotInstallAfterABadEnd", "doesNotInstallAfterACrash", "asksBeforeLosingChanges", "tellsAboutANewAether")
        $runs = for ($i = 0; $i -lt 2; $i++) {
            Start-Process app\build\test_app.exe -ArgumentList ($parts[$i] + "-o", "app\build\test$i.txt,txt") -PassThru -NoNewWindow
        }
        $runs | ForEach-Object { $null = $_.Handle; $_.WaitForExit() }
        Get-Content app\build\test0.txt, app\build\test1.txt | Select-String "^(FAIL|Totals)|Loc:|Actual|Expected"
        $global:LASTEXITCODE = ($runs | Measure-Object ExitCode -Sum).Sum
    }
}

if ($failed) { Write-Host "FAILED: $($failed -join ', ')"; exit 1 }
Write-Host "ALL PASSED"
