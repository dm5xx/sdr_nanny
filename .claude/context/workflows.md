# Workflows

Go 1.27.5 (Windows: winget `GoLang.Go`; WSL Debian: `/usr/local/go`). PowerShell: `$env:GOEXPERIMENT = "simd"` first.

| Task | Command | Notes |
|---|---|---|
| Everything | `powershell -ExecutionPolicy Bypass -File test.ps1` | vet, go test, WSL scripts, UI tests; `-SkipWsl`, `-SkipUi`; `-OpenWebRX <url>` adds `test/owrx.py` against that real server (pick one on receiverbook.de; some send no data) |
| Vet / unit tests | `go vet ./...` ; `go test ./...` | `./dsp` takes about a minute |
| One package / test | `go test ./sunsdr -run TestModulator -v` | |
| UI tests | `cd web-tests; npm test` | real program with `-sim`, built by the global setup into `web-tests/.bin/` |
| Release | `powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version 2.2` | keeps an existing `fertig\sdr-nanny\sdr-nanny.conf` |
| Try without devices | `fertig\sdr-nanny\sdr-nanny.exe -sim` | status page on :8073 |

## Gotchas

- `test/*.py` need Linux (pseudo terminals, 127.0.0.2): run them in WSL (`test.ps1` does). `mic.py` needs ffmpeg/libopus.
- `test/nanny.py` is timing sensitive (CW, audio gaps) on a loaded PC: run it alone before counting a failure.
- Ports: TCP 4992, UDP 4991-4993, TCP 8073 (status page), 8074+ (OpenWebRX), UDP 50001/50002 (SunSDR).
- Test targets (user decision 2026-12-25): internet receivers (OpenWebRX, KiwiSDR/Web-888) are tested against real
  servers; everything on USB or in the local network (RX888, SDRplay, FTDX10, SunSDR) against simulators, because no
  hardware is available here. Server addresses are passed on the command line, never committed.
