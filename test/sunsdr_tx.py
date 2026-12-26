#!/usr/bin/env python3
"""SunSDR2 PRO, Senden: das nachgebaute Gerät aus sunsdr.py, SDR-Nanny mit
sunsdr-tx und ein Client, der sich wie AetherSDR verhält. Es ist kein echtes Gerät beteiligt."""
import os, sys
src = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "sunsdr.py")).read().split("\n# sunsdr_tx.py uses")[0]
exec(src.replace("os.path.abspath(__file__)", repr(os.path.abspath(__file__))))
TXRATE = 39062.5

def start(*extra):
    p = subprocess.Popen([BIN, "-ip", HOST, "-web", "", "-rx888=false", "-sunsdr", ME, *extra], stderr=subprocess.PIPE, text=True)
    lines = []; threading.Thread(target=lambda: [lines.append(l) for l in p.stderr], daemon=True).start()
    def there():
        try: socket.create_connection((HOST, 4992)).close(); return True
        except OSError: return False
    wait(lambda: any("verbunden" in l for l in lines) and there(), 15); return p, lines
def wait(f, sec=5):
    t = time.time()
    while not f():
        if time.time() - t > sec: return False
        time.sleep(.005)
    return True
def client(hz=14.2, mode="USB"):
    a = AE(); a.connect(); a.cmd("sub tx all"); a.pid = pid = a.pan()[0]; a.cmd(f"display pan set {pid} center={hz} bandwidth=.04 min_dbm=-150 max_dbm=-50 average=0")
    a.sid = a.cmd(f"slice create pan={pid} freq={hz:.6f} mode={mode}")[1]
    a.did = int(a.cmd("stream create type=dax_tx")[1], 16); a.cmd("transmit set dax=1"); time.sleep(.6); return a
OWN = (0, 0, 0, 0)
def pan(a):
    """strongest pixel of the last frame while keyed, relative to the carrier; the tone must have been on until now"""
    global OWN
    fr = a.frames[int(a.pid, 16)]
    if fr: f = np.array(fr[-1][1]); k = f.argmin(); OWN = (len(fr), ((k + .5) / len(f) - .5) * 40000, -50 - f[k] * 100 / 599, -50 - np.median(f) * 100 / 599)
def again(a, n):
    """The radio's only receiver was gone, so the client was dropped like by a radio switched off: wait and connect anew."""
    a.close(); ok = wait(lambda: s.on and sum("verbunden (" in l for l in lines) > n, 20); time.sleep(1); return ok and client()
