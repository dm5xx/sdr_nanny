#!/usr/bin/env python3
"""OpenWebRX als Web-888, gegen einen echten Server im Internet:
    python3 test/owrx.py ./sdr-nanny http://server:8073
Einen öffentlichen Empfänger liefert receiverbook.de. Belegt dort etwa 30 s lang einen Platz."""
import os, subprocess, sys, threading
if len(sys.argv) < 3: sys.exit(__doc__)
BIN, URL = sys.argv[1:3]; sys.argv = sys.argv[:1]
exec(open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "kiwi.py")).read().split("\nst = dict(")[0])
PORT = 8074
p = subprocess.Popen([BIN, "-sim", "-web", "", "-no-browser", "-openwebrx", URL], stderr=subprocess.PIPE, text=True)
lines = []; threading.Thread(target=lambda: [lines.append(l) for l in p.stderr], daemon=True).start()
def field(m, k): return float([t.split("=")[1] for t in m.split() if t.startswith(k + "=")][0])
def rows(w, sec, zoom, start):
    r = []; t0 = time.time()
    while time.time() - t0 < sec:
        q = w.recv()
        if q[:3] == b"W/F" and struct.unpack("<II", q[4:12]) == (start, zoom): r.append(np.frombuffer(q[16:], "u1").astype(float) - 255)
    return np.array(r)
def listen(a, sec):
    fr = []; t0 = time.time()
    while time.time() - t0 < sec:
        q = a.recv()
        if q[:3] == b"SND": fr.append(q)
    return fr
def spectrum(fr):
    x = np.frombuffer(b"".join(f[10:] for f in fr), ">i2").astype(float) / 32768; n = 6000; w = np.hanning(n)
    return x, np.mean([np.abs(np.fft.rfft(x[i:i+n] * w)) for i in range(0, len(x) - n, n // 2)], 0)   # 2 Hz a line
try:
    for _ in range(40):
        try: st = urllib.request.urlopen(f"http://{HOST}:{PORT}/status", timeout=2).read().decode(); break
        except OSError: time.sleep(.25)
    check("status=active" in st, "/status")
    w = WS("/kiwi/1/W/F"); w.send("SET auth t=kiwi p=#"); m = " ".join(w.until("wf_setup", 15)); ce, bw = field(m, "center_freq"), field(m, "bandwidth")
    check(1e5 < ce < 2e9 and 5e4 < bw < 2e7, f"echter Server angemeldet: Mitte {ce/1e6:.3f} MHz, {bw/1e6:.3f} MHz breit")
    for c in ("SERVER DE CLIENT AetherSDR W/F", "SET wf_comp=0", "SET zoom=0 start=0", "SET wf_speed=4"): w.send(c)
    try: r = rows(w, 4, 0, 0)
    except TimeoutError: sys.exit("ABBRUCH: Der Server schickt kein Spektrum (sein Empfänger steht wohl). Anderen Server nehmen.")
    check(len(r) >= 4, f"{len(r)/4:.0f} Wasserfall-Zeilen/s"); b = r.mean(0)
    check(-200 < np.median(b) < -20 and b.max() - np.median(b) > 3, f"Wasserfall: Rauschen {np.median(b):.0f} dB, stärkstes Signal {b.max():.0f} dB")
    edge = 60; i = edge + int(b[edge:-edge].argmax()); f = ce - bw / 2 + (i + .5) * bw / 1024
    a = WS("/kiwi/1/SND"); a.send("SET auth t=kiwi p=#"); a.send("SET compression=0"); m = " ".join(a.until("audio_rate", 15)); check("audio_rate=12000" in m, "Audio angemeldet")
    a.send("SET AR OK in=12000 out=24000"); a.until("sample_rate"); half = bw / 2048 + 300
    a.send(f"SET mod=usb low_cut=100 high_cut=5000 freq={(f - 2500) / 1000:.3f}"); listen(a, 2); fr = listen(a, 5)
    sq = [struct.unpack("<I", q[4:8])[0] for q in fr]; check(sq == list(range(sq[0], sq[0] + len(sq))) and all(len(q) == 1034 for q in fr), "Audio-Rahmen lückenlos")
    check(abs(len(fr) * 512 / 5 / 12000 - 1) < .1, f"{len(fr) * 512 / 5:.0f} Abtastwerte/s"); x, X = spectrum(fr)
    check(x.std() > 1e-4 and np.abs(x).max() <= 1, f"Audio ist da: Effektivwert {x.std():.4f}, Spitze {np.abs(x).max():.2f}")
    # Tuning 500 Hz lower must raise a carrier's tone by 500 Hz. Signals on the air
    # come and go, so a try counts only if the tone is back in place after tuning back.
    def peak(off):
        a.send(f"SET mod=usb low_cut=100 high_cut=5000 freq={(f - off) / 1000:.3f}"); listen(a, 1.5); _, X = spectrum(listen(a, 2.5))
        k = 100 + int(X[100:2450].argmax()); return k * 2, 20 * np.log10(X[k] / np.median(X[100:2450]))
    good = False
    for _ in range(4):
        (k, n1), (j, n2), (l, n3) = peak(2500), peak(3000), peak(2500)
        good = abs(k - l) <= 6 and min(n1, n3) > 20 and k < 4300
        if good: break
        print(f"  --    kein stehender Träger: {k} Hz, danach {l} Hz ({min(n1, n3):.0f} dB über dem Rauschen)")
    if not good: sys.exit("ABBRUCH: Abstimmung nicht prüfbar, anderen Server oder andere Tageszeit nehmen.")
    check(abs(k - 2500) < half, f"stärkster Träger {f/1e6:.4f} MHz als {k} Hz (soll 2500 ± {half:.0f})"); check(abs(j - k - 500) < 12, f"500 Hz tiefer abgestimmt: Ton {j - k:+d} Hz")
    a.s.close(); w.s.close()
finally: p.terminate(); p.wait()
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
