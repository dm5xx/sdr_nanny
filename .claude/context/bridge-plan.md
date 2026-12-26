# Bridge mode: the real FlexRadio as an OpenWebRX server (built 2026-12-26: `flex/bridge.go`, `flex/owrxserver.go`, `flex/bridge.html`, `dsp/iq.go`)

User wish 2026-12-26: a switch; when on, the stream of the FlexRadio that is passed on (`flex/relay.go`) is offered on a real OpenWebRX port
(https://github.com/jketterl/openwebrx): other software connects to it, and a browser can open it. Options `flexradio-bridge`, `-port` (8063), `-users` (4).

## Decided (user, 2026-12-26)

The bridge shows the panadapter of the AetherSDR connected through the relay: listeners move with it, and without AetherSDR there is nothing to hear
(the port says so). No panadapter and no multiFLEX place of its own.

## How it works

- `Bridge.link`: a connection of our own to the radio, only while somebody listens. DAX IQ 192 kHz; the pan is that of AetherSDR's active slice. All writing goes
  through `iqLink.send`; `TestBridge*` fail if anything that keys is ever sent.
- Channels: pan and channel are bound 1:1 (measured by AetherSDR's authors at a FLEX-6700), whoever binds takes it from the other. So a channel in use is left alone;
  if AetherSDR gave the pan a channel, we listen on that one and change neither binding nor rate (`borrowed`). `calm` avoids a quarrel over the binding.
- `iqLink.receive` is the only DSP goroutine: `dsp.NewIQReceiver` per listener, one `dsp.IQSpec` for all. A client that does not read loses audio before the codec, so ADPCM stays intact.
- While the radio transmits (`interlock`), listeners get silence, or the own transmission (`flex/onair.go`); if no samples come meanwhile, `receive` keeps the clock itself. A change of pan is no error for the listeners for 2 s (`iqPatience`).
- Listeners keep their offset when the centre moves, as at any OpenWebRX. OpenWebRX's own client starts audio only if `features` is not empty.
- Levels are dB below full scale (payload / 32768), not dBm.

## Measured (i7-6700HQ)

1.3 % of a core per listener, 0.8 % for the waterfall of all, 33 ms from the sample to the audio packet, 23 rows/s. C/C++ would gain nothing.
Checked with the Rimu Emulator, our page and OpenWebRX's own web client (audio 6145 B/s without gaps). Never at a real FlexRadio, nor with a real AetherSDR.

## Only the real radio can tell

IQ channels per model; whether a second client may bind a channel to a foreign pan (the emulator allows it; if refused, `client bind` is tried once, and the port says so. Then
the relay has to do it on the client's connection, with sequence numbers of its own); whether two streams on one channel both get data (`borrowed`); the sign of Q (mirrored
spectrum: conjugate in `iqData.samples`); what IQ does while transmitting.
