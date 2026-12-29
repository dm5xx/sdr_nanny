# Architecture (hand-written)

## Data flow

Devices -> `flex.Source` (RX antenna) -> `dsp/` (one large FFT, channelisation, demodulation, spectra) -> slices and
panadapters -> VITA-49/UDP to AetherSDR. AetherSDR commands (TCP 4992) -> `flex/session.go` -> `flex.TRX` (TX antenna,
PTT) -> `rig/` (FTDX10 CAT, Icom CI-V, CW line, `sound/` for audio) or `sunsdr/`. TX audio arrives on UDP 4991.
`main.go` is the composition root (flags = keys of `sdr-nanny.conf`). `web.go` + `web.html`: status page, `GET /api/info`,
`POST /api/gain`; the same port serves the RX888 in the Web-888/KiwiSDR protocol (`flex/kiwi.go`), other receivers and the transceivers with a waterfall on fixed ports below it (`serveFace`). A transceiver follows its latest listener (`Source.follower`) only while no slice leads it.
A real FlexRadio is passed on by `flex/relay.go` (TCP 4994, see `flex-proxy-plan.md`): one `relaySession` per client with its own UDP socket; `Relay.datagram` takes the client's packets out of our ports 4991 and 4993 first. `Server.mu` may be held when `Relay.mu` is taken, never the reverse. `Relay.Owed` reports a radio that did not confirm receive.
With `openwebrx-server` one port (8063) is an OpenWebRX server for the receiver in use (`flex/bridge.go`, `flex/bridgeown.go`, `flex/owrxserver.go`, see `bridge-plan.md`). `Bridge.spot` chooses: active slice of ours, else the relayed
FlexRadio (DAX IQ over a connection of its own, `link`), else a Web-888 guest, else a receiver the listeners may move. Samples of ours: one `dsp.Channel` as wide as the pan (up to 960 kHz), then as complex samples past the wideband path (`dsp/iq.go`);
a transceiver: listeners are `Source.guests` with `port` set. Locks: `Server.mu` before `Relay.mu` and `Bridge.mu`; `listener.mu` stands alone. Everything of `spot` runs in the goroutine of `Bridge.Run`.
Their listeners are `Source.guests`: like slices they move the window of a tuner; a waterfall alone never takes it from a listener (`look`). `flex/owrx.go` translates OpenWebRX.

Switched on or not: every device has a switch option (`toggle` in `devices.go`, three states). Unset means on if its connection is
configured (old files), RX888: off (on with `-sim`). `check` empties the options of a device that is off; "no receiver" is an error of
`run`, not of `check`, so that the window can save such a file. `settings.Group.Switch`/`Connection` tell the window.

Receivers on the internet: `directory/` reads three public lists (`-directory=cached|new`, JSON for the map; cache in
`%LocalAppData%\SDR-Nanny`, 10 min). A KiwiSDR/Web-888 (`kiwi = NAME@url`) is `flex/remote.go`: a `Direct` source plus a receive-only
`TRX` that follows a slice; it occupies a place there only while somebody listens and respects `ext_api = 0`. OpenWebRX goes into `openwebrx`.

## Window (app/, C++20 with Qt 6 Widgets; user decision 2026-12-25: native Qt app, no browser, no plain Win32)

Look (user decision 2026-12-26): that of the caesar web interface (colours in `theme.cpp`, black header with logo and pages),
only dark; logo "umbrella".

`sdr-nanny.exe` (window) starts `sdr-nanny-engine.exe` (this Go program) as a hidden child with `-app`: JSON lines, commands on
stdin (`Gain`, `Quit`), state every 400 ms on stdout, the log on stderr (`app.go` <-> `app/engine.cpp`). End of stdin = quit,
so a crash of the window also puts every radio on receive. The log goes through `lossyWriter`: a window that does not read
never blocks the radio code. `-describe` prints all options, values, COM ports and sound devices, `-save` reads changes, checks
them with `program.check` and rewrites `sdr-nanny.conf` (comments stay). `settings/fields.go` is the only list of options for the
window; `TestWindowKnowsEveryOption` compares it with the flags. Saving restarts only the engine. Arguments of the window go to
the engine. `SDR_NANNY_ENGINE` names another engine (tests), `SDR_NANNY_DIRECTORY` a file instead of the lists. Pages Geräte, Weltkarte
and Einstellungen all change `SettingsPage` (`put`) and share its footer. The map (`worldmap.cpp`) is drawn from `app/world.bin`.

