#!/usr/bin/env python3
"""PC-Mikrofon und SDRplay-Betrieb: nachgebauter FTDX10, simulierter RSP, und ein
Client, der Opus und DAX-Audio schickt wie AetherSDR. Braucht ffmpeg mit libopus."""
import os, subprocess, sys, tempfile
src = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "ftdx10.py")).read().split("\nr = Radio()")[0]
exec(src.replace("os.path.dirname(__file__)", repr(os.path.dirname(os.path.abspath(__file__)))))
import numpy as np
tmp = tempfile.mkdtemp(); wav = os.path.join(tmp, "out.raw")

def opus(hz, sec):
    n = np.arange(int(24000 * sec)); x = (16384 * np.sin(2 * np.pi * hz * n / 24000)).astype("<i2")
    ogg = subprocess.run(["ffmpeg", "-v", "error", "-f", "s16le", "-ar", "24000", "-ac", "2", "-i", "-", "-c:a", "libopus", "-b:a", "70k",
                          "-application", "audio", "-frame_duration", "10", "-f", "ogg", "-"], input=np.repeat(x, 2).tobytes(), stdout=subprocess.PIPE).stdout
    out, cur, p = [], b"", 0
    while ogg[p:p+4] == b"OggS":
        k = ogg[p+26]; lace = ogg[p+27:p+27+k]; p += 27 + k
        for l in lace:
            cur += ogg[p:p+l]; p += l
            if l < 255: out.append(cur); cur = b""
    return out[2:]
