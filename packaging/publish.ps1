# Baut eine Fassung, unterschreibt sie und legt sie auf den Webserver, von dem sich SDR-Nanny selbst aktualisiert.
#   powershell -ExecutionPolicy Bypass -File packaging\publish.ps1 -Version 3.8.0 -Notes "Was neu ist." [-DryRun]
# Vorher test.ps1. Danach laden alle Installationen mit update = auto diese Fassung: Es gibt kein Zurueck, nur eine hoehere Nummer.
# SDR_NANNY_SFTP: Name der in WinSCP gespeicherten Sitzung; sie oeffnet den Ordner ueber sdr-nanny/. Das Kennwort bleibt dort.
# SDR_NANNY_KEY: die Schluesseldatei (sonst ~\.sdr-nanny\update.key), siehe tools\sign.
param([Parameter(Mandatory)][ValidatePattern('^\d+\.\d+\.\d+$')][string]$Version, [string]$Notes = "", [switch]$DryRun, [switch]$SkipBuild)
$ErrorActionPreference = "Stop"
Set-Location (Split-Path $PSScriptRoot)
$env:GOEXPERIMENT = "simd"
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { $env:PATH += ";$env:ProgramFiles\Go\bin" }
$url = "https://dm5xx.hamradioland.de/sdr-nanny/" # as in update\update.go
$key = if ($env:SDR_NANNY_KEY) { $env:SDR_NANNY_KEY } else { "$HOME\.sdr-nanny\update.key" }
if (-not $DryRun -and -not $env:SDR_NANNY_SFTP) { throw "SDR_NANNY_SFTP fehlt: Name der WinSCP-Sitzung" }
$aether = [regex]::Match((Get-Content flex\aether.go -Raw), 'AetherVersion = "([\d.]+)"').Groups[1].Value

$work = "$PWD\fertig\publish-$Version"
$pack = "$work\sdr-nanny-$Version.zip"
if (-not $SkipBuild) {
    # Always a new folder: build.ps1 keeps an existing sdr-nanny.conf, and nobody's settings may be published.
    if (Test-Path $work) { throw "$work gibt es schon; bitte ansehen und selbst entfernen, oder -SkipBuild" }
    & powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version $Version -Out "$work\sdr-nanny"
    if ($LASTEXITCODE -ne 0) { exit 1 }
    if ((Get-FileHash "$work\sdr-nanny\sdr-nanny.conf").Hash -ne (Get-FileHash packaging\sdr-nanny.conf).Hash) { throw "sdr-nanny.conf ist nicht die Vorlage" }
    python -c "import shutil,sys; shutil.make_archive(sys.argv[1], 'zip', sys.argv[2], 'sdr-nanny')" "$work\sdr-nanny-$Version" $work
    if ($LASTEXITCODE -ne 0) { exit 1 }
}
go run ./tools/sign sign $key $pack $Version $aether $Notes
if ($LASTEXITCODE -ne 0) { exit 1 }
Get-Content "$work\manifest.json"
if ($DryRun) { exit 0 }

# The package first, the manifest last: nobody may see a release that is not there yet. Local paths are always absolute: the
# session has a local folder of its own, and a bare "get" or "put" would work there.
Copy-Item packaging\server.htaccess "$work\.htaccess"
function Send([string[]]$commands) {
    $script = @("option batch abort", "option confirm off", "open $env:SDR_NANNY_SFTP") + $commands + "exit"
    $null | & "${env:ProgramFiles(x86)}\WinSCP\WinSCP.com" /command $script | Select-Object -Last 8
    if ($LASTEXITCODE -ne 0) { throw "WinSCP: $LASTEXITCODE" }
}
Send @("option batch continue", "mkdir sdr-nanny", "option batch abort", "put `"$work\.htaccess`" sdr-nanny/.htaccess", "put `"$pack`" sdr-nanny/sdr-nanny-$Version.zip")

# What the world gets, before it is announced.
$got = "$work\check.zip"
Invoke-WebRequest "${url}sdr-nanny-$Version.zip" -OutFile $got -UseBasicParsing
$same = (Get-FileHash $got).Hash -eq (Get-FileHash $pack).Hash
Remove-Item $got
if (-not $same) { throw "Die Datei auf dem Server ist eine andere" }
Send @("put `"$work\manifest.json.sig`" sdr-nanny/manifest.json.sig", "put `"$work\manifest.json`" sdr-nanny/manifest.json")
$there = (Invoke-WebRequest "${url}manifest.json" -UseBasicParsing).Content
if ($there -is [byte[]]) { $there = [Text.Encoding]::UTF8.GetString($there) }
if (($there | ConvertFrom-Json).Version -ne $Version) { throw "Auf dem Server steht noch eine andere Fassung" }
Write-Host "Veroeffentlicht: ${url}sdr-nanny-$Version.zip"
