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
| Publish | `$env:SDR_NANNY_SFTP = "<WinSCP session>"; powershell -ExecutionPolicy Bypass -File packaging\publish.ps1 -Version 3.8.0 -Notes "..."` | after `test.ps1`; `-DryRun` builds and signs only. Every installation with `update = auto` takes it by itself: ask the user before |
| New AetherSDR | `python tools/aether_check.py`, then `tools/aether_shots.py <portable> <engine.exe>` | see below |
| Try without devices | `fertig\sdr-nanny\sdr-nanny.exe -sim` | status page on :8073 |
| Against the real internet | `KIWI_LIVE=<url> go test ./flex -run TestLive -v`; `DIRECTORY_LIVE=1 go test ./directory -v`; `AIRSPYHF_DLL=<folder> go test ./airspyhf -run Library -v` | skipped without the variable |
| Logo and icon | `node tools/gen_logo.js` | draws `app/logo.png` and `app/sdr-nanny.ico` from `app/logo.svg` and `app/icon.svg`; needs `web-tests/node_modules` |
| Map data | `python tools/gen_map.py ne_50m_admin_0_countries.geojson` | writes `app/world.bin` |
| FTDX10 meter scales | `powershell -ExecutionPolicy Bypass -File tools\ftdx10_meters.ps1 -Port COMx` | only asks, never keys: the operator transmits at the radio; no other program may use the port; `-Simulate` without a radio; one CSV line per transmission in Documents |
| Real SunSDR, receive only | `SDR_NANNY_SUNSDR=<ip>:<port>:<data port> go test ./sunsdr -run TestLive -v -count=1` | 20 s; no other program may use the radio |
| Pictures of the map | `SDR_NANNY_DIRECTORY=<Parts as JSON> SDR_NANNY_SHOTS=<dir> test_app looksLikeAMap` | also prints ms per picture |

## New AetherSDR

1. `python tools/aether_check.py`: new and gone words of its Flex backend. Decide each: support it, or `lacking`/`echoed`/`verbs` in `flex/aether.go`. Read its changelog, too.
2. Unpack `AetherSDR-<v>-Windows-x64-portable.zip` (GitHub release, check SHA256SUMS.txt), run `tools/aether_shots.py`: new pictures and the names of new controls.
   AetherSDR may write a switch under another name than it reads (`lms_nr` -> `nrl`), and WNB/Record go back only when the reported value changes: see `lack` in `flex/aether.go`.
3. Set `AetherVersion`; `go test ./flex -run Aether` names every control without a decision. 4. `aether_check.py --accept`, `test.ps1`, publish.

5. A newer Flex firmware known to AetherSDR (`firmwareAtLeast` in its `FlexBackend.cpp`): raise `version` in `flex/server.go` and handle what it unlocks. Some of it also needs a `license feature` (session.go, `subscribe`).

## Gotchas

- The key that signs releases is `~/.sdr-nanny/update.key`, not in the repository. Lost: no installed program accepts an update any more. Leaked: make a new one and a release with it.
- WinSCP sessions have a local folder of their own: `get x` / `put x` without an absolute local path works there and overwrites files (happened 2026-12-26 in another project).

- Keying must be reported within 1 s: WSJT-X (TCI) then says "TCI failed to set ptt" and stays disconnected until it is restarted. Serial ports need `promptReads`
  (rig/serial_windows.go), else every CAT answer costs the full read timeout (found 2026-12-26 at a real FTDX10: 1.1-1.5 s). AetherSDR's own log (Store version):
  `%LocalAppData%\Packages\AetherSDR.*\LocalCache\Local\AetherSDR\logs`; it shows `xmit 1` and `interlock state=TRANSMITTING` with times.
- `moc` loses every class after a raw string literal `R"(…)"` in `test_app.cpp` ("undefined reference to vtable").
- Never more than two window tests or `-sim` engines at once: each needs about three cores; with three `-describe` took over 10 s and tests failed at random.
- `test_app.exe` prints nothing to a redirected stdout: use `-o file,txt`.
- `packaging/deploy.py` instead of `windeployqt`: the latter leaves out the libraries Qt itself needs from MSYS2.
- `test/*.py` need Linux (pseudo terminals, 127.0.0.2): run them in WSL (`test.ps1` does). `mic.py` needs ffmpeg/libopus.
- WSL device scripts fail (too few samples/s) while SDR-Nanny and AetherSDR are in use on this PC (2026-12-26): ask the user to close them first.
- Too few samples/s in the WSL scripts: compare with the commit before (`git archive HEAD` into an empty folder, both programs in turn) before looking for a bug.
- `test/nanny.py` is timing sensitive (CW, audio gaps) on a loaded PC: run it alone before counting a failure.
- Ports: TCP 4992, UDP 4991-4993, TCP 8073 (status page, RX888), 4994 (relay to a real FlexRadio), 8070-8072 (Web-888 faces of Discovery, HF+, SDRplay: `serveFace`), 8069 (SunSDR), 8068-8064 (Icom with scope: IC7300, IC7110, IC7610, IC7760, IC7851), 8074+ (OpenWebRX), 8063 (OpenWebRX for listeners: the receiver in use), UDP 50001/50002 (SunSDR).
- The user's "Rimu Emulator" (a FLEX-6600) runs on this PC and holds TCP 4992 and UDP 4991: test beside it with `-ip <second address>`. Never stop it.
- Test targets (user decision 2026-12-25): internet receivers (OpenWebRX, KiwiSDR/Web-888) are tested against real
  servers; everything on USB or in the local network (RX888, SDRplay, FTDX10, SunSDR) against simulators, because no
  hardware is available here. Server addresses are passed on the command line, never committed.
- `test/nanny.py` in WSL sometimes fails on "ohne Aussetzer" or CW timing: audio holes in 5 of 10 runs of commit 89d62de and 3 of 10 after it (2026-12-29). Run it again before looking for a bug.
