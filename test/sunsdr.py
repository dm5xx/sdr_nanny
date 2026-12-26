#!/usr/bin/env python3
"""SunSDR2 PRO, Empfang: ein nachgebautes Gerät auf 127.0.0.2, SDR-Nanny auf
127.0.0.1 und ein Client, der sich wie AetherSDR verhält."""
import os, sys, struct, socket, subprocess, threading, time
import numpy as np
here = os.path.dirname(os.path.abspath(__file__))
BIN = sys.argv[1] if len(sys.argv) > 1 else "./sdr-nanny"; sys.argv = sys.argv[:1]
exec(open(os.path.join(here, "client.py")).read().split("\ndef tone")[0])
HOST = "127.0.0.1"; ME = "127.0.0.2"; RATE = 312500

class Sun:
    """Antwortet auf Suche und Befehle und sendet I/Q, solange es Antwortpakete bekommt."""
    SIG = [(3.573, -80), (7.074, -75), (14.074, -73), (14.150, -95), (50.313, -90)]
    def __init__(s, ctrl=50001, data=50002, search=True):
        s.search = search
        s.ctrl, s.data = ctrl, data
        s.c = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.c.bind((ME, ctrl))
        s.d = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.d.bind((ME, data)); s.d.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 1 << 22)
        s.log = []; s.on = False; s.f = 0; s.att = 0x82; s.ant = 0; s.alive = 0; s.hush = 0; s.sent = 0; s.mox = 0; s.txiq = 0; s.wrongport = 0; s.dead = False; s.keyed = False; s.mute = set(); s.odd = set(); s.lag = 0; s.skip = {}; s.when = []; s.iq = []; s.told = 0; s.fwd = 128
        s.lose = 0; s.beats = 0; s.swap = 0; s.kept = None
        for t in (s.ctl, s.rx, s.tx, s.beat): threading.Thread(target=t, daemon=True).start()
    def ctl(s):
        while True:
            b, a = s.c.recvfrom(2000)
            if s.dead: continue
            if b[2] == 0 and b[3] == 0x1A:
                if b[0] == 1 and len(b) == 24:
                    w = sum(struct.unpack("<12H", b)); w = (w & 0xffff) + (w >> 16); r = bytearray(24); r[:4] = b"\x01\xff\x01\x1a"
                    if w == 0xffff and s.search: s.c.sendto(bytes(r), a)
                continue
            if a[1] != s.ctrl: s.wrongport += 1; continue
            op, n = b[2], struct.unpack("<H", b[4:6])[0]; assert len(b) == 18 + n and b[10] == 1
            if op != 0x18: s.log.append((op, b[18:])); s.when.append(time.time())
            if op == 1: s.on = b[54] == 1 and b[56] == 3 and b[58] == 3 and b[18] == 0x14; s.alive = time.time()
            if op == 2: s.on = False
            if op == 9: s.f = struct.unpack("<Q", b[18:])[0] / 10
            if op == 5: s.att = b[18]
            if op == 0x15: s.ant = b[18]
            if op == 6: s.mox += b[18]; s.keyed = b[18] == 1; s.alive = time.time()
            if op in s.odd: b = b[:2] + b"\x18" + b[3:]   # an answer that belongs to another command
            time.sleep(s.lag)
            if s.skip.get(op, 0) > 0: s.skip[op] -= 1; continue
            if op not in s.mute: s.c.sendto(b[:18], a)
    def beat(s):
        """beim Senden gibt das Gerät den Takt: ein leeres Paket alle 5,12 ms, gezählt ab 0"""
        while True:
            if not s.keyed or s.dead: time.sleep(.001); continue
            t = time.time(); k = 0
            while s.keyed and not s.dead:
                t += .00512; time.sleep(max(0, t - time.time()))
                if s.lose and k % s.lose == s.lose - 1: k += 1; continue
                s.d.sendto(b"\x01\xff\xfd\xff\xb0\x04" + struct.pack("<H", k & 0xffff) + b"\x02\x01" + bytes(1200), (HOST, s.data)); k += 1; s.beats += 1
    def rx(s):
        while True:
            b, a = s.d.recvfrom(2000)
            if len(b) == 1210 and b[2] == 0xFE and not any(b[10:]): s.hush += 1; s.alive = time.time()
            elif b[2] == 0xFD: s.txiq += 1; s.iq.append((time.time(), s.keyed, b))
    def tx(s):
        seq = 0; n = 0; t = time.time(); rng = np.random.default_rng(1); N = 200 * 32
        while True:
            t += N / RATE; time.sleep(max(0, t - time.time()))
            if s.keyed and s.on and not s.dead and time.time() - s.told > .1: s.told = time.time(); s.d.sendto(b"\x01\xff\x00\x1f" + bytes(2) + struct.pack("<HHHHHHffff", 2500, 500, 0, 4095, 0xFFFF, 136, 41, 20, 1.5, 20), (HOST, s.data))
            if not s.on or s.dead or s.keyed or time.time() - s.alive > 2: s.alive = min(s.alive, time.time()); n += N; continue
            k = np.arange(n, n + N) / RATE; n += N; att = {0x80: -20, 0x81: -10, 0x82: 0, 0x83: 10}[s.att]
            z = (rng.normal(size=N) + 1j * rng.normal(size=N)) * 10 ** ((-120 - 19 + att) / 20) * np.sqrt(RATE / 2800 / 2)
            for mhz, dbm in s.SIG:
                o = mhz * 1e6 - s.f
                if abs(o) < 150e3 and s.ant in (1, 2) and (mhz < 50 or s.ant == 2): z += 10 ** ((dbm - 19 + att) / 20) * np.exp(2j * np.pi * ((o * k) % 1))
            v = np.empty((N, 2), "<i4"); v[:, 0] = np.rint(z.real * 8388607); v[:, 1] = np.rint(z.imag * 8388607)
            p = v.view(np.uint8).reshape(N, 2, 4)[:, :, :3].reshape(-1, 1200)
            for r in p:
                k = b"\x01\xff\xfe\xff\xb0\x04" + struct.pack("<H", seq & 0xffff) + b"\x01\x00" + r.tobytes(); seq += 1; s.sent += 1
                if s.swap and seq % s.swap == 0 and s.kept is None: s.kept = (seq + 2, k); continue   # overtaken by three others, as in a VPN
                s.d.sendto(k, (HOST, s.data))
                if s.kept and seq > s.kept[0]: s.d.sendto(s.kept[1], (HOST, s.data)); s.kept = None
            if n % (N * 25) == 0: s.d.sendto(b"\x01\xff\x00\x1f" + bytes(10) + struct.pack("<HHf", 110, 136, 41) + bytes(12), (HOST, s.data))

