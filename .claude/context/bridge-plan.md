# Bridge mode: the real FlexRadio as an OpenWebRX server (planned, nothing built)

User wish 2026-12-26: a switch; when on, the stream of the FlexRadio that is passed on (`flex/relay.go`) is offered on a **real OpenWebRX port**
(https://github.com/jketterl/openwebrx): other software connects to it, and a browser can open it. Must stay extremely fast; C/C++ allowed if needed.

## Way: DAX IQ, not audio

`stream create type=dax_iq daxiq_channel=N`, `display pan set <pan> daxiq_channel=N`, `stream set <id> daxiq_rate=192000`. Probed at the Rimu Emulator 2026-12-26:
classes 0x02E3..0x02E6 (24/48/96/192 kHz), 28 bytes header, 512 pairs of float32 (status says `payload_endian=little`), 4 bytes trailer: 2.7 ms per packet at 192 kHz.
Every listener tunes by itself inside the 192 kHz, no slice is taken, and that is what an OpenWebRX profile is (`center_freq`, `samp_rate`).
Tapping the audio instead would give one frequency for all and need a slice.

## Rating

- Load: a listener with audio costs about 0.8 % of one core (measured with the Web-888 face of a transceiver: 7.6 ms per second). 192 kHz is 1/320 of what the RX888 path
  handles, so the input must NOT be blown up to the 7.68 MS/s of the other IQ sources (`sdrplay.Real`): a complex channel path at 192 kHz is needed.
- Latency: 2.7 ms packet + filter + 10..20 ms audio packets. OpenWebRX has no fixed audio frame; the Web-888 format forces 43 ms (512 samples at 12 kHz).
- C/C++: no gain expected. The time is spent waiting for packets, not computing, and the hot loops already use SIMD. cgo is excluded by project rule. Measure first.
- The relay must not notice: own connection to the radio, own goroutines, listeners that do not read lose packets (as in `kiwiSound`).

## To build

1. `flex/bridge.go`: connection to the radio, IQ stream, following centre and antenna of the pan; never sends anything that keys.
2. Channel path for complex 192 kHz in `dsp/` with a benchmark; one FFT for the waterfall of all listeners.
3. `flex/owrxserver.go`: the server side of the protocol whose client side is in `flex/owrx.go` (handshake, config, receiver details, smeter, FFT and audio with ADPCM or none, `dspcontrol`).
4. A small page of our own for the browser, speaking the same protocol. OpenWebRX is AGPL-3.0: do not copy its page without asking the user.
5. Options `flexradio-bridge`, port, listeners; card and `/api/info`; tests with `flex/owrx.go` as client, `test/owrx.py`, and a real OpenWebRX client.

## Decided (user, 2026-12-26)

The bridge shows the panadapter of the AetherSDR connected through the relay: listeners move with it, and without AetherSDR there is nothing to hear
(the port says so). No panadapter and no multiFLEX place of its own.

Only the real radio can tell: IQ channels per model, whether a second client may bind a channel to a foreign pan (else the relay has to do it on the client's
connection, with sequence numbers of its own whose answers the client does not see).
