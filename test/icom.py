#!/usr/bin/env python3
"""Icom-Test: ein nachgebauter IC-7300 (CI-V) an einer Pseudo-Schnittstelle, sdr-nanny -sim davor,
und ein Client, der sich wie AetherSDR verhält."""
import os, pty, subprocess, sys, tempfile, threading, time, tty
BIN = sys.argv[1] if len(sys.argv) > 1 else "./sdr-nanny"
sys.argv = sys.argv[:1]
exec(open(os.path.join(os.path.dirname(__file__), "client.py")).read().split("\ndef tone")[0])

def bcd(v): return bytes([v // 100, v // 10 % 10 << 4 | v % 10])
class Radio:
    def __init__(s):
        s.m, sl = pty.openpty(); tty.setraw(s.m); s.name = os.ttyname(sl); s.sl = sl
        s.hz, s.md, s.data, s.tx, s.pwr, s.keyed = 7100000, 0, 0, 0, 128, 0
        s.menu = {78: 0, 79: 1, 66: 3, 67: 3, 29: 1}
        threading.Thread(target=s.run, daemon=True).start()
    def run(s):
        buf = b""
        while True:
            try: buf += os.read(s.m, 256)
            except OSError: return
            while b"\xfd" in buf:
                f, buf = buf.split(b"\xfd", 1)
                if f[:4] != b"\xfe\xfe\x94\xe0": continue
                a = s.answer(f[4:])
                os.write(s.m, f + b"\xfd" + b"\xfe\xfe\xe0\x94" + a + b"\xfd")  # Echo und Antwort
    def answer(s, c):
        ok = b"\xfb"
        if c == b"\x03": return c + bytes(int(("%010d" % s.hz)[i:i+2], 16) for i in (8, 6, 4, 2, 0))
        if c == b"\x04": return c + bytes([s.md, 1])
        if c == b"\x0f": return c + b"\0"
        if c == b"\x14\x0a": return c + bcd(s.pwr)
        if c == b"\x1a\x06": return c + bytes([s.data, 1])
        if c == b"\x1c\0": return c + bytes([s.tx])
        if c[:2] == b"\x1a\x05" and len(c) == 4: return c + bytes([s.menu[int(c[2:].hex())]])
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
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
