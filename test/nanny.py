#!/usr/bin/env python3
"""Alles hinter einem Flex: RX888 und SDRplay als Antennen gemischt, FTDX10 als
Sender, CW als Text und von der Taste."""
import os, sys, tempfile
src = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "ftdx10.py")).read().split("\nr = Radio()")[0]
exec(src.replace("os.path.dirname(__file__)", repr(os.path.dirname(os.path.abspath(__file__)))))
import numpy as np
keyf = os.path.join(tempfile.mkdtemp(), "key")
def edges():
    return [(int(a) / 1e6, b == "true") for a, b in (l.split() for l in open(keyf))]
def marks(e):  # zusammengefasste Tastungen (Beginn, Dauer)
    o, t = [], None
    for a, d in e:
        if d and t is None: t = a
        elif not d and t is not None: o.append((t, a - t)); t = None
    return o

r = Radio(); r.fa, r.md = 7030000, "3"; r.ex["010113"] = "0"
print("1. Ein Radio, zwei Empfänger")
p, lines = start(r, "-ftdx10-tx", "-ftdx10-cw", keyf, "-ftdx10-audio", os.path.join(os.path.dirname(keyf), "a"), "-sdrplay", "duo", "-ftdx10-tx-limit", "20")
a = AE(); a.connect(); a.cmd("sub tx all"); time.sleep(.3)
check(any("SSB MOD SOURCE" in l for l in lines), "falsche Menüeinstellung am Gerät wird gemeldet")
P1 = a.pan()[0]; P2 = a.pan()[0]; o1, o2 = f"display pan {P1}", f"display pan {P2}"
check(a.obj[o1]["ant_list"] == "RX888,FTDX10" and a.obj[o1]["rxant"] == "RX888", "Antennenliste: " + a.obj[o1]["ant_list"])
s1 = a.cmd(f"slice create pan={P1} freq=7.03 mode=CW")[1]; s2 = a.cmd(f"slice create pan={P2} freq=14.073 mode=USB")[1]; S1, S2 = f"slice {s1}", f"slice {s2}"; time.sleep(.5)
check(a.obj[S1]["tx"] == "1" and a.obj[S1]["txant"] == "FTDX10" and a.obj[S1]["tx_ant_list"] == "FTDX10", "Slice A sendet über den FTDX10")
a.cmd(f"slice set {s2} rxant=FTDX10"); time.sleep(.6)
check(a.obj[S2]["rxant"] == "FTDX10" and a.obj[o2]["rxant"] == "FTDX10" and a.obj[S1]["rxant"] == "RX888", "Slice B hört über das SDRplay, Slice A weiter über den RX888")
check(r.fa == 7030000, "das verstellt den Sender nicht")
def look(pan, mhz):
    a.cmd(f"display pan set {pan} center={mhz + .01} bandwidth=.1 min_dbm=-140 max_dbm=-40 average=0"); time.sleep(.8); a.clear(); time.sleep(.8)
    f = np.array(a.frames[int(pan, 16)][-1][1]); k = f.argmin(); return -40 - f[k] * 100 / 599, mhz + .01 + ((k + .5) / len(f) - .5) * .1
for pan, mhz, want in ((P1, 7.074, -75), (P2, 14.074, -73)):
    db, at = look(pan, mhz); check(abs(db - want) < 1.5 and abs(at - mhz) < .0003, f"Panadapter über {a.obj['display pan ' + pan]['rxant']}: {db:.1f} dBm bei {at:.4f} MHz")