Page AetherSDR (`aetherpage.cpp`): pictures of AetherSDR's panels (`app/aether.png`, places in `aether.json`, made by `tools/aether_shots.py`), marked per
device from `flex.DeviceMappings` (`flex/aether.go`; static, via `-describe`, no device needed). Opening it chooses the device behind the active slice (`chooseReceiver`, names in `aetherDevice.Antennas`). `TestAetherControls` demands one decision for every
control in the pictures. A switch no device has goes back to its true value (`lacking`); a key or command never heard of is echoed and shown (`strange`).

Updates (`update/`, `app/updater.cpp`): the engine does the work in one-shot calls (`-update-run=look|fetch|install`): signed manifest (Ed25519), SHA-256,
unpack to `update/<version>`, try with `-version`. Files are renamed, not overwritten (running programs), old ones stay in `update/old`; `sdr-nanny.conf` is
never touched. Tried again right before installing (engine `-version`, window `-selftest`). Installed only after the engine has ended cleanly: `await` in `main.go` makes a device that did not confirm receive (`Owed`) an error, the exit code is not 0 then. "dev" builds never update.

## Runtime model

- The wideband DSP knows only **real** samples (exception: `dsp/iq.go`). I/Q sources are converted to a real signal with the centre at FS/4;
  `Source.base` is the RF frequency at 0 Hz. Rates: RX888 61.44 or 122.88 MS/s, SDRplay 7.68 MS/s I/Q -> 15.36,
  SunSDR 312.5 kS/s I/Q -> 7.68, Airspy HF+ 768 kS/s I/Q -> 7.68 (`dsp.RealUp`). The channel rate must give a multiple of 24 kHz.
- `Tuner.Window()` describes sources with a limited window that follows slice and panadapter.
- A failed receiver: slices move to another one and return (`want` remembers the wish).
- Locks: `Server.mu` (sessions, slices, TX) before `Server.audioMu` (audio buffers). Devices call `Changed`, `Ready`
  and `Keyed`, which take `Server.mu`; they must not hold a lock of their own while doing so.
- Never more than one device transmits. Every change increments `Server.tail`, so a delayed unkey cannot cancel a new
  transmission.
- FTDX10 (`rig/ftdx10.go`): before `TX1`, frequency and mode are read back and must equal the last `Follow` (up to 0.6 s
  after a change of ours), else the press is refused with `Keyed(false)`. So does split, VFO-B as the transmitting one or a TX clarifier (`rig/ftdx10tx.go`, `ST`, `FT`, `IF`; user decision 2026-12-29); a radio that does not tell may transmit, with a hint. `TX0` is repeated while
  `TX;` still answers 1; a radio that does not start within 1 s is given up.
  `settle` (150 ms) keeps `TX1`/`AC002` away from a new frequency and a new power away from `TX0`; keying has to stay well under 1 s (WSJT-X).
- Rigs report `Keyed(false)` before `Changed`: the server drops dial changes while anything transmits, and a rig reports
  each change only once. Every accepted press ends in a `Keyed(false)`, even if the radio never
  transmitted, else `Server.txT` locks out the other radios.
- Icom (`rig/icom.go`, bus in `rig/civ.go`, settings in `icom.go`): transmit antenna, and with `…-rx` a receiver, too. RTS and DTR
  stay off because "USB SEND" may key on them; the Windows port is overlapped so that CW edges on it do not wait for a
  read. Before keying, frequency and mode are read back and must equal the last `Follow`; split, delta-TX and
  the SUB receiver forbid keying. Every unkey is read back; `owed` carries an unconfirmed one into the next session.
- Icom over LAN (`rig/icomlan.go`, IC-7851 and IC-7800; protocol: kb `proto/icom-rsba1-lan.md`): `IcomLAN` is port and sound card in one.
  `open` logs in and returns a `lanConn`, a `civPort`, so `Icom.session` is the same as on a serial port; `IcomLAN` itself is the `Mic`
  and the recorder. Three UDP streams, each with one loop goroutine that owns the receive side (order, pings, audio clock); `lanStream.mu`
  guards sequence numbers and kept packets, `lanConn.cmu` token and counters. A repeated packet never carries a PTT-on that a newer
  PTT-off has overtaken. `Close` logs out, else the radio stays "in use". Always a receiver, too.
