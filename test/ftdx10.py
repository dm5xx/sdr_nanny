#!/usr/bin/env python3
"""Sende- und CAT-Test: ein nachgebauter FTDX10 an einer Pseudo-Schnittstelle,
rx888flex -sim davor, und ein Client, der sich wie AetherSDR verhält."""
import os, pty, subprocess, sys, threading, time, tty
BIN = sys.argv[1] if len(sys.argv) > 1 else "./sdr-nanny"
sys.argv = sys.argv[:1]
exec(open(os.path.join(os.path.dirname(__file__), "client.py")).read().split("\ndef tone")[0])

class Radio:
    """Antwortet auf FA, MD0, TX, ID wie das Gerät und merkt sich jeden Befehl."""
    def __init__(s):
        s.m, sl = pty.openpty(); tty.setraw(s.m); s.name = os.ttyname(sl); s.sl = sl
        s.fa, s.md, s.tx, s.log, s.pc, s.ex = 7100000, "1", 0, [], 50, {"010113": "1", "010114": "1", "020116": "3", "030116": "05"}
        s.ctl = {"MG": "040", "PR0": "1", "PL": "050", "ML0": "000", "ML1": "020"}
        threading.Thread(target=s.run, daemon=True).start()
    def run(s):
        buf = b""
        while True:
            try: buf += os.read(s.m, 256)
            except OSError: return
            while b";" in buf:
                c, buf = buf.split(b";", 1); c = c.decode(); out = None
                if c not in ("FA", "MD0", "TX", "PC", "RM4", "RM5", "RM6", "ST", "FT", "IF") and c not in s.ctl: s.log.append((time.time(), c))
                if c == "FA": out = "FA%09d" % s.fa
                elif c == "MD0": out = "MD0" + s.md
                elif c in ("ST", "FT"): out = c + "0"
                elif c == "IF": out = "IF001%09d+000000%s00000" % (s.fa, s.md)
                elif c == "TX": out = "TX%d" % s.tx
                elif c == "PC": out = "PC%03d" % s.pc
                elif c.startswith("PC"): s.pc = int(c[2:])
                elif c.startswith("EX") and len(c) == 8: out = c + s.ex[c[2:]] if c[2:] in s.ex else "?"
                elif c in ("RM4", "RM5", "RM6"): out = c + {"RM4": "000000", "RM5": "147000", "RM6": "052000"}[c]
                elif c in s.ctl: out = c + s.ctl[c]
                elif c == "ID": out = "ID0761"
                elif c.startswith("FA"): s.fa = int(c[2:])
                elif c.startswith("MD0"): s.md = c[3]
                elif c in ("TX0", "TX1"): s.tx = int(c[2])
                if out: os.write(s.m, (out + ";").encode())
    def sent(s, c): return [x for _, x in s.log].count(c)

def start(r, *extra):
    p = subprocess.Popen([BIN, "-sim", "-web", "", "-ftdx10", r.name, *extra], stderr=subprocess.PIPE, text=True)
    lines = []
    threading.Thread(target=lambda: [lines.append(l) for l in p.stderr], daemon=True).start()
    time.sleep(2.5); return p, lines
def lock(c): return c.obj["interlock"].get("state")

