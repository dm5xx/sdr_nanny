# Workflows

Go 1.27.5 (Windows: winget `GoLang.Go`; WSL Debian: `/usr/local/go`). PowerShell: `$env:GOEXPERIMENT = "simd"` first.

| Task | Command | Notes |
|---|---|---|
| Everything | `powershell -ExecutionPolicy Bypass -File test.ps1` | vet, go test, WSL scripts, UI tests; `-SkipWsl`, `-SkipUi`, `-SkipApp`; `-OpenWebRX <url>` adds `test/owrx.py` against that real server (pick one on receiverbook.de; some send no data) |
| Vet / unit tests | `go vet ./...` ; `go test ./...` | `./dsp` takes about a minute |
| One package / test | `go test ./sunsdr -run TestModulator -v` | |
| UI tests | `cd web-tests; npm test` | real program with `-sim`, built by the global setup into `web-tests/.bin/` |
| Window | `cmake -S app -B app/build -G Ninja; cmake --build app/build`; test: `app/build/test_app.exe [test] -o out.txt,txt` | MSYS2 UCRT64 (`C:\msys64\ucrt64\bin` first in PATH), packages `mingw-w64-ucrt-x86_64-{gcc,qt6-base,cmake,ninja,libusb}` (libusb only for `airspyhf.dll`); `SDR_NANNY_ENGINE` = Go program, `SDR_NANNY_SHOTS=<dir>` saves pictures; opens windows for some seconds |
| Release | `powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version 3.0` | keeps an existing `fertig\sdr-nanny\sdr-nanny.conf` |
| Try without devices | `fertig\sdr-nanny\sdr-nanny.exe -sim` | status page on :8073 |
| Against the real internet | `KIWI_LIVE=<url> go test ./flex -run TestLive -v`; `DIRECTORY_LIVE=1 go test ./directory -v`; `AIRSPYHF_DLL=<folder> go test ./airspyhf -run Library -v` | skipped without the variable |
| Logo and icon | `node tools/gen_logo.js` | draws `app/logo.png` and `app/sdr-nanny.ico` from `app/logo.svg` and `app/icon.svg`; needs `web-tests/node_modules` |
| Map data | `python tools/gen_map.py ne_50m_admin_0_countries.geojson` | writes `app/world.bin` |
| Real SunSDR, receive only | `SDR_NANNY_SUNSDR=<ip>:<port>:<data port> go test ./sunsdr -run TestLive -v -count=1` | 20 s; no other program may use the radio |
| Pictures of the map | `SDR_NANNY_DIRECTORY=<Parts as JSON> SDR_NANNY_SHOTS=<dir> test_app looksLikeAMap` | also prints ms per picture |

## Gotchas

- `moc` loses every class after a raw string literal `R"(…)"` in `test_app.cpp` ("undefined reference to vtable").
- Never more than two window tests or `-sim` engines at once: each needs about three cores; with three `-describe` took over 10 s and tests failed at random.
- `test_app.exe` prints nothing to a redirected stdout: use `-o file,txt`.
- `packaging/deploy.py` instead of `windeployqt`: the latter leaves out the libraries Qt itself needs from MSYS2.
- `test/*.py` need Linux (pseudo terminals, 127.0.0.2): run them in WSL (`test.ps1` does). `mic.py` needs ffmpeg/libopus.
- `test/nanny.py` is timing sensitive (CW, audio gaps) on a loaded PC: run it alone before counting a failure.
- Ports: TCP 4992, UDP 4991-4993, TCP 8073 (status page), 8074+ (OpenWebRX), UDP 50001/50002 (SunSDR).
- Test targets (user decision 2026-12-25): internet receivers (OpenWebRX, KiwiSDR/Web-888) are tested against real
  servers; everything on USB or in the local network (RX888, SDRplay, FTDX10, SunSDR) against simulators, because no
  hardware is available here. Server addresses are passed on the command line, never committed.
