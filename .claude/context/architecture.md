# Architecture (hand-written)

## Data flow

Devices -> `flex.Source` (RX antenna) -> `dsp/` (one large FFT, channelisation, demodulation, spectra) -> slices and
panadapters -> VITA-49/UDP to AetherSDR. AetherSDR commands (TCP 4992) -> `flex/session.go` -> `flex.TRX` (TX antenna,
PTT) -> `rig/` (FTDX10 CAT, CW line, `sound/` for audio) or `sunsdr/`. TX audio arrives on UDP 4991.
`main.go` is the composition root (flags = keys of `sdr-nanny.conf`). `web.go` + `web.html`: status page, `GET /api/info`,
`POST /api/gain`; the same port serves the Web-888/KiwiSDR protocol (`flex/kiwi.go`). `flex/owrx.go` translates OpenWebRX.

## Runtime model

- The DSP knows only **real** samples. I/Q sources are converted to a real signal with the centre at FS/4;
  `Source.base` is the RF frequency at 0 Hz. Rates: RX888 61.44 or 122.88 MS/s, SDRplay 7.68 MS/s I/Q -> 15.36,
  SunSDR 312.5 kS/s I/Q -> 7.68. The channel rate must give a multiple of 24 kHz.
- `Tuner.Window()` describes sources with a limited window that follows slice and panadapter.
- A failed receiver: slices move to another one and return (`want` remembers the wish).
- Locks: `Server.mu` (sessions, slices, TX) before `Server.audioMu` (audio buffers). Devices call `Changed`, `Ready`
  and `Keyed`, which take `Server.mu`; they must not hold a lock of their own while doing so.
- Never more than one device transmits. Every change increments `Server.tail`, so a delayed unkey cannot cancel a new
  transmission.
- SIMD code in methods crashed the Go compiler: the loops live in free functions.
- `sound` never falls back to another playback device.

## Persistence

Only `sdr-nanny.conf` next to the exe (read, never written).

## Hardware

RX888 mk2 (USB, WinUSB or CyUSB3, firmware uploaded at every power-up), FTDX10 (USB: CAT on the Enhanced COM port,
CW on the Standard COM port, USB audio), RSPduo/RSP1 on the FTDX10 RF tap (SDRplay API 3.15 loaded at run time),
SunSDR2 PRO (LAN, without ExpertSDR). Windows only; Linux builds only for `-sim` and SunSDR (used by `test/`).

## Domain rules (user requirements, UEBERGABE.md §1)

One program, one configuration, one radio in AetherSDR; AetherSDR stays unmodified; all receive antennas are off while
transmitting; a device that is off is simply missing; everything up to 6 m. The Flex protocol has no password: never
expose it to the internet, VPN only.