r = Radio()
print("1. Senden nicht freigegeben")
p, _ = start(r)
a = AE(); a.connect(); pid = a.pan()[0]
sid = a.cmd(f"slice create pan={pid} freq=14.200000 mode=USB")[1]; S = f"slice {sid}"; time.sleep(.8)
check("FLEX-6700R" in a.info and "num_tx=0" in a.info, "meldet sich als reiner Empfänger")
check(a.obj[S]["RF_frequency"] == "7.100000" and a.obj[S]["mode"] == "LSB", "neuer Slice übernimmt Frequenz und Betriebsart des Geräts")
check(r.sent("FA014200000") == 0, "das Gerät wird beim Anlegen nicht verstellt")
a.cmd(f"slice tune {sid} 14.250000"); a.cmd(f"slice set {sid} mode=USB"); time.sleep(.8)
check(r.fa == 14250000 and r.md == "2", f"Gerät folgt dem Slice: {r.fa} Hz, Mode {r.md}")
r.fa, r.md = 3573000, "C"; time.sleep(1.2)
check(a.obj[S]["RF_frequency"] == "3.573000" and a.obj[S]["mode"] == "DIGU", f"Slice folgt dem VFO-Knopf: {a.obj[S]['RF_frequency']} {a.obj[S]['mode']}")
check(r.fa == 3573000, "kein Hin- und Herschalten danach")
c, _ = a.cmd("xmit 1", None); time.sleep(.6)
check(c != 0 and r.tx == 0 and r.sent("TX1") == 0, "xmit 1 wird abgelehnt, kein TX1 am Gerät")
check(lock(a) == "NOT_READY", "Interlock NOT_READY")
a.close(); p.terminate(); p.wait()

print("2. Senden freigegeben, Grenze 5 s")
r.log.clear()
p, lines = start(r, "-ftdx10-tx", "-ftdx10-tx-limit", "5")
a = AE(); a.connect(); a.cmd("sub tx all"); pid = a.pan()[0]
sid = a.cmd(f"slice create pan={pid} freq=14.200000 mode=USB")[1]; S = f"slice {sid}"; time.sleep(.8)
check("model=FLEX-6700," in a.info and "num_tx=1" in a.info, "meldet sich als Sender")
check(a.obj[S]["tx"] == "1" and lock(a) == "READY", "Sende-Slice gesetzt, Interlock READY")
a.cmd("xmit 1"); time.sleep(.7)
check(r.tx == 1 and lock(a) == "TRANSMITTING", "xmit 1 tastet das Gerät, Interlock TRANSMITTING")
a.cmd(f"slice tune {sid} 14.300000"); time.sleep(.7)
check(r.fa != 14300000, "während des Sendens wird das Gerät nicht verstimmt")
a.cmd("xmit 0"); time.sleep(.7)
check(r.tx == 0 and lock(a) == "READY", "xmit 0 schaltet auf Empfang")
c, _ = a.cmd("transmit tune 1", None); time.sleep(.5); check(c != 0 and r.tx == 0, "Abstimmträger bleibt gesperrt")
a.cmd("xmit 1"); t0 = time.time(); time.sleep(.7); check(r.tx == 1, "erneut getastet")
while r.tx and time.time() - t0 < 9: a.cmd("ping"); time.sleep(.3)
check(r.tx == 0 and 4.5 < time.time() - t0 < 6.5, f"Sendezeitbegrenzung greift nach {time.time()-t0:.1f} s")
time.sleep(.5); check(lock(a) == "READY", "Interlock danach READY")
a.cmd("xmit 1"); time.sleep(.7); check(r.tx == 1, "getastet vor Verbindungsabbruch")
a.t.shutdown(socket.SHUT_RDWR); a.close(); time.sleep(1); check(r.tx == 0, "Verbindung weg -> Empfang")
b = AE(); b.connect(); pid = b.pan()[0]; b.cmd(f"slice create pan={pid} freq=7.1 mode=LSB"); time.sleep(.6)
b.cmd("xmit 1"); t0 = time.time(); time.sleep(.7); check(r.tx == 1, "getastet, dann verstummt der Client (Verbindung bleibt offen)")
while r.tx and time.time() - t0 < 9: time.sleep(.1)
check(r.tx == 0 and time.time() - t0 < 6, f"verstummter Client -> Empfang nach {time.time()-t0:.1f} s"); b.t.shutdown(socket.SHUT_RDWR); b.close(); time.sleep(.5)
b = AE(); b.connect(); pid = b.pan()[0]; b.cmd(f"slice create pan={pid} freq=7.1 mode=LSB"); time.sleep(.6)
b.cmd("xmit 1"); time.sleep(.7); check(r.tx == 1, "getastet vor Programmende")
p.terminate(); p.wait(); time.sleep(.3); check(r.tx == 0, "Programmende -> Empfang")
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
