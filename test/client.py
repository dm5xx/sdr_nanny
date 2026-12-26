#!/usr/bin/env python3
"""End-to-end check: talks to a running `rx888flex -sim` the way AetherSDR does
(same command order, same packet decoding rules) and verifies what comes back."""
import math, socket, struct, sys, threading, time
from collections import defaultdict

HOST = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1"
fails = []
def check(ok, what):
    print(("  ok    " if ok else "  FEHLER ") + what)
    if not ok: fails.append(what)

class AE:
    def __init__(s, name="AetherSDR"):
        s.t = socket.create_connection((HOST, 4992)); s.f = s.t.makefile("rb")
        s.u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.u.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4 << 20)
        s.u.bind(("0.0.0.0", 0)); s.u.settimeout(.2)
        s.seq = 0; s.r = {}; s.obj = defaultdict(dict); s.log = []; s.meters = {}; s.removed = set()
        s.frames = defaultdict(list); s.rows = defaultdict(list); s.audio = defaultdict(list); s.mv = {}; s.part = {}
        s.last = {}; s.gaps = defaultdict(int); s.src = set(); s.big = 0; s.run = True; s.atime = defaultdict(list)
        s.ver = s.f.readline(); s.h = int(s.f.readline()[1:], 16)
        threading.Thread(target=s.rx, daemon=True).start(); threading.Thread(target=s.rxu, daemon=True).start()
    def rx(s):
        try:
            for l in s.f:
                l = l.decode().rstrip("\n"); s.log.append(l)
                if l[0] == "R":
                    q, c, b = l[1:].split("|", 2); s.r[int(q)] = (int(c, 16), b)
                elif l[0] == "S":
                    h, b = l[1:].split("|", 1); assert int(h, 16) == s.h
                    if b.startswith("meter "):
                        if "removed" in b: s.meters.pop(int(b.split()[1]), None); continue
                        for tok in filter(None, b[6:].split("#")):
                            i, kv = tok.split(".", 1); k, v = kv.split("=", 1); s.meters.setdefault(int(i), {})[k] = v
                        continue
                    e = b.find("=")
                    if e < 0: s.removed.add(b); continue
                    k = b.rfind(" ", 0, e); o = b[:k].strip()
                    for t in b[k+1:].split(): a, v = t.split("=", 1); s.obj[o][a] = v
        except (ValueError, OSError): pass
    def rxu(s):
        while s.run:
            try: d, a = s.u.recvfrom(65535)
            except socket.timeout: continue
            except OSError: return
            s.src.add(a); s.big = max(s.big, len(d))
            w0, sid, oui, cls = struct.unpack(">IIII", d[:16]); pcc = cls & 0xffff
            assert (w0 & 0xffff) * 4 == len(d), "length word"
            assert oui == 0x1C2D and cls >> 16 == 0x534C
            q = w0 >> 16 & 15; p = d[28:]
            if (sid, pcc) in s.last and q != (s.last[sid, pcc] + 1) & 15: s.gaps[sid, pcc] += 1
            s.last[sid, pcc] = q
            if pcc == 0x8003:
                st, n, bs, tot, fi = struct.unpack(">HHHHI", p[:12]); assert bs == 2
                k = (sid, fi, tot); b = s.part.setdefault(k, {}); b[st] = struct.unpack(">%dH" % n, p[12:12+2*n])
                if sum(map(len, b.values())) == tot:
                    s.frames[sid].append((time.time(), [v for i in sorted(b) for v in b[i]])); del s.part[k]
            elif pcc == 0x8004:
                lo, bw, dur, wd, ht, tc, ab, tot, fb = struct.unpack(">qqIHHIIHH", p[:36]); assert ht == 1
                k = ("w", sid, tc, tot); b = s.part.setdefault(k, {}); b[fb] = struct.unpack(">%dh" % wd, p[36:36+2*wd])
                if sum(map(len, b.values())) == tot:
                    s.rows[sid].append((time.time(), lo / 2**20, bw / 2**20, [v / 128 for i in sorted(b) for v in b[i]], ab, dur)); del s.part[k]
            elif pcc == 0x3E3:
                assert len(p) % 8 == 0
                s.audio[sid] += struct.unpack(">%df" % (len(p)//4), p); s.atime[sid].append(time.time())
            elif pcc == 0x8002:
                for i in range(0, len(p), 4): m, v = struct.unpack(">Hh", p[i:i+4]); s.mv[m] = v / 128
    def cmd(s, c, want=0):
        s.seq += 1; q = s.seq; s.t.sendall(f"C{q}|{c}\n".encode()); t = time.time()
        while q not in s.r:
            if time.time() - t > 3: check(False, f"keine Antwort auf {c!r}"); return (1, "")
            time.sleep(.002)
        if want is not None and s.r[q][0] != want: check(False, f"{c!r} -> {s.r[q]}")
        return s.r[q]
    def connect(s):
        s.cmd("client program AetherSDR"); uid = s.cmd("client gui")[1]
        s.cmd("client station Test"); s.cmd("client set send_reduced_bw_dax=1"); s.cmd("client set enforce_network_mtu=1 network_mtu=1500"); s.cmd("keepalive enable")
        for t in "slice pan tx atu amplifier meter audio gps apd client xvtr".split(): s.cmd(f"sub {t} all")
        s.cmd("mic list"); s.u.sendto(b"\0", (HOST, 4993)); s.cmd(f"client udpport {s.u.getsockname()[1]}"); s.info = s.cmd("info")[1]
        for t in "tnf memories cwx dax daxiq radio codec dvk navtex usb_cable spot waveform license".split(): s.cmd(f"sub {t} all")
        s.slices0 = s.cmd("slice list")[1]; return uid
    def pan(s, w=1500, h=600):
        a = s.cmd("display panafall create x=100 y=100")[1].split(","); time.sleep(.05)
        s.cmd(f"display pan set {a[0]} xpixels={w} ypixels={h}"); s.cmd(f"display pan rfgain_info {a[0]}"); return a
    def clear(s): s.frames.clear(); s.rows.clear(); s.audio.clear(); s.atime.clear()
    def close(s): s.run = False; s.t.close(); s.u.close()

def tone(x, rate=24000):
    x = x[-16384:]; n = len(x); best = (0, 0)
    import numpy as np
    X = np.abs(np.fft.rfft(np.array(x) * np.hanning(n))) / n * 4; i = int(X.argmax()); return i * rate / n, float(X[i])

a = AE(); uid = a.connect()
print("Verbindungsaufbau")
check(a.ver.startswith(b"V1.4."), "Version " + a.ver.decode().strip()); check(len(uid) == 36, "Client-ID " + uid)
check("model=FLEX-6700R" in a.info, a.info); check(a.slices0 == "", "keine alten Slices")
pid, wid = a.pan(); P, W = int(pid, 16), int(wid, 16)
sid = a.cmd(f"slice create pan={pid} freq=14.024400 rxant=ANT1 mode=USB")[1]; S = f"slice {sid}"
a.cmd(f"display pan set {pid} center=14.100000 bandwidth=0.200000"); a.cmd(f"display pan set {pid} min_dbm=-150 max_dbm=-30")
rx = int(a.cmd("stream create type=remote_audio_rx compression=none")[1], 16)
a.cmd("stream create type=remote_audio_tx compression=opus"); time.sleep(.3)
o = a.obj[f"display pan {pid}"]
check(o.get("waterfall") == wid and int(o["client_handle"], 16) == a.h, f"Pan-Status: {o}")
check(a.obj[S].get("mode") == "USB" and a.obj[S]["pan"] == pid and a.obj[S]["filter_hi"] == "2900", f"Slice-Status {S}")
check(a.obj["stream 0x%08X" % rx].get("type") == "remote_audio_rx", "Audio-Stream-Status")
check(any(m.get("src") == "SLC" and m["num"] == sid and m["nam"] == "LEVEL" for m in a.meters.values()), "S-Meter definiert")
print("Panadapter und Wasserfall")
a.clear(); time.sleep(4)
def peak(px, c, bw, lo=-150, hi=-30, h=600, near=None):
    n = len(px); d = [hi - p / (h - 1) * (hi - lo) for p in px]
    rng = range(n) if near is None else [i for i in range(n) if abs(c - bw/2 + (i+.5)*bw/n - near) < bw/40]
    i = max(rng, key=lambda k: d[k]); return c - bw/2 + (i + .5) * bw / n, d[i], sorted(d)[n//2]
F = a.frames[P]; f, d, floor = peak(F[-1][1], 14.1, .2, near=14.074)
check(abs(len(F) / 4 - 25) < 2, f"{len(F)/4:.1f} Bilder/s"); check(len(F[-1][1]) == 1500, "1500 Punkte")
check(abs(f - 14.074) < .0002 and abs(d + 73) < 1.5, f"Träger 14,074: {f:.5f} MHz, {d:.1f} dBm; Grundrauschen {floor:.0f} dBm")
R = a.rows[W]; t, lo, bw, row, ab, dur = R[-1]; i = max(range(len(row)), key=lambda k: row[k])
check(abs(lo - 14.0e6) < 1 and abs(bw * len(row) - 200e3) < 1, f"Wasserfall-Achse {lo:.0f} Hz + {len(row)} x {bw:.1f} Hz")
check(abs(lo + (i + .5) * bw - 14.074e6) < 200 or abs(lo + (i + .5) * bw - 14.025e6) < 200, "Wasserfall-Signal an richtiger Stelle")
check(80 < ab / 128 < 130, f"Schwarzwert {ab/128:.0f}, Signal {row[i]:.0f}"); check(abs(4000 / len(R) - dur) < 15, f"{len(R)/4:.1f} Zeilen/s, gemeldet {dur} ms")
check(a.big <= 1500, f"größtes Paket {a.big} Byte"); check({x[1] for x in a.src} == {4993}, "Quellport 4993")
print("Audio")
x = a.audio[rx]; n = len(x) / 2; g = max(b - c for b, c in zip(a.atime[rx][1:], a.atime[rx]))
check(abs(n / 4 / 24000 - 1) < .02, f"{n/4:.0f} Abtastwerte/s, größte Lücke {g*1000:.0f} ms")
best = max((tone(x[k*2:(k+8192)*2:2]) for k in range(0, int(n) - 8192, 8192)), key=lambda v: v[1])
check(abs(best[0] - 600) < 12 and best[1] > .03, f"CW auf 14,025 als {best[0]:.0f} Hz hörbar, Pegel {best[1]:.2f}")
check(x[::2] == x[1::2], "links = rechts")
a.cmd(f"slice set {sid} audio_mute=1"); time.sleep(.4); a.clear(); time.sleep(.5); check(max(map(abs, a.audio[rx])) < 1e-3, "Stumm")
a.cmd(f"slice set {sid} audio_mute=0"); a.cmd(f"slice set {sid} audio_pan=0"); time.sleep(.4); a.clear(); time.sleep(.6)
check(max(map(abs, a.audio[rx][1::2])) < 1e-3 < max(map(abs, a.audio[rx][::2])), "Balance ganz links"); a.cmd(f"slice set {sid} audio_pan=50")
print("Slice-Bedienung")
grid = 61.44e6 / 2**20; off = round(14.074e6 / grid) * grid - 14.074e6   # the simulator's carriers sit on this raster
a.cmd(f"slice tune {sid} 14.074000 autopan=0"); a.cmd(f"slice set {sid} mode=CW"); time.sleep(.6)
check(a.obj[S]["RF_frequency"] == "14.074000" and a.obj[S]["mode"] == "CW" and a.obj[S]["filter_lo"] == "-200", "Abstimmen, Betriebsart, Filterwechsel gemeldet")
check(a.obj[f"display pan {pid}"]["center"] == "14.100000", "Pan bleibt bei autopan=0 stehen")
m = a.mv.get(10 + int(sid)); check(abs(m + 73) < 1, f"S-Meter {m:.1f} dBm (erwartet -73)")
a.clear(); time.sleep(1); f0 = tone(a.audio[rx][::2])[0]; check(abs(f0 - 600 - off) < 4, f"CW-Ton {f0:.0f} Hz (Träger liegt {off:+.0f} Hz)")
a.cmd("cw pitch 750"); time.sleep(.3); a.clear(); time.sleep(1); f0 = tone(a.audio[rx][::2])[0]; check(abs(f0 - 750 - off) < 4, f"CW-Ton nach Pitch 750: {f0:.0f} Hz")
a.cmd(f"filt {sid} -50 50"); time.sleep(.1); check(a.obj[S]["filter_hi"] == "50", "filt")
a.cmd(f"slice set {sid} mode=AM"); a.cmd(f"slice tune {sid} 6.070000"); time.sleep(.5)
check(abs(float(a.obj[f"display pan {pid}"]["center"]) - 6.07) < 1e-6, "Pan folgt beim Sprung aus dem Bild"); a.clear(); time.sleep(1)
f0, l = tone(a.audio[rx][::2]); check(abs(f0 - 996) < 6, f"AM-Sender 6,070: Ton {f0:.0f} Hz, Pegel {l:.2f}")
a.cmd(f"slice tune {sid} 99.0", want=0x50000014); time.sleep(.1); check(a.obj[S]["RF_frequency"] == "6.070000", "Frequenz außerhalb abgelehnt")
a.cmd(f"slice set {sid} apf=1 step=50 lock=1"); time.sleep(.1); check(a.obj[S].get("apf") == "0" and a.obj[S]["step"] == "50" and a.obj[S]["lock"] == "1", "APF hat hier niemand, der Schalter geht zurück; andere Einstellungen bleiben"); a.cmd(f"slice set {sid} lock=0")
a.cmd("xmit 1", want=0x50000063); check(a.obj["interlock"].get("state") == "NOT_READY", "Senden abgelehnt")
print("DAX")
a.cmd(f"slice set {sid} dax=1"); dx = int(a.cmd("stream create type=dax_rx dax_channel=1")[1], 16); a.clear(); time.sleep(2)
check(abs(len(a.audio[dx]) / 2 / 48000 - 1) < .03, f"DAX 1: {len(a.audio[dx])/4:.0f} Abtastwerte/s")
print("Volle Last: 4 Panadapter auf verschiedenen Bändern, 4 Slices, einer 14,7 MHz breit")
pans = [(P, 6.07, .2, 6.07, -50)]
for c, bw, sig, lvl in ((3.6, .3, 3.573, -80), (21.1, 2.0, 21.074, -85), (15.0, 14.745601, 14.074, -73)):
    q = a.pan(1800); a.cmd(f"display pan set {q[0]} center={c:.6f} bandwidth={bw:.6f}"); a.cmd(f"display pan set {q[0]} min_dbm=-150 max_dbm=-30")
    a.cmd(f"slice create pan={q[0]} freq={sig:.6f} mode=CW"); pans.append((int(q[0], 16), c, bw, sig, lvl))
time.sleep(1.5); a.clear(); gaps0 = dict(a.gaps); time.sleep(5)
for p, c, bw, sig, lvl in pans:
    f, d, fl = peak(a.frames[p][-1][1], c, bw, near=sig); pix = bw / len(a.frames[p][-1][1])
    check(abs(f - sig) < pix * 1.6 and abs(d - lvl) < 2, f"0x{p:08X} {c} MHz ±{bw/2:.2f}: Signal {f:.4f} MHz {d:.1f} dBm (soll {sig} / {lvl}), {len(a.frames[p])/5:.0f} Bilder/s")
for n, (p, c, bw, sig, lvl) in enumerate(pans[1:], 1): check(abs(a.mv[10 + n] - lvl) < 1.2, f"S-Meter Slice {n}: {a.mv[10+n]:.1f} dBm")
check(abs(len(a.audio[rx]) / 2 / 120000 - 1) < .02, f"Audio läuft weiter: {len(a.audio[rx])/10:.0f} Abtastwerte/s")
lost = {k: v - gaps0.get(k, 0) for k, v in a.gaps.items() if v > gaps0.get(k, 0)}; check(not lost, f"keine Lücken in den Sequenznummern {lost or ''}")
print("RF-Gain, zweiter Client, Abbau")
a.cmd(f"display pan set {pid} rfgain=-10"); time.sleep(1); check(a.obj[f"display pan {pid}"]["rfgain"] == "-10", "RF-Gain gemeldet"); check(abs(a.mv[11] + 80) < 1.5, f"Pegelanzeige bleibt beim Gain-Wechsel richtig: {a.mv[11]:.1f} dBm")
b = AE(); b.connect(); q = b.pan(800); s2 = b.cmd(f"slice create pan={q[0]} freq=7.074 mode=CW")[1]; time.sleep(1.5)
check(abs(b.mv[10 + int(s2)] + 75) < 1.5 and s2 == "4", f"zweites AetherSDR parallel: Slice {s2}, {b.mv[10+int(s2)]:.1f} dBm")
b.close(); time.sleep(.5)
a.cmd(f"display pan remove {pid}"); a.cmd(f"display panafall remove {wid}"); time.sleep(.3); a.clear(); time.sleep(.5)
check(not a.frames[P] and not a.rows[W], "entfernter Pan sendet nicht mehr"); check(a.cmd("slice list")[1] == "1 2 3", "Slice des Pans mit entfernt")
a.close(); time.sleep(.5); c = AE(); c.connect(); check(c.slices0 == "" , "nach Neuverbindung aufgeräumt"); c.close()
print("\n%s" % ("ALLES OK" if not fails else f"{len(fails)} FEHLER: " + "; ".join(fails))); sys.exit(bool(fails))
