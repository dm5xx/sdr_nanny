#!/usr/bin/env python3
"""Checks the KiwiSDR/Web-888 face of a running `rx888flex -sim`, using the
command order of AetherSDR's KiwiSdrClient and its frame checks."""
import base64, os, socket, struct, sys, time, urllib.request
import numpy as np
HOST = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1"; PORT = 8073
fails = []
def check(ok, what):
    print(("  ok    " if ok else "  FEHLER ") + what)
    if not ok: fails.append(what)

class WS:
    def __init__(s, path):
        s.s = socket.create_connection((HOST, PORT)); s.s.settimeout(5)
        s.s.sendall((f"GET {path} HTTP/1.1\r\nHost: {HOST}:{PORT}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                     f"Sec-WebSocket-Key: {base64.b64encode(os.urandom(16)).decode()}\r\nSec-WebSocket-Version: 13\r\n\r\n").encode())
        s.buf = b""
        while b"\r\n\r\n" not in s.buf: s.buf += s.s.recv(4096)
        head, s.buf = s.buf.split(b"\r\n\r\n", 1); assert b" 101 " in head, head
    def send(s, text):
        p = text.encode(); m = os.urandom(4); h = bytes([0x81, 0x80 | len(p)]) if len(p) < 126 else bytes([0x81, 0xFE]) + struct.pack(">H", len(p))
        s.s.sendall(h + m + bytes(b ^ m[i & 3] for i, b in enumerate(p)))
    def need(s, n):
        while len(s.buf) < n:
            d = s.s.recv(65536)
            if not d: raise EOFError
            s.buf += d
    def recv(s):
        s.need(2); n = s.buf[1] & 127; o = 2
        if n == 126: s.need(4); n = struct.unpack(">H", s.buf[2:4])[0]; o = 4
        s.need(o + n); p, s.buf = s.buf[o:o+n], s.buf[o+n:]; return p
    def until(s, key, t=5):
        end = time.time() + t; seen = []
        while time.time() < end:
            p = s.recv()
            if p[:3] == b"MSG":
                seen.append(p.decode())
                if key in p.decode().split() or any(x.startswith(key + "=") for x in p.decode().split()): return seen
        raise TimeoutError(key)

st = dict(l.split("=", 1) for l in urllib.request.urlopen(f"http://{HOST}:{PORT}/status").read().decode().splitlines())
check(st["status"] == "active" and st["users_max"] == "8", f"/status: {st['name']}, {st['users']} von {st['users_max']} belegt")
grid = 61.44e6 / 2**20
for prefix in ("/kiwi", "/ws/kiwi"):
    print("Audio über", prefix)
    a = WS(f"{prefix}/1766623456789/SND")
    a.send("SET auth t=kiwi p=#"); a.send("SET ident_user=DL0TEST"); a.send("SET compression=0")
    m = " ".join(a.until("audio_rate")); check("badp=0" in m and "audio_rate=12000" in m, "Anmeldung, audio_rate")
    a.send("SET AR OK in=12000 out=24000"); a.until("sample_rate")
    for c in ("SERVER DE CLIENT AetherSDR SND", "SET squelch=0 param=0.00", "SET genattn=0", "SET gen=0 mix=-1",
              "SET agc=1 hang=0 thresh=-100 slope=6 decay=1000 manGain=50", "SET mod=usb low_cut=100 high_cut=2900 freq=14073.000", "SET keepalive"): a.send(c)
    def listen(sec):
        fr = []; t0 = time.time()
        while time.time() - t0 < sec:
            p = a.recv()
            if p[:3] == b"SND": fr.append(p)
        return fr
    listen(.7); fr = listen(3)
    check(all(len(f) == 1034 and f[3] == 0 for f in fr), "Rahmen 1034 Byte, PCM"); sq = [struct.unpack("<I", f[4:8])[0] for f in fr]
    check(sq == list(range(sq[0], sq[0] + len(sq))), "Sequenz lückenlos"); check(abs(len(fr) * 512 / 3 / 12000 - 1) < .04, f"{len(fr)*512/3:.0f} Abtastwerte/s")
    x = np.frombuffer(b"".join(f[10:] for f in fr), ">i2").astype(float) / 32768; X = np.abs(np.fft.rfft(x * np.hanning(len(x)))); f0 = X.argmax() * 12000 / len(x)
    off = round(14.074e6 / grid) * grid - 14.074e6
    check(abs(f0 - 1000 - off) < 3 and .05 < np.abs(x).max() < .95, f"USB: Träger 14,074 als {f0:.0f} Hz, Spitze {np.abs(x).max():.2f}")
    sm = struct.unpack(">h", fr[-1][8:10])[0] / 10 - 127; check(abs(sm + 73) < 1, f"S-Meter {sm:.1f} dBm")
    a.send("SET mod=am low_cut=-4900 high_cut=4900 freq=6070.000"); listen(.7); fr = listen(2)
    x = np.frombuffer(b"".join(f[10:] for f in fr), ">i2").astype(float); X = np.abs(np.fft.rfft(x * np.hanning(len(x)))); f0 = X.argmax() * 12000 / len(x)
    check(abs(f0 - 17 * grid) < 3, f"AM 6,070: Ton {f0:.0f} Hz")
    a.send("SET mod=cw low_cut=200 high_cut=1000 freq=14024.400"); listen(.7); fr = listen(3)
    x = np.frombuffer(b"".join(f[10:] for f in fr), ">i2").astype(float); X = np.abs(np.fft.rfft(x * np.hanning(len(x)))); f0 = X.argmax() * 12000 / len(x)
    off = round(14.025e6 / grid) * grid - 14.025e6; check(abs(f0 - 600 - off) < 6, f"CW wie von AetherSDR umgerechnet: {f0:.0f} Hz")
    a.s.close()
print("Wasserfall")
w = WS("/kiwi/1766623456789/W/F"); w.send("SET auth t=kiwi p=#")
m = " ".join(w.until("wf_setup")); check("zoom_max=14" in m and "bandwidth=30720000" in m and "wf_fft_size=1024" in m, "Metadaten")
for c in ("SERVER DE CLIENT AetherSDR W/F", "SET wf_comp=0", "SET send_dB=1", "SET zoom=0 start=0", "SET maxdb=-10 mindb=-110", "SET interp=13", "SET window_func=2", "SET wf_speed=4"): w.send(c)
def rows(sec, zoom, start):
    r = []; t0 = time.time()
    while time.time() - t0 < sec:
        p = w.recv()
        if p[:3] == b"W/F" and struct.unpack("<II", p[4:12]) == (start, zoom): r.append(p)
    return r
r = rows(3, 0, 0); check(len(r) > 40 and all(len(p) == 1040 for p in r), f"{len(r)/3:.0f} Zeilen/s zu 1040 Byte")
b = np.frombuffer(r[-1][16:], "u1").astype(float) - 255; i = int(b.argmax())
check(abs((i + .5) * 30.72e6 / 1024 - 6.07e6) < 30e3 and abs(b[i] + 50) < 1.5, f"Gesamtband: stärkstes Signal {(i+.5)*30.72/1024:.2f} MHz, {b[i]:.0f} dBm (AM-Sender 6,07 / -50)")
for zoom, f in ((8, 14.074e6), (13, 7.074e6)):
    span = 30.72e6 / 2**zoom; start = round((f - span / 2) / 30.72e6 * (1024 << 14)); w.send(f"SET zoom={zoom} start={start}"); r = rows(4, zoom, start)
    b = np.frombuffer(r[-1][16:], "u1").astype(float) - 255; i = int(b.argmax()); lvl = -73 if zoom == 8 else -75
    want = 512 + (round(f / grid) * grid - f) / (span / 1024)   # the simulator's carrier raster
    check(abs(i - want) <= 2 and abs(b[i] - lvl) < 1.5, f"Zoom {zoom} ({span/1000:.1f} kHz): Träger in Spalte {i} (soll {want:.0f}), {b[i]:.0f} dBm (soll {lvl})")
u = urllib.request.urlopen(f"http://{HOST}:{PORT}/status").read().decode(); w.s.close()
print("\n%s" % ("ALLES OK" if not fails else f"{len(fails)} FEHLER: " + "; ".join(fails))); sys.exit(bool(fails))