- Direct receivers (`flex/direct.go`, `rig/scope.go`, `sound/in*.go`; only Icom): a `Source` without samples. Its `wb` stays
  idle; audio goes 48 kHz sound card -> `Source.RunAudio` -> `dsp.Receiver.Audio` (audio half of the receiver), the pan loop
  asks `Direct.Spectrum` (dBm). Silence is fed when the sound card is missing, because `Audio` is also the client's clock.
  The radio hears one frequency: it follows `Server.leader(t)` (transmit slice on t, else the active slice listening
  there); slices more than 10 Hz beside the dial are muted. `tickTRX` hands over when the leader changes (`TRX.led`). A radio that only listens for a
  slice transmitting elsewhere never moves that slice by being switched on, and `rejoin` brings it back after a transmission.
- Scope lines (`27 00`) stream in between CAT answers: `civBus.frame` takes them out, `drain` cannot wait for silence, and
  the session reads (`pump`) instead of sleeping. The scope output is switched off only after receive is confirmed.
- `TRX.Keyed(false)` also calls `PTT(false)`: a press that crossed the report would transmit with nobody in charge.
- Transmit meters (`flex/txmeter.go`): AetherSDR shows only what is defined as a meter. Audio level for every TRX with `mic`, forward power and SWR for
  a `Wattmeter` (SunSDR: both are floats in status packet 0x1F, `parseMeter`; offset 8, used for the power until 2026-12-26, is the reflected voltage; FTDX10: `RM5`/`RM6` while keyed, `rig/meter.go`). AetherSDR draws it on a fixed 0-120 W scale for a Flex: 4 W look like nothing, never an invented SWR.
- Levelling (`flex/level.go`, button „Einpegeln“): for a rig that is a `Wattmeter` and whose audio level is set here (FTDX10). It never keys, it waits for a DAX tone
  (WSJT-X "Tune"), raises the level from -30 dB until the power saturates or, for an `ALCMeter`, the ALC rises; every failure restores the old level, SWR > 3 also unkeys.
  The window writes the result, and 1 s after the last move also a level set by hand, with `-save` without restarting the engine (`SettingsPage::keep`). `levelALC` is a guess: the log of a real run has the values.
- SWR protection (`flex/swr.go`, `swr-limit`, user decision 2026-12-26): three readings above the limit unkey and lock the transmitter (`TRX.swrLock`) until the window sends
  `Unlock`; a restart of the engine releases it, too. The tuner (`atuOf`) is excepted. Only for a `Wattmeter`.
- Own signal in the panadapter (`flex/pan.go` `SelfView`, `dsp/ownspec.go`): the SunSDR sends no samples while keyed, so pans on its own receiver show
  the spectrum of the samples handed to it, full scale 10 dB below the top of the pan (relative, not dBm). Display only: audio, S-meter and DAX stay silent.
  AetherSDR makes its waterfall rows from it if `show_tx_in_waterfall=1` (`Server.hideTx`, on at start). `OwnSpec.Write` must never wait for a renderer: the transmit loop has 5 ms a packet.
- Own signal of the other transmitters (`flex/ownsignal.go`, user wish 2026-12-29): laid over what the pan's receiver delivers. From the samples in `Server.air` (runs also with
  `listen-along` off, then only listeners get nothing); keyed at the radio there are none: a line in CW, else a block as wide as the transmit filter, height = measured power, 100 W = full scale.
  Nothing is drawn in split / with TX clarifier (`Aside`) or if the transmit slice is on another radio.
- CW and the wattmeter: `RM5` polled five times a second meets a dit or a gap (recorded 2026-12-29: seconds of 0 W at fast dits). `Server.shown` holds the peak 1.5 s, for the display only;
  SWR protection and levelling take the readings themselves.
- Listening along (`flex/onair.go`, `listen-along`, on by default, user wish 2026-12-26): transmit audio (`txPacket`, TUNE) and key (`TRX.key`) are copied into `Server.air`, for the real FlexRadio read from
  what passes the relay (`relayAir`: Opus/DAX packets, `cw key`, `cwx`; macros stored in the radio are not known). Each Web-888/OpenWebRX listener's receiver takes it instead of its samples (`dsp.Receiver.Own`, AGC of its own), 100 ms late,
  only if it falls into his filter and only once something has come through here: with the microphone at the radio he hears what he heard before. AetherSDR's slices never get it (echo). `airing.mu` is the innermost lock.