def vita(sid, pcc, p, typ=3): return struct.pack(">IIIIIII", typ << 28 | 0x08D00000 | (28 + len(p) + 3) // 4, sid, 0x1C2D, 0x534C0000 | pcc, 0, 0, 0) + p
def send(a, pk, dt=.01):
    t = time.time()
    for i, p in enumerate(pk):
        a.u.sendto(p, (HOST, 4991)); time.sleep(max(0, t + (i + 1) * dt - time.time()))
def played(since):
    x = np.fromfile(wav, "<i2")[since:]; x = x[:len(x) // 2 * 2].reshape(-1, 2) / 32768; return x[:, 0]
def size(): return os.path.getsize(wav) // 2
def tone_of(x):
    i = np.nonzero(np.abs(x) > .01)[0]
    if len(i) < 4800: return 0, -99, 0, 0
    y = x[i[0]:i[-1]]; m = y[len(y)//4:len(y)*3//4]; w = np.hanning(len(m)); f = np.abs(np.fft.rfft(m * w)) / w.sum() * 2
    k = f.argmax(); quiet = np.abs(y).reshape(-1)[:len(y)//480*480].reshape(-1, 480).max(1).min()
    return k * 48000 / len(m), 20 * np.log10(np.sqrt(2 * np.mean(m**2))), len(y) / 48000, quiet

r = Radio()
print("1. PC-Mikrofon")
p, lines = start(r, "-ftdx10-tx", "-ftdx10-audio", wav, "-sdrplay", "duo", "-rx888=false")
a = AE(); a.connect(); a.cmd("sub tx all"); a.pan(); pid = a.pan()[0]
sid = a.cmd(f"slice create pan={pid} freq=14.200000 mode=USB")[1]; S = f"slice {sid}"
a.cmd('client program AetherSDR'); mid = int(a.cmd("stream create type=remote_audio_tx")[1], 16); did = int(a.cmd("stream create type=dax_tx")[1], 16); time.sleep(.5)
check(a.obj["transmit"].get("mic_selection") == "PC", "Mikrofonquelle steht auf PC")
pk = [vita(mid, 0x8005, o) for o in opus(1000, 2)]
n = size(); send(a, pk[:50]); time.sleep(.3); check(not np.any(played(n)), "ohne PTT kommt nichts aus der Soundkarte")
n = size(); a.cmd("xmit 1"); time.sleep(.3); send(a, pk); t0 = time.time(); a.cmd("xmit 0")
while r.tx and time.time() - t0 < 2: time.sleep(.005)
tail = time.time() - t0; time.sleep(.5); f, db, dur, quiet = tone_of(played(n))
check(abs(f - 1000) < 3 and abs(db + 18) < .5, f"Mikrofonton {f:.0f} Hz mit {db:.1f} dBFS (Soll 1000 Hz, -18)")
check(1.95 < dur < 2.05 and quiet > .05, f"Ton {dur:.2f} s lang, ohne Lücke")
check(.1 < tail < .5, f"PTT fällt erst nach dem letzten Ton: {tail*1000:.0f} ms")
n = size(); a.cmd("transmit set dax=1"); a.cmd("xmit 1"); time.sleep(.1); a.cmd("xmit 0"); a.cmd("xmit 1"); time.sleep(.5); check(r.tx == 1, "schnelles Loslassen und Wiederdrücken bleibt auf Senden")
x = .25 * np.sin(2 * np.pi * 1500 * np.arange(24000) / 24000); fl = np.repeat(x, 2).astype(">f4").tobytes()
send(a, [vita(did, 0x3E3, fl[i:i+1024], 1) for i in range(0, len(fl), 1024)], 128 / 24000); a.cmd("xmit 0"); time.sleep(.6)
f, db, dur, _ = tone_of(played(n)); check(abs(f - 1500) < 3 and abs(db + 24) < .5, f"DAX float32: {f:.0f} Hz, {db:.1f} dBFS (Soll 1500, -24)")
n = size(); a.cmd("xmit 1"); time.sleep(.2); it = (x * 32768).astype(">i2").tobytes()
send(a, [vita(did, 0x123, it[i:i+256], 1) for i in range(0, len(it), 256)], 128 / 24000); a.cmd("xmit 0"); time.sleep(.6)
f, db, dur, _ = tone_of(played(n)); check(abs(f - 1500) < 3 and abs(db + 24) < .5, f"DAX int16: {f:.0f} Hz, {db:.1f} dBFS")
so = f"stream 0x{did:08X}"
check(a.obj[so].get("tx") == "1" and a.obj["transmit"]["dax"] == "1", "DAX-Sendestream meldet tx=1, sonst tastet AetherSDR nicht")
n = size(); a.cmd("xmit 1"); time.sleep(.2); send(a, pk[:60]); a.cmd("xmit 0"); time.sleep(.5); check(not np.any(played(n)), "bei Digimodes kommt das offene Mikrofon nicht auf den Sender")
a.cmd(f"stream set 0x{did:08X} tx=0"); time.sleep(.1); check(a.obj[so]["tx"] == "0", "Sendestream abwählbar")
n = size(); a.cmd("xmit 1"); time.sleep(.2); send(a, [vita(did, 0x123, it[i:i+256], 1) for i in range(0, 9600, 256)], 128 / 24000); a.cmd("xmit 0"); time.sleep(.5); check(not np.any(played(n)), "abgewählt: stumm")
a.cmd(f"stream set 0x{did:08X} tx=1"); time.sleep(.1); check(a.obj[so]["tx"] == "1", "und wieder wählbar")
print("   WSJT-X-Ablauf mit „Fake It“")
a.cmd(f"slice set {sid} mode=DIGU"); a.cmd(f"slice tune {sid} 14.074000"); time.sleep(.9); bad = 0
for k in range(5):
    r.log.clear(); a.cmd(f"slice tune {sid} 14.073500"); a.cmd("xmit 1"); time.sleep(.5)
    on = r.tx == 1 and r.fa == 14073500 and r.md == "C"
    t0 = time.time(); a.cmd("xmit 0"); a.cmd(f"slice tune {sid} 14.074000")
    while r.tx and time.time() - t0 < 2: a.cmd("xmit 0"); time.sleep(.03)
    gap = time.time() - t0; time.sleep(.9); c = [x for _, x in r.log]
    ok = on and gap < .5 and r.fa == 14074000 and a.obj[S]["RF_frequency"] == "14.074000" and c.index("FA014073500") < c.index("TX1") < c.index("TX0") < c.index("FA014074000")
    if not ok: bad += 1; print("     ", on, round(gap, 2), r.fa, a.obj[S]["RF_frequency"], c)
check(bad == 0, "5 Durchgänge: erst Frequenz, dann Senden, erst Empfang, dann zurück")
a.cmd(f"slice tune {sid} 14.075000"); a.cmd(f"slice tune {sid} 14.074000"); time.sleep(1.2); check(r.fa == 14074000 and a.obj[S]["RF_frequency"] == "14.074000", "schnelles Hin und Zurück endet richtig")
r.fa = 14076000; time.sleep(1); check(a.obj[S]["RF_frequency"] == "14.076000", "VFO-Knopf wirkt weiter")
a.cmd(f"slice set {sid} mode=USB"); a.cmd("transmit set dax=0")
a.cmd("mic input MIC"); time.sleep(.2); check(a.obj["transmit"]["mic_selection"] == "MIC", "Umschalten auf Mikrofon am Gerät")
n = size(); a.cmd("xmit 1"); time.sleep(.2); send(a, pk[:50] + [b"kaputt", vita(mid, 0x8005, b"\xff\xff\xff")]); a.cmd("xmit 0"); time.sleep(.4)
check(not np.any(played(n)), "dann bleibt das PC-Mikrofon stumm"); check(r.tx == 0, "wieder auf Empfang")

print("2. SDRplay als Empfänger")
def look(mhz, span=.1):
    a.cmd(f"display pan set {pid} center={mhz} bandwidth={span} min_dbm=-140 max_dbm=-40 average=0"); time.sleep(.6); a.clear(); time.sleep(.8)
    fr = [f for t, f in a.frames[int(pid, 16)]]
    if not fr: return -999, 0, 0
    f = np.array(fr[-1]); k = f.argmin(); return -40 - f[k] * 100 / 599, mhz + ((k + .5) / len(f) - .5) * span, len(fr)
for hz, want in ((14.074, -73), (7.074, -75), (28.074, -95), (3.573, -80), (1.84, -90)):
    a.cmd(f"slice tune {sid} {hz:.6f}"); time.sleep(.3); r_ok = abs(r.fa - hz * 1e6) < 2
    db, at, n = look(hz + .01); check(abs(db - want) < 1.5 and abs(at - hz) < .0003 and n > 15 and r_ok, f"{hz} MHz: {db:.1f} dBm bei {at:.4f}, {n} Bilder, Gerät folgt")
db, at, n = look(5.0, 5.0); check(abs(db + 73) < 2 or abs(db + 75) < 2, f"5 MHz breites Panorama: stärkstes Signal {db:.1f} dBm bei {at:.3f} MHz")
a.cmd(f"slice set {sid} mode=USB"); a.cmd(f"slice tune {sid} 21.073000"); st = int(a.cmd("stream create type=remote_audio_rx compression=none")[1], 16); time.sleep(1); a.clear(); time.sleep(2)
x = np.array(a.audio[st][::2]); w = np.hanning(len(x)); f = np.abs(np.fft.rfft(x * w)); k = f.argmax() * 24000 / len(x)
check(abs(len(x) / 48000 - 1) < .05 and abs(k - 1000) < 3, f"Audio nach Bandwechsel: {len(x)/2:.0f} Werte/s, Ton {k:.0f} Hz")
check(not a.gaps, "keine Lücken in den Datenströmen"); check(not [l for l in lines if "langsam" in l], "Rechner kommt mit")
a.close(); p.terminate(); p.wait()
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