# sunsdr_tx.py uses everything above this line
s = Sun(51001, 51002, search=False)  # behind a VPN the search stays unanswered; changed at the device; sunsdr_tx.py uses the ones it is delivered with
p = subprocess.Popen([BIN, "-ip", HOST, "-web", "127.0.0.1:8073", "-rx888=false", "-sunsdr", ME, "-sunsdr-port", "51001", "-sunsdr-data-port", "51002", "-sunsdr-ant", "2"], stderr=subprocess.PIPE, text=True)
lines = []; threading.Thread(target=lambda: [lines.append(l) for l in p.stderr], daemon=True).start(); time.sleep(7)
print("SunSDR2 PRO, Empfang")
check(any("verbunden" in l for l in lines), "ohne Antwort auf die Suche eingeschaltet"); check(s.wrongport == 0, "Befehle kommen vom eingestellten Port")
a = AE(); a.connect(); pid = a.pan()[0]; sid = a.cmd(f"slice create pan={pid} freq=14.073 mode=USB")[1]; S = f"slice {sid}"; time.sleep(.5)
check(a.obj[S]["rxant"] == "SUNSDR-2" and a.obj[S]["ant_list"] == "SUNSDR-1,SUNSDR-2" and s.ant == 2 and "FLEX-6700R" in a.info, "Antennen SUNSDR-1 und -2, als reiner Empfänger gemeldet")
time.sleep(14)  # die Aussteuerung regelt in Stufen von 3 s
def look(mhz, span=.1):
    a.cmd(f"display pan set {pid} center={mhz} bandwidth={span} min_dbm=-150 max_dbm=-50 average=0"); time.sleep(1.2); a.clear(); time.sleep(1)
    fr = [f for t, f in a.frames[int(pid, 16)]]
    if not fr: return -999, 0, 0, 0
    f = np.array(fr[-1]); k = f.argmin(); return -50 - f[k] * 100 / 599, mhz + ((k + .5) / len(f) - .5) * span, len(fr), -50 - np.median(f) * 100 / 599