- SunSDR receive packets pass `sunsdr/reorder.go`: a VPN swaps some (4 a second, none lost, 2026-12-26), which crackled when they were taken for lost.
- No gain control between a tuner's 24 bits and the 16 of the DSP: `dsp.RealUp` shapes the rounding noise out of the band. The former stepping (10 steps in 90 s on 40 m) clicked, because the level is corrected only every 200 ms.
- SunSDR transmit level: the samples go out at full scale like ExpertSDR's, power is only the radio's byte 0x17, `Drive` scales the samples.
  Audio from DAX (`Digital`) is levelled in `modulator.leveller`, because AetherSDR halves what WSJT-X sends (`TciTxGain` 0.5).
- Controls (`flex/mapping.go`): what AetherSDR has a control for is worked only there (user decision 2026-12-26); the card in the window
  (`TRXCard`) has only what it lacks (Drive; audio level of FTDX10/Icom) and the table `TRX.mappings`. `Mapper` = true values and setters
  of a rig; a control nobody has is answered with its true state. `miclevel` is ignored with the PC microphone: AetherSDR levels that itself.
- XIT (`TRX.offset`, all transmitters): only `Follow` gets the offset, the slice stays; a dial turned at the radio is taken back by it. Refused while the slice listens on the same radio's own receiver (one dial).
- TX filter of the FTDX10: menu TX BPF SEL, the only menu item the program writes, only when the user moves the control and never while transmitting; five fixed pairs, one item each for SSB, AM and digital modes.
- ALC gauge: meter `ALC` in percent of the ALC zone of the radio's own meter (`RM4`, full at raw 43, not 255: `yaesuALC`), for an `ALCMeter`. A radio keyed by its operator (`Server.hand`) shows its meters, too; SWR protection and levelling stay with `txT`.
- TUNE and ATU (`flex/tune.go`): TUNE is an ordinary transmission (tone through the audio path, key in CW), 15 s, power restored only after
  `Keyed(false)`, and owed by the driver until the radio has it, over a lost link and the program end (`PowerAfter`, `rig.leave`). `atuOf` blocks every key until the driver
  reports `Keyed(false)`, which every `AntennaTuner(true)` must end in, also one taken back. VOX stays refused on purpose.
- Percent options are
  sliders everywhere (`Level`), each control has a `Hint`. The wheel never moves a slider.
- SIMD code in methods crashed the Go compiler: the loops live in free functions.
- `sound` never falls back to another playback device.

## Persistence

`sdr-nanny.conf` next to the exe: read by the engine, written only by `-save` (checked copy, then rename). The window keeps its
place in the registry (`HKCU\Software\SDR-Nanny`).

Automatic AGC threshold: `noise` in `dsp/receiver.go` tracks the lowest smoothed block peak of 10 to 20 s before the AGC (paused while transmitting,
`Receiver.Pause`); `slice.tellThreshold` reports it once a second, so the slider in AetherSDR moves. Moving the slider switches to manual.

## Hardware

RX888 mk2 (USB, WinUSB or CyUSB3, firmware uploaded at every power-up), FTDX10 (USB: CAT on the Enhanced COM port,
CW on the Standard COM port, USB audio), IC-7300 / IC-7110 / IC-7610 / IC-7760 / IC-7851 (USB: CI-V, CW on DTR/RTS of the same port, USB audio),
IC-7800 (RS-232, no USB audio), IC-7851 and IC-7800 also over LAN, every SDRplay RSP, one at a time, also on the FTDX10 RF tap (SDRplay API 3.15 loaded at run time; its LNA states depend on the band: `lnaTable`),
Airspy HF+ / Discovery (USB, `airspyhf.dll` + libusb loaded at run time, `airspyhf/`), SunSDR2 PRO (LAN, without ExpertSDR). Windows only; Linux builds only for `-sim` and SunSDR (used by `test/`).

## Domain rules (user requirements, UEBERGABE.md §1)

No OmniRig, for any transceiver (user decision 2026-12-29): loggers share the radio through AetherSDR's CAT server, that solves several programs on one COM port.

One program, one configuration, one radio in AetherSDR; AetherSDR stays unmodified; all receive antennas are off while
transmitting; a device that is off is simply missing; everything up to 6 m. The Flex protocol has no password: never
expose it to the internet, VPN only.