def links(): return sum("verbunden (" in l for l in lines)
def lock(a): return a.obj["interlock"].get("state")
def ops(since): return [(o, p) for o, p in s.log[since:]]
def key(a): a.cmd("xmit 1"); return wait(lambda: s.keyed, 2)
def unkey(a): a.cmd("xmit 0"); return wait(lambda: not s.keyed, 2)
def vita(sid, pcc, p, typ=1): return struct.pack(">IIIIIII", typ << 28 | 0x08D00000 | (28 + len(p) + 3) // 4, sid, 0x1C2D, 0x534C0000 | pcc, 0, 0, 0) + p
def dax(a, hz, sec, amp=.5):
    """float32 stereo at 24 kHz, 128 samples a packet, in real time"""
    x = amp * np.sin(2 * np.pi * hz * np.arange(int(24000 * sec)) / 24000); fl = np.repeat(x, 2).astype(">f4").tobytes(); t = time.time()
    for i in range(0, len(fl), 1024):
        a.u.sendto(vita(a.did, 0x3E3, fl[i:i+1024]), (HOST, 4991)); time.sleep(max(0, t + (i / 1024 + 1) * 128 / 24000 - time.time()))
def samples(pk):
    """24 bits, little endian, Q before I"""
    b = np.frombuffer(b"".join(x[2][10:] for x in pk), np.uint8).reshape(-1, 2, 3).astype(np.int32)
    v = ((b[..., 0] | b[..., 1] << 8 | b[..., 2] << 16) ^ 0x800000) - 0x800000; return (v[:, 1] + 1j * v[:, 0]) / 8388607
def spectrum(z):
    w = np.blackman(len(z)); f = 20 * np.log10(np.abs(np.fft.fft(z * w)) / w.sum() + 1e-9); return np.fft.fftfreq(len(z), 1 / TXRATE), f

s = Sun(); r = s
print("1. Freigabe")
q = subprocess.run([BIN, "-ip", HOST, "-sunsdr-tx", "-web", "", "-sim"], stderr=subprocess.PIPE, text=True, timeout=10)
check(q.returncode != 0 and "sunsdr-tx braucht sunsdr" in q.stderr, "sunsdr-tx ohne sunsdr wird abgelehnt")
p, lines = start("-sunsdr-tx", "-sunsdr-tx-limit", "5", "-sunsdr-power", "25", "-sunsdr-drive", "50", "-sunsdr-power-trim", "-0.7")
a = client(); S = f"slice {a.sid}"
check("model=FLEX-6700," in a.info and "num_tx=1" in a.info, "meldet sich als Sender")
check(a.obj[S].get("txant") == "SUNSDR" and lock(a) == "READY", "Sendeantenne SUNSDR, Interlock READY")
check(s.mox == 0 and s.txiq == 0, "ohne PTT wird nichts gesendet")

print("2. Reihenfolge, Takt, Ton")
n = len(s.log); s.iq.clear(); check(key(a), "xmit 1 tastet das Gerät"); wait(lambda: lock(a) == "TRANSMITTING")
check(lock(a) == "TRANSMITTING", "Interlock TRANSMITTING")
f = struct.pack("<Q", 142000000); o = ops(n); m = [i for i, x in enumerate(o) if x[0] == 6][0]; o = o[m-4:m+1]
check([x[0] for x in o] == [9, 8, 0x20, 0x17, 6] and o[0][1] == o[1][1] == f and o[2][1][0] == 0 and struct.unpack("<I", o[3][1])[0] == 128 and o[4][1][0] == 1,
      "Einschalten: Frequenz, Signalweg, Leistung (25 % = 128), Senden")
check(a.meters[1]["nam"] == "FWDPWR" and a.meters[2]["nam"] == "MICPEAK" and a.meters[4]["nam"] == a.meters[4]["unit"] == "SWR" and a.meters[4]["src"].startswith("TX"), "Leistung, SWR und Tonpegel definiert"); check(4 not in a.mv, "vor dem Senden kein SWR")
dax(a, 1000, 1.6); check(abs(a.mv[1] - 42.3) < .1 and abs(a.mv[2] + 6) < .5, f"beim Senden: {a.mv[1]:.1f} dBm, Ton {a.mv[2]:.1f} dBFS"); check(a.mv.get(4) == 1.5, f"SWR des Geräts: {a.mv.get(4)}"); pan(a); n = len(s.log); check(unkey(a), "xmit 0 schaltet auf Empfang"); t = time.time(); time.sleep(.5)
o = ops(n); check([x[0] for x in o[:3]] == [6, 6, 0x20] and o[0][1][0] == 0 and o[2][1][0] == 1, "Ausschalten: Empfang, dann Signalweg zurück")
check(lock(a) == "READY" and s.iq[-1][0] < t + .05, "danach keine Sendepakete mehr"); check(a.mv[1] == 0 and a.mv[2] == -100, "Anzeigen danach auf Null")
pk = [x for x in s.iq if x[1]]; at = np.array([x[0] for x in pk]); sq = [struct.unpack("<H", x[2][6:8])[0] for x in pk]
check(all(len(x[2]) == 1210 and x[2][:6] == b"\x01\xff\xfd\xff\xb0\x04" and x[2][8:10] == b"\x02\x01" for x in pk), "Kopf der Sendepakete")
check(sq == list(range(sq[0], sq[0] + len(sq))), f"{len(sq)} Pakete, Zähler lückenlos")
check(sq[0] == 0 and abs(len(s.iq) - s.beats) <= 1, f"jedes der {s.beats} Taktpakete mit seiner Nummer beantwortet")
k = np.arange(len(at)); per = np.polyfit(k, at, 1)[0] * 1000; j = np.percentile(np.abs(at - np.polyval(np.polyfit(k, at, 1), k)), 95) * 1000
check(abs(per - 5.12) < .02, f"Takt {per:.3f} ms, 95 % innerhalb {j:.1f} ms")
def ton(name, side):
    z = samples([x for x in s.iq if x[1]]); i = np.nonzero(np.abs(z) > .05)[0]; z = z[i[0]:i[-1]]; c = z[len(z)//4:len(z)*3//4]
    fr, f = spectrum(c); hz = fr[f.argmax()]; img = f[np.abs(fr - -hz) < 60].max(); lo = np.abs(z[400:-400]).min()
    check(abs(hz - side * 1000) < 3 and abs(f.max() + 6.2) < .5, f"{name}: Ton bei {hz:+.0f} Hz im Basisband (soll {side * 1000:+d}), {f.max():.1f} dBFS")
    check(f.max() - img > 60, f"{name}: anderes Seitenband {f.max() - img:.0f} dB darunter"); check(lo > .3, f"{name}: {len(z) / TXRATE:.2f} s ohne Aussetzer")
ton("USB", -1)
check(OWN[0] and abs(OWN[1] - 1000) < 60 and abs(OWN[2] + 66.2) < 1.5 and OWN[3] < -145, f"eigenes Signal im Panorama: {OWN[1]:+.0f} Hz neben dem Träger, {OWN[2]:.1f} dBm, daneben {OWN[3]:.0f}")
look = lambda: (time.sleep(1), a.clear(), time.sleep(.6), np.median(a.frames[int(a.pid, 16)][-1][1]))[-1]
check(look() < 595, "danach wieder das Band")
check(a.obj["transmit"].get("show_tx_in_waterfall") == "1", "Wasserfall beim Senden an"); a.cmd("transmit set show_tx_in_waterfall=0"); time.sleep(.3)
check(a.obj["transmit"].get("show_tx_in_waterfall") == "0", "und abschaltbar"); a.t.shutdown(2); a.close(); time.sleep(.5); a = client(); S = f"slice {a.sid}"; check(a.obj["transmit"].get("show_tx_in_waterfall") == "0", "auch nach neuem Verbinden"); a.cmd("transmit set show_tx_in_waterfall=1")
a.cmd(f"slice set {a.sid} mode=LSB"); a.cmd(f"slice tune {a.sid} 7.100000"); time.sleep(.5); s.iq.clear(); n = len(s.log); key(a); dax(a, 1000, 1.2); unkey(a); time.sleep(.4)
ton("LSB", 1); check((9, struct.pack("<Q", 71000000)) in ops(n), "sendet auf der neuen Frequenz")

s.lose = 20; s.iq.clear(); key(a); dax(a, 1000, 1.2); unkey(a); time.sleep(.4); s.lose = 0; sq = [struct.unpack("<H", x[2][6:8])[0] for x in s.iq if x[1]]
check(len(sq) > 200 and sq == list(range(sq[0], sq[0] + len(sq))), f"verlorene Taktpakete werden ersetzt: {len(sq)} Pakete lückenlos"); ton("LSB", 1)
print("3. Leistung und Abstimmen während des Sendens")
key(a); n = len(s.log); a.cmd("transmit set rfpower=100"); a.cmd(f"slice tune {a.sid} 7.150000"); time.sleep(.6); o = ops(n)
check([x[0] for x in o] == [0x17] and o[0][1][0] == 255, "Leistung folgt sofort, die Frequenz bleibt stehen"); unkey(a); time.sleep(.5)
check(abs(s.f - 7.15e6) < 125e3, "Empfang ist danach wieder abgestimmt")
x = s.sent; time.sleep(.5); check(s.sent - x > 500, "der Empfang läuft weiter")

a.cmd(f"slice set {a.sid} rxant=SUNSDR-2"); check(wait(lambda: s.ant == 2, 2) and a.obj["slice " + a.sid]["rxant"] == "SUNSDR-2", "Empfang auf Buchse 2")
n = len(s.log); key(a); time.sleep(.3); o = [x for x in ops(n) if x[0] in (0x15, 6)]
check(o[:2] == [(0x15, b"\1\0\0\0"), (6, b"\1\0\0\0")] and s.ant == 1, "gesendet wird trotzdem auf der eingestellten Buchse 1")
a.cmd(f"slice set {a.sid} rxant=SUNSDR-1"); time.sleep(.3); check(a.obj["slice " + a.sid]["rxant"] == "SUNSDR-2", "beim Senden kein Wechsel der Buchse")
unkey(a); check(wait(lambda: s.ant == 2, 2), "danach wieder Empfang auf Buchse 2"); a.cmd(f"slice set {a.sid} rxant=SUNSDR-1"); wait(lambda: s.ant == 1, 2)
check(any("Tonpakete, Spitze" in l for l in lines) and any("Aussteuerung" in l and "Buchse 1" in l for l in lines), "Protokoll nennt Ton und Aussteuerung")
a.cmd("transmit set dax=0"); key(a); dax(a, 1000, .5); unkey(a); check(wait(lambda: any("DAX beim Senden aus" in l for l in lines), 2), "verworfener Ton wird erklärt"); a.cmd("transmit set dax=1")
key(a); time.sleep(.3); unkey(a); check(wait(lambda: any("keinen Ton geschickt" in l for l in lines), 2), "fehlender Ton wird gemeldet")
print("3b. Abstimmen und Zuordnung der Regler")
a.cmd("transmit set tunepower=9"); time.sleep(.3); n = len(s.log); s.iq.clear(); a.cmd("transmit tune 1"); check(wait(lambda: s.keyed, 2), "TUNE tastet das Gerät"); time.sleep(1)
o = [x[1][0] for x in ops(n) if x[0] == 0x17]; check(o and set(o) == {77}, f"mit der Tune Power 9 % = 77: {o}"); check(a.obj["transmit"].get("tune") == "1", "AetherSDR sieht TUNE")
a.cmd("transmit tune 0"); check(wait(lambda: not s.keyed, 2), "TUNE aus schaltet auf Empfang"); time.sleep(.4)
z = samples([x for x in s.iq if x[1]]); c = z[len(z)//3:len(z)*4//5]; fr, f = spectrum(c); check(abs(abs(fr[f.argmax()]) - 1500) < 3 and np.abs(c).min() > .45, f"gleichmäßiger Träger, {np.abs(c).min():.2f}")
check(a.obj["transmit"].get("tune") == "0" and a.obj["transmit"].get("rfpower") == "100", "danach wieder die normale Leistung")
a.cmd("transmit set filter_low=300 filter_high=2400"); a.cmd("transmit set speech_processor_enable=1"); a.cmd("transmit set vox_enable=1"); a.cmd("transmit set mon=1"); time.sleep(.4); q = a.obj["transmit"]
check((q.get("lo"), q.get("hi"), q.get("speech_processor_enable")) == ("300", "2400", "1"), "Sendefilter und PROC übernommen")
check((q.get("vox_enable"), q.get("sb_monitor")) == ("0", "0") and not s.keyed, "VOX und MON springen zurück"); a.cmd("transmit set speech_processor_enable=0 filter_low=150 filter_high=2850")
a.cmd("atu start", None); time.sleep(.3); check(not s.keyed, "ATU ohne Tuner tut nichts")
print("4. CW")
a.cmd(f"slice set {a.sid} mode=CW"); a.cmd("cwx wpm 20"); time.sleep(.4); s.iq.clear(); a.cmd('cwx send "PARIS" 1'); check(wait(lambda: s.keyed, 2), "CW-Text tastet das Gerät")
check(wait(lambda: not s.keyed, 6), "und schaltet danach auf Empfang"); z = samples([x for x in s.iq if x[1]]); e = np.abs(z)
up = np.nonzero(np.diff((e > .25).astype(int)))[0] / TXRATE * 1000; d = np.diff(up)[::2] / 60
want = [len(c) for c in ".--. .- .-. .. ...".split()]; marks = [1 if c == "." else 3 for w in ".--. .- .-. .. ...".split() for c in w]
check(len(d) == sum(want) and np.abs(d - marks).max() < .35, f"PARIS: {len(d)} Zeichen-Elemente, größte Abweichung {np.abs(d - marks).max() * 60 if len(d) == len(marks) else -1:.0f} ms")
check(np.abs(z.imag).max() < 1e-6 and .48 < e.max() < .51, f"Träger auf der Sendefrequenz, Spitze {e.max():.2f}")
check(np.abs(np.diff(e)).max() < .02, "weiche Flanken")
a.cmd(f"slice set {a.sid} mode=USB"); time.sleep(.3)

print("5. Sicherheit")
key(a); t0 = time.time()
while s.keyed and time.time() - t0 < 9: a.cmd("ping"); time.sleep(.1)
check(not s.keyed and 4.5 < time.time() - t0 < 6.2, f"Sendezeitbegrenzung greift nach {time.time() - t0:.1f} s"); time.sleep(.3); check(lock(a) == "READY", "danach READY")
s.odd = {6}; c = links(); n = len(s.log); a.cmd("xmit 1", None); time.sleep(.2)
check(wait(lambda: not s.keyed, 3), "falsche Bestätigung beim Senden: sofort zurück auf Empfang"); wait(lambda: any(l for l in lines if "nicht bestätigt" in l), 8)
check(any("unerwartete Antwort auf Befehl 06" in l for l in lines) and any("nicht bestätigt" in l for l in lines), "und gemeldet"); s.odd = set()
a = again(a, c); check(a and lock(a) == "READY", "danach wieder sendebereit")
key(a); wait(lambda: lock(a) == "TRANSMITTING"); s.mute = {6}; c = links(); n = len(s.log); a.cmd("xmit 0"); wait(lambda: sum(x[0] == 6 for x in ops(n)) >= 8, 6)
check(sum(x == (6, bytes(4)) for x in ops(n)) >= 8, "Empfang wird ohne Bestätigung wiederholt befohlen"); wait(lambda: any("bitte am Gerät prüfen" in l for l in lines), 8)
check(any("bitte am Gerät prüfen" in l for l in lines), "und der Nutzer gewarnt"); s.mute = set(); a = again(a, c); check(a and lock(a) == "READY", "danach wieder sendebereit")
a.cmd(f"slice set {a.sid} rxant=SUNSDR-2"); wait(lambda: s.ant == 2, 2); check(key(a), "getastet, dann reißt das Netz zum Gerät ab"); time.sleep(1); c = links(); s.dead = True; t0 = time.time()
check(wait(lambda: any("antwortet beim Senden nicht mehr" in l for l in lines), 9), f"Abriss bemerkt nach {time.time() - t0:.1f} s"); check(s.keyed, "das Gerät sendet noch")
n = len(s.log); s.dead = False; check(wait(lambda: not s.keyed, 15) and any("Gerät ist auf Empfang" in l for l in lines) | wait(lambda: any("Gerät ist auf Empfang" in l for l in lines), 5), "nach dem Neuverbinden zuerst auf Empfang geschaltet")
o = ops(n); k = next((i for i, x in enumerate(o) if x == (6, bytes(4))), 0)
check(k > 0 and not any(x[0] == 0x15 and x[1][0] != 1 for x in o[:k]), "bis dahin bleibt die Antenne an der Sendebuchse"); check(wait(lambda: s.ant == 2, 5), "danach Empfang wieder auf Buchse 2")
a = again(a, c); check(a and lock(a) == "READY", "danach wieder sendebereit")
s.lag = .15; time.sleep(.5); a.cmd("xmit 1", None); a.cmd("xmit 0", None); time.sleep(3); s.lag = 0; time.sleep(.5); a.cmd(f"slice set {a.sid} rxant=SUNSDR-1")
check(not s.keyed and wait(lambda: s.ant == 1, 3) and a.obj["slice " + a.sid]["rxant"] == "SUNSDR-1", "kurz angetippt: nichts bleibt hängen")
a.cmd(f"slice set {a.sid} rxant=SUNSDR-2"); wait(lambda: s.ant == 2, 2); s.skip = {0x15: 1}; check(key(a) and s.ant == 1, "eine verlorene Antwort verhindert das Senden nicht"); unkey(a); time.sleep(.5)
check(key(a), "getastet vor Verbindungsabbruch"); t0 = time.time(); a.t.shutdown(socket.SHUT_RDWR); a.close()
check(wait(lambda: not s.keyed, 2), f"Verbindung weg -> Empfang nach {(time.time() - t0) * 1000:.0f} ms"); time.sleep(.5)
b = client(); check(key(b), "getastet, dann verstummt der Client"); t0 = time.time()
check(wait(lambda: not s.keyed, 7) and time.time() - t0 < 5, f"verstummter Client -> Empfang nach {time.time() - t0:.1f} s"); b.t.shutdown(socket.SHUT_RDWR); b.close(); time.sleep(.5)
b = client(); check(key(b), "getastet vor Programmende"); p.terminate(); p.wait(); time.sleep(.2)
check(not s.keyed and s.log[-1][0] == 2, "Programmende -> Empfang, dann aus"); x = s.txiq; time.sleep(.3); check(s.txiq == x, "keine Sendepakete mehr")
print("\nALLES OK" if not fails else f"\n{len(fails)} FEHLER: " + "; ".join(fails)); sys.exit(bool(fails))