for hz, want in ((14.074, -73), (7.074, -75), (3.573, -80), (50.313, -90)):
    a.cmd(f"slice tune {sid} {hz - .001:.6f}"); time.sleep(.4); db, at, n, fl = look(hz + .01)
    check(abs(db - want) < 1.5 and abs(at - hz) < .0003 and n > 12, f"{hz} MHz: {db:.1f} dBm bei {at:.4f}, Rauschen {fl:.0f} dBm je Bildpunkt, {n} Bilder")
a.cmd(f"slice tune {sid} 50.312"); a.cmd(f"slice set {sid} rxant=SUNSDR-1"); time.sleep(.6); lost = look(50.313)[0]
check(s.ant == 1 and a.obj[S]["rxant"] == "SUNSDR-1" and a.obj[f"display pan {pid}"]["rxant"] == "SUNSDR-1" and lost < -110, f"Buchse 1 gewählt, dort nichts auf 50.313 MHz ({lost:.0f} dBm)")
a.cmd(f"display pan set {pid} rxant=SUNSDR-2"); time.sleep(.6); back = look(50.313)[0]; check(s.ant == 2 and a.obj[S]["rxant"] == "SUNSDR-2" and abs(back + 90) < 1.5, f"zurück auf Buchse 2: {back:.1f} dBm")
a.cmd(f"slice tune {sid} 14.073000"); st = int(a.cmd("stream create type=remote_audio_rx compression=none")[1], 16); time.sleep(2); a.clear(); time.sleep(3)
x = np.array(a.audio[st][::2]); f = np.abs(np.fft.rfft(x * np.hanning(len(x)))); k = f.argmax() * 24000 / len(x); q = np.abs(x[:len(x)//240*240]).reshape(-1, 240).max(1)
check(abs(len(x) / 72000 - 1) < .05 and abs(k - 1000) < 2 and q.min() > .02, f"USB-Ton {k:.0f} Hz, {len(x)/3:.0f} Werte/s, ohne Aussetzer")
s.swap = 100; time.sleep(1); a.clear(); time.sleep(3); s.swap = 0; x = np.array(a.audio[st][::2]); f = np.abs(np.fft.rfft(x * np.hanning(len(x)))) ** 2; k = f.argmax(); w = 60 * len(x) // 24000; near = f[k-w:k+w].sum(); d = 10 * np.log10(near / (f.sum() - near))
check(d > 25, f"vertauschte Pakete stören den Ton nicht: {d:.0f} dB Abstand")
a.cmd(f"display pan set {pid} center=14.15 bandwidth=.2"); time.sleep(1); check(abs(s.f - 14.15e6) < 1 or abs(s.f - 14.073e6) < 125e3, f"Fenster folgt dem Panadapter und behält den Slice (Mitte {s.f/1e6:.3f} MHz)")
a.cmd(f"display pan set {pid} rfgain=-15"); time.sleep(9); check(s.att == 0x81, "Abschwächer -10 dB geschaltet"); db, *_ = look(14.08); check(abs(db + 73) < 1.5, f"Pegel bleibt richtig: {db:.1f} dBm")
h, n = s.hush, s.sent; time.sleep(2); check(abs((s.hush - h) / (s.sent - n) - 1) < .05, f"jedes Paket beantwortet: {s.hush - h} von {s.sent - n}")
c, _ = a.cmd("xmit 1", None); time.sleep(.5); check(c != 0 and s.mox == 0 and s.txiq == 0, "Senden abgelehnt, nichts gesendet")
s.dead = True; time.sleep(11); a.close(); check(any("keine Daten" in l for l in lines), "Ausfall erkannt"); s.dead = False; s.on = False; n = len(s.log); time.sleep(9)
check(len(s.log) > n + 14 and s.on, "nach dem Ausfall wieder verbunden")
p.terminate(); p.wait(); time.sleep(.3); check(s.log[-1][0] == 2 and s.mox == 0, "beim Beenden abgeschaltet")
check(not [l for l in lines if "langsam" in l], "Rechner kommt mit")
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
