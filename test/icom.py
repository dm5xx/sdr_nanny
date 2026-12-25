#!/usr/bin/env python3
"""Icom-Test: ein nachgebauter IC-7300 (CI-V) an einer Pseudo-Schnittstelle, sdr-nanny -sim davor,
und ein Client, der sich wie AetherSDR verhält."""
import os, pty, subprocess, sys, tempfile, threading, time, tty
BIN = sys.argv[1] if len(sys.argv) > 1 else "./sdr-nanny"
sys.argv = sys.argv[:1]
exec(open(os.path.join(os.path.dirname(__file__), "client.py")).read().split("\ndef tone")[0])

def fr(hz): return bytes(int(("%010d" % hz)[i:i+2], 16) for i in (8, 6, 4, 2, 0))
def bcd(v): return bytes([v // 100, v // 10 % 10 << 4 | v % 10])
class Radio:
    def __init__(s):
        s.m, sl = pty.openpty(); tty.setraw(s.m); s.name = os.ttyname(sl); s.sl = sl
        s.hz, s.md, s.data, s.tx, s.pwr, s.keyed = 7100000, 0, 0, 0, 128, 0
        s.menu = {78: 0, 79: 1, 66: 3, 67: 3, 29: 1, 59: 0, 60: 128}
        s.on, s.out, s.span, s.lock = 0, 0, 25000, threading.Lock()
        threading.Thread(target=s.run, daemon=True).start(); threading.Thread(target=s.scope, daemon=True).start()
    def scope(s):  # 475 Punkte in elf Teilen, ein Träger 10 kHz über der Mitte
        while True:
            time.sleep(.05)
            if not (s.on and s.out): continue
            pts = [20] * 475; pts[min(int(475 * (.5 + 10000 / (2 * s.span))), 474)] = 140; pts = bytes(pts)
            l = [b"\0\x01\x11\0" + fr(s.hz) + fr(s.span) + b"\0"]
            l += [bytes([0, int(str(n), 16), 0x11]) + pts[(n-2)*50:(n-1)*50] for n in range(2, 12)]
            for d in l:
                with s.lock: os.write(s.m, b"\xfe\xfe\xe0\x94\x27\0" + d + b"\xfd")
    def run(s):
        buf = b""
        while True:
            try: buf += os.read(s.m, 256)
            except OSError: return
            while b"\xfd" in buf:
                f, buf = buf.split(b"\xfd", 1)
                if f[:4] != b"\xfe\xfe\x94\xe0": continue
                a = s.answer(f[4:])
                with s.lock: os.write(s.m, f + b"\xfd" + b"\xfe\xfe\xe0\x94" + a + b"\xfd")  # Echo und Antwort
    def answer(s, c):
        ok = b"\xfb"
        if c == b"\x03": return c + bytes(int(("%010d" % s.hz)[i:i+2], 16) for i in (8, 6, 4, 2, 0))
        if c == b"\x04": return c + bytes([s.md, 1])
        if c == b"\x0f": return c + b"\0"
        if c == b"\x14\x0a": return c + bcd(s.pwr)
        if c == b"\x1a\x06": return c + bytes([s.data, 1])
        if c == b"\x1c\0": return c + bytes([s.tx])
        if c[:2] == b"\x1a\x05" and len(c) == 4: return c + bytes([s.menu[int(c[2:].hex())]])
        if c == b"\x14\x09": return c + bcd(128)
        if c == b"\x15\x02": return c + bcd(120)
        if c == b"\x27\x10": return c + bytes([s.on])
        if c[:2] == b"\x27\x10": s.on = c[2]; return ok
        if c[:2] == b"\x27\x11": s.out = c[2]; return ok
        if c[:2] == b"\x27\x15": s.span = int(c[:2:-1].hex()); return ok
        if c[0] == 5: s.hz = int(c[:0:-1].hex()); return ok
        if c[0] == 6: s.md = c[1]; return ok
        if c[:2] == b"\x14\x0a": s.pwr = int(c[2:].hex()); return ok
        if c[:2] == b"\x1a\x06": s.data = c[2]; return ok
        if c[:2] == b"\x1c\0": s.tx = c[2]; s.keyed += s.tx; return ok
        return b"\xfa"

def start(r, *extra):
    p = subprocess.Popen([BIN, "-sim", "-web", "", "-no-browser", "-ic7300", r.name, *extra], stderr=subprocess.PIPE, text=True)
    threading.Thread(target=lambda: [None for _ in p.stderr], daemon=True).start()
    time.sleep(2.5); return p
def until(f, t=3):
    end = time.time() + t
    while time.time() < end and not f(): time.sleep(.02)
    return bool(f())
def lock(c): return c.obj["interlock"].get("state")

r = Radio()
print("1. Senden nicht freigegeben")
p = start(r); a = AE(); a.connect(); pid = a.pan()[0]
sid = a.cmd(f"slice create pan={pid} freq=14.200000 mode=USB")[1]; S = f"slice {sid}"; time.sleep(.8)
check(a.obj[S]["RF_frequency"] == "7.100000" and a.obj[S]["mode"] == "LSB", "neuer Slice übernimmt Frequenz und Betriebsart des Geräts")
a.cmd(f"slice tune {sid} 14.074000"); a.cmd(f"slice set {sid} mode=DIGU")
check(until(lambda: (r.hz, r.md, r.data) == (14074000, 1, 1)), f"Gerät folgt dem Slice: {r.hz} Hz, Mode {r.md}, DATA {r.data}")
r.hz, r.md, r.data = 3573000, 0, 0
check(until(lambda: a.obj[S]["RF_frequency"] == "3.573000" and a.obj[S]["mode"] == "LSB"), "Slice folgt dem VFO-Knopf")
c, _ = a.cmd("xmit 1", None); time.sleep(.5)
check(c != 0 and r.keyed == 0 and lock(a) == "NOT_READY", "xmit 1 wird abgelehnt, das Gerät nie getastet")
a.close(); p.terminate(); p.wait()

print("2. Senden freigegeben, Grenze 5 s")
key = tempfile.mktemp(); r.keyed = 0
p = start(r, "-ic7300-tx", "-ic7300-tx-limit", "5", "-ic7300-cw", key)
a = AE(); a.connect(); a.cmd("sub tx all"); pid = a.pan()[0]
sid = a.cmd(f"slice create pan={pid} freq=14.200000 mode=USB")[1]; S = f"slice {sid}"; time.sleep(.8)
check("model=FLEX-6700," in a.info and a.obj[S].get("txant") == "IC7300" and lock(a) == "READY", "Sender mit TX-Antenne IC7300, Interlock READY")
a.cmd("transmit set rfpower=40"); check(until(lambda: r.pwr == 102), f"Leistung 40 % -> {r.pwr}/255")
a.cmd("xmit 1"); check(until(lambda: r.tx == 1 and lock(a) == "TRANSMITTING"), "xmit 1 tastet das Gerät")
hz = r.hz; a.cmd(f"slice tune {sid} 14.300000"); time.sleep(.6); check(r.hz == hz, "während des Sendens nicht verstimmt")
a.cmd("xmit 0"); check(until(lambda: r.tx == 0 and lock(a) == "READY"), "xmit 0 schaltet auf Empfang")
check(until(lambda: r.hz == 14300000), "Frequenz danach nachgeholt")
a.cmd("xmit 1"); t0 = time.time(); until(lambda: r.tx == 1)
while r.tx and time.time() - t0 < 9: a.cmd("ping"); time.sleep(.2)
check(4.5 < time.time() - t0 < 6.5, f"Sendezeitbegrenzung greift nach {time.time()-t0:.1f} s")
a.cmd(f"slice set {sid} mode=CW"); until(lambda: r.md == 3); time.sleep(.4)
c, _ = a.cmd('cwx send "TEST" 1', None); n = r.keyed
check(c == 0 and until(lambda: r.keyed > n - 1 and r.tx == 1), "CW-Text tastet das Gerät")
check(until(lambda: r.tx == 0, 8), "nach dem CW-Text Empfang")
e = [l.split() for l in open(key)]; downs = sum(x[1] == "true" for x in e)
check(downs == 6 and e[-1][1] == "false", f"TEST hat 6 Zeichenelemente: {downs}, Taste am Ende offen")
a.cmd("xmit 1"); until(lambda: r.tx == 1)
a.t.shutdown(socket.SHUT_RDWR); a.close(); check(until(lambda: r.tx == 0), "Verbindung weg -> Empfang")
b = AE(); b.connect(); pid = b.pan()[0]; b.cmd(f"slice create pan={pid} freq=7.1 mode=LSB"); time.sleep(.6)
b.cmd("xmit 1"); check(until(lambda: r.tx == 1), "getastet vor Programmende")
p.terminate(); p.wait(); check(until(lambda: r.tx == 0), "Programmende -> Empfang")
print("3. Empfang mit dem Icom selbst")
import array, math
wav = tempfile.mktemp()  # eine Sekunde 1 kHz, stereo 48 kHz
with open(wav, "wb") as f: f.write(array.array("h", [int(6000 * math.sin(2 * math.pi * 1000 * (i // 2) / 48000)) for i in range(96000)]).tobytes())
r.hz, r.md, r.data = 7100000, 0, 0
p = start(r, "-ic7300-rx", wav, "-ic7300-rate", "115200", "-ic7300-tx", "-rx888=false")
a = AE(); a.connect(); a.cmd("sub tx all"); a.cmd("stream create type=remote_audio_rx compression=none"); pan = a.pan()
sid = a.cmd(f"slice create pan={pan[0]} freq=14.200000 mode=USB")[1]; S = f"slice {sid}"; time.sleep(.5)
check(a.obj[S].get("rxant") == "IC7300" and a.obj[S]["RF_frequency"] == "7.100000", "der Icom allein genügt; Slice steht auf seinem Knopf")
a.cmd(f"display pan set {pan[0]} center=7.1 bandwidth=0.2")
check(until(lambda: r.span == 100000), f"Spanne am Gerät folgt dem Panadapter: ±{r.span} Hz")
time.sleep(1); a.clear(); time.sleep(1.5)
row = a.rows[int(pan[1], 16)][-1]; k = max(range(len(row[3])), key=row[3].__getitem__); hz = row[1] + (k + .5) * row[2]
check(abs(hz - 7.11e6) < 500, f"Wasserfall: Träger auf {hz/1e6:.4f} MHz")
x = [v for t in a.audio.values() for v in t][::2]; n = len(x); m = max(map(abs, x[n//2:]))
z = sum(1 for i in range(n//2, n) if x[i-1] < 0 <= x[i]) / (n - n//2) * 24000
check(m > .05 and abs(z - 1000) < 15, f"Ton vom Gerät: {z:.0f} Hz, Spitze {m:.2f}")
check(abs(n / 24000 - 1.5) < .2, f"Audio lückenlos: {n/24000:.2f} s in 1,5 s")
check(any(abs(v + 73) < 1 for v in a.mv.values()), "S-Meter vom Gerät: S9")
a.cmd(f"slice tune {sid} 14.074000"); check(until(lambda: r.hz == 14074000), "Gerät folgt dem Slice")
a.cmd("xmit 1"); check(until(lambda: r.tx == 1), "Senden, während Spektrumdaten laufen")
time.sleep(.4); a.clear(); time.sleep(.6); q = max(map(abs, [v for t in a.audio.values() for v in t] or [9]))
check(q < .001, f"beim Senden stumm: {q:.4f}")
t0 = time.time(); a.cmd("xmit 0"); check(until(lambda: r.tx == 0) and time.time() - t0 < .7, f"Empfang nach {time.time()-t0:.2f} s")
a.close(); p.terminate(); p.wait(); check(r.tx == 0 and until(lambda: not r.out and not r.on), "am Ende Empfang und Spektrumausgabe aus")
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
