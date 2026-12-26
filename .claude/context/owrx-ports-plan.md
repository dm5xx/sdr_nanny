# Next task: an OpenWebRX port for every receiver (not started, asked for 2026-12-27)

User wish: like the FlexRadio on 8063 (`flexradio-bridge`), all other receivers get an OpenWebRX port, too, so that a listener needs only a browser.
Example from the user: FTDX10 with the SDRplay, receiving and transmitting. Today these have only a Web-888 port (8064-8073), which needs a client
such as AetherSDR; that stays as it is.

## What is there

- `flex/owrxserver.go` (listener: handshake, commands, audio, ADPCM, waterfall) and `flex/bridge.html` (page). They depend on `Bridge`: `Name`, `Users`, `view`, `users`,
  `tx`, `Relay` (only for `s.air`). `listener.feed` takes complex IQ, made for the 192 kHz of the DAX stream.
- `flex/kiwi.go`: the same job for a `Source`: `guest` in `Source.guests` (moves the window of a tuner, `follow`; a transceiver follows its latest listener, `follower`),
  `dsp.NewReceiver` on `r.wb`, `kiwiWaterfall`, `look`, places (`kiwiUsers`). `serveFace` in `web.go` opens the ports, `face` in `main.go` calls it.
- Own transmission: `rx.Own = s.air.listen(&airTap{})` per listener is all it needs (`flex/onair.go`); `RxParams.RF` must be the frequency at the antenna.
- `flex/direct.go`: Icom as a receiver has no samples, only audio and a scope; one frequency for all.

## Likely way (a proposal, check it first)

Split what a listener needs from `Bridge` into a small interface (view, places, a receiver, rows of the waterfall); `Bridge` is one implementation, `Source` the other,
with its listeners as `guests`. Do not copy the protocol.

## Ask the user first

- Ports: 8063-8073 are taken, 8074 and up belong to `openwebrx`. Fixed per device, as the others?
- One switch for all or one per device; off by default like `flexradio-bridge`? How many listeners?
- What a listener sees: OpenWebRX shows one section of fixed width. RX888 has the whole of HF (sections as "profiles", one per band?), a tuner only its window,
  and there the listeners share it with AetherSDR.

## Keep in mind

- No password: home network or VPN only; receive only, a listener must never key anything.
- New options: `settings/fields.go`, `packaging/sdr-nanny.conf`, LIESMICH; status page and window -> `web-tests/tests/`, `app/test_app.cpp`; ports -> `workflows.md`, UEBERGABE §7.
- `kv()` returns lower-case keys. Go `strings.Fields` on `cw…` lines: see `TestListenAlongNewKey`.