a.cmd(f"slice tune {s1} 7.150000"); a.cmd(f"slice set {s1} mode=USB"); a.cmd(f"slice tune {s1} 7.149200"); a.cmd(f"slice set {s2} audio_pan=100"); a.cmd(f"slice set {s1} audio_pan=0")
st = int(a.cmd("stream create type=remote_audio_rx compression=none")[1], 16); time.sleep(1); a.clear(); time.sleep(3)
x = np.array(a.audio[st]).reshape(-1, 2); w = np.hanning(len(x)); f = np.abs(np.fft.rfft(x * w[:, None], axis=0)); k = f.argmax(0) * 24000 / len(x)
check(abs(k[0] - 819.5) < 3 and abs(k[1] - 1000) < 3, f"beide gemischt: links {k[0]:.0f} Hz (RX888), rechts {k[1]:.0f} Hz (SDRplay)")
e = np.abs(x[:len(x)//240*240]).reshape(-1, 240, 2).max(1); check(abs(len(x) / 72000 - 1) < .05 and (e > .02).all(), f"{len(x)/3:.0f} Werte/s, ohne Aussetzer")
check(a.obj["transmit"]["rfpower"] == "50", "Sendeleistung vom Gerät gelesen"); a.cmd("transmit set rfpower=20"); time.sleep(.6); check(r.pc == 20 and a.obj["transmit"]["rfpower"] == "20", "Sendeleistung aus AetherSDR gestellt")

print("2. CW als Text")
c, _ = a.cmd('cwx send "A" 1', None); check(c != 0 and r.tx == 0, "in USB abgelehnt")
a.cmd(f"slice set {s1} mode=CW"); a.cmd(f"slice tune {s1} 7.030000"); a.cmd("cwx wpm 24"); a.cmd("cwx delay 300"); time.sleep(.8)
n = len(edges()); c, b = a.cmd('cwx send "PARIS\x7fTEST" 5'); check(b == "0,5" or b.endswith(",5"), f"Antwort {b}"); base = int(b.split(",")[0])
t0 = time.time(); tx = None; last = 0
while time.time() - t0 < 9:
    if r.tx and tx is None: tx = time.time()
    if a.obj["cwx"].get("sent") == str(base + 9): break
    time.sleep(.005)
check(a.obj["cwx"].get("sent") == str(base + 9), "Fortschritt bis zum letzten Zeichen gemeldet"); m = marks(edges()[n:])
code = ".--. .- .-. .. ... / - . ... -".split(); dit = .05; want, t = [], 0
for q in code:
    if q == "/": t += 4 * dit; continue
    for ch in q: d = dit * (3 if ch == "-" else 1); want.append((t, d)); t += d + dit
    t += 2 * dit
err = max((max(abs(m[i][0] - m[0][0] - want[i][0]), abs(m[i][1] - want[i][1])) for i in range(min(len(m), len(want)))), default=9)
check(len(m) == len(want) and err < .008, f"PARIS TEST mit 24 WpM: {len(m)} Elemente, größte Abweichung {err*1000:.1f} ms"); check(tx and m[0][0] >= tx - .02, "erster Punkt erst, wenn der Sender läuft")
time.sleep(1); check(r.tx == 0, "danach von selbst auf Empfang")
n = len(edges()); a.cmd('cwx send "OOOOOOOO" 6'); time.sleep(1.2); a.cmd("cwx clear"); time.sleep(.05); k = len(edges()); time.sleep(1); check(len(edges()) == k and not edges()[-1][1], "Abbruch wirkt sofort, Taste oben"); check(r.tx == 0, "auf Empfang")

print("3. CW von der Taste (netcw, jede Flanke vierfach)")
nid = int(a.cmd("stream create netcw")[1], 16); idx = [0]; org = time.time(); import random; random.seed(1)
def pk(txt): b = txt.encode(); b += b"\0" * (-len(b) % 4); return struct.pack(">IIIIIII", 0x38D00000 | (28 + len(b)) // 4, nid, 0x1C2D, 0x534C03E3, 0, 0, 0) + b
def edge(down, at):
    idx[0] += 1; txt = f"cw key {int(down)} time=0x{int((at - org) * 1000) & 0xffff:04X} index={idx[0]} client_handle=0x{a.h:08X}"
    time.sleep(random.random() * .025)  # Netzschwankung
    for _ in range(4): a.u.sendto(pk(txt), (HOST, 4991))
    a.cmd(txt)
n = len(edges()); t = time.time() + .1; org = t; sched = []
for d in (.05, .15, .05, .15, .05, .05, .15): sched += [(t, 1), (t + d, 0)]; t += d + .05
for at, d in sched: time.sleep(max(0, at - time.time())); edge(d, at)
time.sleep(.5); m = marks(edges()[n:]); w = [round(d, 3) for _, d in m]
gap = [m[i+1][0] - m[i][0] - m[i][1] for i in range(len(m) - 1)]
check(len(m) == 7 and all(abs(x - y) < .008 for x, y in zip(w, (.05, .15, .05, .15, .05, .05, .15))) and all(abs(g - .05) < .008 for g in gap), f"Rhythmus trotz Netzschwankung erhalten: {w}")
time.sleep(.6); check(r.tx == 0, "nach der Pause auf Empfang")
a.cmd("xmit 1"); time.sleep(.3); a.cmd('cwx send "E" 9'); time.sleep(1.2); check(r.tx == 1, "von Hand auf Senden: bleibt auch nach dem Text"); a.cmd("xmit 0"); time.sleep(.4); check(r.tx == 0, "bis xmit 0")
idx[0] += 1; a.cmd(f"cw key 1 time=0x0000 index={idx[0]} client_handle=0x0"); time.sleep(.6); check(edges()[-1][1] and r.tx, "Taste gedrückt …"); a.t.shutdown(socket.SHUT_RDWR); a.close(); time.sleep(.6)
check(not edges()[-1][1] and r.tx == 0, "… Verbindung weg: Taste oben, Empfang")
p.terminate(); p.wait()
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
