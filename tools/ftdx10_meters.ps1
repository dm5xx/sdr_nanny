# Compares the raw FTDX10 meter values (RM3..RM8) with what the radio's display and a wattmeter show.
# It only asks questions and never keys the radio: the operator transmits at the radio itself.
# Each transmission becomes one line in the CSV file; the readings are asked for when it has ended.
#   powershell -ExecutionPolicy Bypass -File tools\ftdx10_meters.ps1 -Port COM5
param(
    [string]$Port,
    [int]$Baud = 38400,
    [string]$Out = (Join-Path ([Environment]::GetFolderPath('MyDocuments')) 'ftdx10-meters.csv'),
    [switch]$Simulate  # no radio: three made-up transmissions
)
$ErrorActionPreference = 'Stop'
$inv = [Globalization.CultureInfo]::InvariantCulture
$allowed = 'TX', 'PC', 'FA', 'MD0', 'RM3', 'RM4', 'RM5', 'RM6', 'RM7', 'RM8'
$meters = 'RM3', 'RM4', 'RM5', 'RM6', 'RM7', 'RM8'
$script:simAsks = 0

# The answer without the command letters, or $null if the radio stays silent or refuses.
function Get-Answer([string]$cmd) {
    if ($allowed -notcontains $cmd) { throw "not a question: $cmd" }
    if ($Simulate) {
        if ($cmd -eq 'TX') { $script:simAsks++; if ($script:simAsks % 40 -ge 20) { return '1' } else { return '0' } }
        return @{ PC = '050'; FA = '014200000'; MD0 = '2'; RM3 = '000000'; RM4 = '020000'; RM5 = '147000'; RM6 = '052000'; RM7 = '100000'; RM8 = '196000' }[$cmd]
    }
    $com.DiscardInBuffer()
    $com.Write("$cmd;")
    for ($i = 0; $i -lt 5; $i++) {
        try { $a = $com.ReadTo(';') } catch [TimeoutException] { return $null }
        if ($a.StartsWith($cmd)) { return $a.Substring($cmd.Length) }
        if ($a -eq '?') { return $null }
    }
    return $null
}

function Get-Median($v) {
    $s = @($v | Sort-Object)
    if ($s.Count -eq 0) { return '' }
    return $s[[math]::Floor(($s.Count - 1) / 2)]
}

# A number typed with comma or point; empty = not read.
function Read-Number([string]$text) {
    while ($true) {
        $a = "$(Read-Host $text)".Trim().Replace(',', '.')
        $d = 0.0
        if ($a -eq '') { return '' }
        if ([double]::TryParse($a, [Globalization.NumberStyles]::Float, $inv, [ref]$d)) { return $d.ToString($inv) }
        Write-Host '  Bitte eine Zahl oder nur Enter.'
    }
}

if (-not $Simulate) {
    if (-not $Port) {
        Write-Host "Bitte -Port angeben (Enhanced COM Port des FTDX10). Vorhanden: $([IO.Ports.SerialPort]::GetPortNames() -join ', ')"
        exit 1
    }
    $com = New-Object IO.Ports.SerialPort $Port, $Baud, ([IO.Ports.Parity]::None), 8, ([IO.Ports.StopBits]::Two)
    $com.DtrEnable = $false  # like rig/serial_windows.go
    $com.RtsEnable = $true
    $com.ReadTimeout = 300
    $com.WriteTimeout = 1000
    $com.Open()
}
try {
    if ($null -eq (Get-Answer 'TX')) { Write-Host 'Das Gerät antwortet nicht (an? richtiger Port? CAT-Rate wie im Menü?)'; exit 1 }
    if (-not (Test-Path $Out)) {
        'time;fa_hz;mode;pc_w;samples;comp_raw;alc_raw;alc_max;po_raw;po_max;swr_raw;swr_max;idd_raw;vdd_raw;watts_read;swr_read;alc_percent_read;note' | Set-Content $Out -Encoding UTF8
    }
    Write-Host "Bereit, Ergebnisse in $Out. Am Gerät senden, mindestens 3 s halten, Anzeigen ablesen, loslassen. Ende mit Strg+C."
    $round = 0
    while (-not $Simulate -or $round -lt 3) {
        while ((Get-Answer 'TX') -in '0', $null) { Start-Sleep -Milliseconds 100 }
        $began = Get-Date
        $fa = Get-Answer 'FA'; $md = Get-Answer 'MD0'; $pc = Get-Answer 'PC'
        $rows = @()
        while ($true) {
            $row = @{}
            foreach ($m in $meters) {
                $a = Get-Answer $m
                if ($a -match '^\d{3}') { $row[$m] = [int]$a.Substring(0, 3) }
            }
            $tx = Get-Answer 'TX'
            if ($tx -eq '0') { break }  # this row may already be from receive
            if ($null -eq $tx) { continue }
            if ($Simulate -or ((Get-Date) - $began).TotalSeconds -gt 0.7) { $rows += $row }  # the meters settle first
            Write-Host -NoNewline ("`r  ALC {0,3}  PO {1,3}  SWR {2,3}  IDD {3,3}  VDD {4,3}   " -f $row.RM4, $row.RM5, $row.RM6, $row.RM7, $row.RM8)
        }
        Write-Host ''
        if ($rows.Count -lt 3) { Write-Host '  Zu kurz, bitte länger senden.'; continue }
        $round++
        $mid = @{}; $top = @{}
        foreach ($m in $meters) {
            $v = @($rows | ForEach-Object { $_[$m] } | Where-Object { $null -ne $_ })
            $mid[$m] = Get-Median $v
            $top[$m] = ($v | Measure-Object -Maximum).Maximum
        }
        Write-Host ("  Median aus {0}: ALC {1}, PO {2}, SWR {3}" -f $rows.Count, $mid.RM4, $mid.RM5, $mid.RM6)
        $w = Read-Number '  Wattmeter in W (Enter = nicht abgelesen)'
        $s = Read-Number '  SWR'
        $l = Read-Number '  ALC am Gerät in % der ALC-Zone (100 = rechtes Ende der Zone)'
        $n = "$(Read-Host '  Notiz, z. B. Last 100 Ohm')".Replace(';', ',')
        @($began.ToString('s'), $fa, $md, $pc, $rows.Count, $mid.RM3, $mid.RM4, $top.RM4, $mid.RM5, $top.RM5, $mid.RM6, $top.RM6, $mid.RM7, $mid.RM8, $w, $s, $l, $n) -join ';' | Add-Content $Out -Encoding UTF8
        Write-Host '  Gespeichert. Nächste Sendung.'
    }
} finally {
    if ($com) { $com.Dispose() }
}
