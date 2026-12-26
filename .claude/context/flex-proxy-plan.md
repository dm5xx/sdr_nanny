# Plan: a real FlexRadio behind SDR-Nanny (not built yet)

User wish 2026-12-26: FLEX-6400, 6600, 8400, 8600 with firmware 4.2/4.3 as a device among the others; **nothing of the Flex may be
missing** in AetherSDR. The Web-888 faces (`flex/kiwi.go`) are the way without this and stay.

## Decision proposed: relay, not emulation

Emulating (the Flex as one more `TRX`/`Source`) would mean rebuilding every function and losing the rest. Instead AetherSDR talks to the real
Flex **through** the program: every line and packet passes unchanged unless a rule says otherwise. A function nobody here knows still works.
The present server (`flex/session.go`) stays for operation without a Flex.

## What has to be touched (AetherSDR main 283a311, src/core/backends/flex)

| Traffic | Rule |
|---|---|
| Discovery | the program announces the model, version and options of the real one under its own serial and name, so that AetherSDR shows what the radio has |
| TCP 4992 | one connection to the Flex per client; the Flex's handle and version pass through |
| `client udpport`, 1-byte registration to UDP 4992 | the radio must get the relay's port; one UDP socket per client |
| UDP 4991 from the client (TX audio, DAX TX) | forwarded at once from the same socket |
| `file upload` / `download` (`dvk`, profiles, database) | the answer names a TCP port at the radio: relay it, too |
| `ant_list` in slice and pan status | local receivers added |
| `rxant=<local>` on slice or pan | not forwarded; from here the slice listens locally, its Flex slice stays (muted) and keeps transmitting |
| audio (PCC 0x03E3, 0x0123, Opus 0x8005) | the Flex mixes all slices: decode, add the local one, encode; untouched while no local slice exists |
| FFT 0x8003, waterfall 0x8004, S-meter 0x8002, DAX | of a local slice/pan: replaced under the same stream id |

What a slice on a local receiver can do is what this program's receiver can do (`flex/aether.go`), not what the Flex DSP can.

## Safety

- Nothing that keys is ever sent by the relay itself; no buffering of `xmit`/`cw`. If either side breaks, both connections are closed at once.
- Local receivers mute on the Flex's `interlock` status. Other transmitters here stay locked until the Flex reports receive, and the reverse.

## Stages, each usable

0. Relay without any rule but ports and discovery, plus a recording (without call sign and serial). The user runs it at the real Flex.
1. Local receivers as RX antennas: status, audio, spectrum, S-meter.
2. DAX of local slices, several clients (multiFLEX).
3. FTDX10, SunSDR, Icom as TX antennas beside the Flex.

## Only the real radio can tell

Does it accept two clients from one IP (udpport each)? Does it stop transmitting when the TCP connection of the client breaks, and how fast? Added delay for
CW and PTT. What a muted slice still sends. No Flex is available here: stage 0 comes first for that reason. SmartLink (internet) is not planned.
