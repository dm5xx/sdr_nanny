# Übergabe SDR-Nanny (Stand 27.12.2026, Version 3.13.0 und unveröffentlicht: Mithören beim Senden, OpenWebRX-Port für alle Empfänger)

## 1. Worum es geht

AetherSDR (Windows, unverändert) soll die einzige Bedienoberfläche für alle Geräte sein: SSB, CW und Digimodes. SDR-Nanny gibt sich dafür als **ein** FlexRadio aus und übersetzt zu den Geräten dahinter.

Vorgaben des Nutzers:

- **Ein Programm, eine Konfiguration, ein Radio in AetherSDR.** Zwei Radios oder zwei Startdateien waren ausdrücklich falsch.
- AetherSDR wird nicht verändert und nicht geforkt; der Nutzer will dessen Neuerungen einfach übernehmen können.
- Nur Windows. Der Debian/Raspberry-Teil wurde auf Wunsch entfernt.
- Eine echte Windows-App mit Qt, alles in einem Fenster, kein Browser (Entscheidung 25.12.2026; ein reines Win32-Fenster wollte der Nutzer nicht).
- Der SunSDR soll ohne ExpertSDR laufen.
- Nicht alle Geräte sind gleichzeitig an; was aus ist, fehlt einfach in der Auswahl.
- Geräte werden einzeln eingeschaltet (Seite „Geräte“); nur diese werden gesucht und angezeigt, ab Werk ist alles aus, auch der RX888 (Entscheidung 25.12.2026).
- Weltkarte: KiwiSDR und Web-888 werden echte RX-Antennen ohne Eintrag in AetherSDR; wessen Betreiber fremde Programme nicht erlaubt, ist grau und nur im Browser zu öffnen (Entscheidung 25.12.2026).
- Alles bis 6 m.
- Beim Senden sind alle Empfangsantennen abgeschaltet (vom Nutzer bestätigt).

Geräte: RX888 mk2 (USB), Yaesu FTDX10 (USB), RSPduo, RSP1 oder RSP2pro am HF-Abgriff des FTDX10 (USB), SunSDR2 PRO (LAN). Alles hängt an einem Windows-PC, Bedienung auch aus der Ferne.

## 2. Stand

| Teil | Stand | geprüft |
|---|---|---|
| Flex-Nachbildung (Discovery, TCP, VITA-49) | fertig | nachgebauter Client `test/client.py`, `test/nanny.py` |
| RX888 mk2 | fertig | nur Simulator; Windows-USB-Code nur übersetzt |
| FTDX10: CAT, PTT, Leistung | fertig | nachgebautes Gerät an Pseudo-Schnittstelle |
| FTDX10: PC-Mikrofon, DAX/TCI-Audio | fertig | nachgebaut; Windows-Soundausgabe nur übersetzt |
| FTDX10: CW (Text und Taste) | fertig | nachgebaut; DTR-Leitung unter Windows nur übersetzt |
| RSPduo/RSP1/1A/1B/RSP2(pro)/RSPdx/RSPdx-R2 | fertig, HDR-Betrieb des RSPdx nicht | Ablauf mit Attrappe; DLL-Aufrufe nur übersetzt |
| Icom IC-7300, IC-7110, IC-7610, IC-7760, IC-7851, IC-7800: CI-V, PTT, Leistung, CW, Audio | fertig, Senden ab Werk aus | nachgebautes Gerät `test/icom.py`, `rig/icom_test.go`; Windows-Schnittstelle nur übersetzt |
| IC-7851 und IC-7800 über das Netzwerk (`ic7851-lan`): CI-V, Ton, Sende-Audio | fertig, Senden ab Werk aus | nachgebauter Netzwerk-Server `rig/icomlan_test.go` |
| Icom als Empfänger (Wasserfall und Ton vom Gerät, `ic7300-rx`) | fertig | nachgebautes Gerät `test/icom.py`, `rig/scope_test.go`, `flex/direct_test.go`; Windows-Aufnahme nur übersetzt; Pegel des Wasserfalls geschätzt; IC-7800 ohne Wasserfall |
| SunSDR2 PRO, Empfang | fertig | nachgebautes Gerät `test/sunsdr.py` |
| SunSDR2 PRO, Senden | fertig, ab Werk aus | nachgebautes Gerät `test/sunsdr_tx.py`, siehe Abschnitt 3 |
| Fenster (`app/`, Qt 6, C++) | fertig | `app/test_app.cpp` unter Windows mit simuliertem Empfänger |
| Airspy HF+ und Discovery | fertig | nachgebaute Bibliothek; echte DLL nur geladen. Annahme, nicht belegt: Zuordnung der Board-ID zum Modell (nur Vorzug, keine Sperre) |
| KiwiSDR und Web-888 als RX-Antenne | fertig | `flex/remote_test.go`, echte Server im Internet |
| Weltkarte, Geräteschalter | fertig | `app/test_app.cpp`, `directory/`, echte Listen |
| OpenWebRX als Web-888 | fertig | echte Server im Internet, `test/owrx.py` |
| Seite „AetherSDR“: Bild je Gerät, was nicht geht | fertig, gegen 26.12.4 | `flex/aether_test.go`, `app/test_app.cpp`, Bilder aus dem echten AetherSDR (`tools/aether_shots.py`) |
| Updates von selbst (`update/`, `app/updater.cpp`) | fertig | `update/update_test.go`, `app/test_app.cpp` |
| Web-888-Zugang für echte Flex-Nutzer (RX888 8073, SDRplay 8072, HF+ 8071, Discovery 8070, SunSDR 8069, Icom mit Wasserfall 8068 bis 8064) | fertig | `test/kiwi.py`, `flex/kiwi_test.go`; nie mit einem echten Flex |

**Nichts davon lief bisher an echten Geräten, mit dem echten AetherSDR .** Unter Windows laufen bisher das Fenster und der Funkteil mit simuliertem Empfänger.

## 3. SunSDR senden

Dateien: `sunsdr/modulator.go`, `sunsdr/radio.go`, `sunsdr/wire.go`, `sunsdr/sunsdr_test.go`. Freigabe durch den Nutzer mit `sunsdr-tx = true`, ab Werk aus.

Erledigt am 25.12.2026 (vom Nutzer freigegeben):

1. USB/LSB-Vertauschung in `design()` behoben; `TestModulator` ist grün.
2. `TestInit` prüft die Prüfsumme des Suchpakets (`FD E6`).
3. Pakete mit solsdr (a811e1a) verglichen: Config-Block, TX-Kopf, Q/I-Reihenfolge, Befehlskopf und Sendereihenfolge stimmen. Die Einschaltfolge weicht nur bei externer Referenz (0x1D), Byte 18 von 0x05 (0x82 statt 0x02), Mikrofonquelle (0x21), Abtastratenindex und Drive (0 statt 128) ab. Das Stillepaket beim Empfang wurde nicht verglichen.

4. Sendetest `test/sunsdr_tx.py` (Reihenfolge der Befehle, Takt, Ton und Seitenband, CW, Zeitgrenze, falsche und fehlende Bestätigung, Verbindungsabbruch, Programmende), Sperre in `main.go` aufgehoben, Schalter beschrieben.
5. Sendetakt (25.12.2026, ExpertSDR3 am echten Gerät mitgeschnitten): Beim Senden schickt das Gerät alle 5,12 ms ein leeres Paket, `transmit()` beantwortet jedes mit gleicher Nummer. Die eigene Uhr der ersten Fassung ergab über WireGuard ein kaputtes FT8-Signal. Am echten Gerät noch zu bestätigen. Ein zweiter Fehler (26.12.2026): AetherSDR halbiert den Ton aus WSJT-X, wir gaben ihn so weiter; ExpertSDR sendet immer voll ausgesteuert. Jetzt volle Aussteuerung und Regler Drive. `Diagnose Senden.bat` nimmt Ton, I/Q und Zeiten auf (`sunsdr/record.go`).
5. Für MOX zählt nur noch eine Antwort mit dem Befehlscode von MOX; Empfang muss zweimal bestätigt sein. **Angenommen, nicht belegt:** dass das echte Gerät den Code in Byte 2 wiederholt (solsdr und ArtemisSDR prüfen es nicht, nur solsdrs Nachbau tut es). Wenn nicht, bricht jedes Senden sofort ab und das Protokoll zeigt „unerwartete Antwort auf Befehl 06“ mit den Bytes; dann `confirm` anpassen.

Offen: der erste Versuch am echten Gerät, an der Dummy-Load.

Offene Sicherheitsfragen beim SunSDR:

- Unbekannt ist, ob das Gerät von selbst auf Empfang geht, wenn der PC beim Senden abstürzt. Dem Nutzer vor dem ersten Senden sagen; erste Versuche nur an der Dummy-Load und mit Griff zum Netzschalter.
- PTT schaltet immer auch den PA-Ausgang auf der Rückseite. Eine angeschlossene Endstufe wird mitgetastet.
- Das Gerät sendet laut solsdr auch außerhalb der Amateurbänder, es gibt keine Sperre im Gerät.
- Leistung ist in Prozent, umgerechnet mit `255·√(p/100)`. Voller Ausschlag sind laut solsdr etwa 6,5 W auf 160 m bis 17 W auf 10 m.

## 4. Weitere offene Punkte

- **Updates (Wunsch des Nutzers, 26.12.2026):** SDR-Nanny holt neue Fassungen von `https://dm5xx.hamradioland.de/sdr-nanny/` und spielt sie selbst ein. Veröffentlichen mit `packaging\publish.ps1`, der Schlüssel liegt außerhalb des Repositorys (`workflows.md`). Fassungen vor 3.8.0 können das noch nicht, 3.8.0 muss einmal von Hand eingespielt werden.
- **Neues AetherSDR:** Ablauf in `workflows.md` unter „New AetherSDR“. Gemeldet wird seit 3.9.0 die Flex-Firmware 4.3.16 (vorher 3.3.28), die erste Zeile der Verbindung nennt wie beim echten Gerät die API-Version 1.4.0.0. Dadurch bietet AetherSDR die automatische AGC-Schwelle an, die SDR-Nanny selbst nachführt (`noise` in `dsp/receiver.go`). Die erweiterten DSP-Parameter sind als nicht lizenziert gemeldet, NTP-Zeitquellen werden abgelehnt: beides sitzt nur im Flex.
- **IC-7110:** Werte aus Icoms vorläufiger CI-V-Anleitung (Gerät noch nicht im Handel); nach Erscheinen mit der endgültigen Fassung vergleichen (`IcomModels` in `rig/icom.go`).
- Endet das Programm, ohne dass ein Sender „Empfang“ bestätigt hat, meldet es das jetzt (`await` in `main.go`, `Owed` der Geräte), und es wird kein Update eingespielt. Nur am Gerät zu klären: Was tun FTDX10 und Icom, wenn beim Senden das USB-Kabel abgezogen wird?

- **CW-Takt unter Last:** Im Test wurden Zeichen bei ausgelastetem Rechner um 10 bis 35 ms ungleichmäßig, auch schon in 2.0. Idee: Goroutine in `flex/cw.go` (`keyer.run`) an einen Thread mit hoher Priorität binden.
- `test/nanny.py` schwankt auf langsamen Rechnern aus demselben Grund (CW, Pegel des RX888). Die Audio-Aussetzer kamen vom simulierten SDRplay, der fast 90 % der Echtzeit brauchte (behoben am 25.12.2026). Mit echten Geräten kann derselbe Effekt auftreten, wenn der zweite Empfänger mehr als etwa 32 ms zu spät liefert (`slack` in `flex/source.go`).
- TUNE und ATU gibt es seit 26.12.2026, nur mit nachgebauten Geräten geprüft. Am Gerät offen: Antworten von `AC;` und `1C 01` während des Abstimmens, ob `AC000` und `1C 01 00` es abbrechen. Sende-Messwerte: Tonpegel für alle, Leistung und SWR vom SunSDR und vom FTDX10 (`RM5`, `RM6`, `rig/meter.go`; Leistung am 29.12.2026 mit einem Wattmeter am Gerät gemessen, SWR-Skala aus Hamlib und nur bis 1,2 verglichen), beim SunSDR rechnet das Gerät beides selbst (Statuspaket 0x1F, gefunden im Mitschnitt von ExpertSDR3: 19,4 W, SWR 1,1). Offen: Die automatische Verstärkung des SunSDR (nur bei `sunsdr-gain = auto`) kann an ihrer Grenze zwischen zwei 10-dB-Stufen pendeln. Am Gerät mit 3.7.3 am 26.12.2026: rund 19 W angezeigt, ein externes Wattmeter (Power Master) zeigte 16,2 W und SWR 1,20; Ursache des Unterschieds offen. Am SunSDR2 geprüft am 26.12.2026: Anzeige und Sendekurve im Panorama gehen, die damals notierten Zahlen 53–57 bei 20 % und 105–113 bei 100 % waren die rücklaufende Spannung, nicht die Leistung. Die Sendekurve ist das Signal an das Gerät, nicht das an der Antenne. ALC sowie Leistung und SWR der anderen Geräte fehlen noch. Der FTDX10 liefert Messwerte über `RM`: 4 = ALC, 5 = PO, 6 = SWR.
- Eine Sendesperre an den Bandgrenzen wird nicht gebraucht (Entscheidung des Nutzers, 25.12.2026).
- SunSDR2 PRO: Empfang am echten Gerät geprüft (25.12.2026, auch über WireGuard, geänderte Ports, `sunsdr/live_test.go`). Vor dem ersten Senden an der Dummy-Load messen: An welcher Buchse kommt die Leistung bei `sunsdr-ant` 1 und 2 heraus (0x15 ist nur beim Empfang gemessen, beim DX gelten beim Senden andere Werte)? Was tut das Gerät, wenn die Verbindung beim Senden abreißt? Beantwortet es 0x18 beim Senden (nur dann bemerkt SDR-Nanny den Abriss nach 2 s)? Reicht der Puffer für Sende-Audio über VPN?
- Icom über LAN: IC-7851 und IC-7800 sind gebaut (29.12.2026, `rig/icomlan.go`), nie an einem echten Gerät erprobt. Am Gerät zu klären: Was tut es mit einer laufenden Sendung, wenn der PC verschwindet? Was antwortet der IC-7800, wenn seine Abtastraten unter 48 kHz stehen? Liefert er über LAN doch ein Spektrum? Offen: CW-Text über den Keyer des Geräts (CI-V 17), denn über LAN gibt es keine Tastleitung. Der IC-7300 mk1 hat keinen Netzwerkanschluss und braucht einen PC am USB. Quellen: `~/knowledge/proto/icom-rsba1-lan.md`.
- Echter FlexRadio (6400, 6600, 8400, 8600) als Gerät in SDR-Nanny, ohne dass eine Funktion fehlt: Plan in `.claude/context/flex-proxy-plan.md`. Stufe 0 (Durchreichen und Aufzeichnen, `flex/relay.go`) ist gebaut und am Emulator „Rimu“ geprüft, noch nicht mit AetherSDR und nicht an einem echten Flex. Danach: eigene Empfänger als RX-Antennen am Flex.
- OpenWebRX-Port für alle Empfänger (Wunsch 27.12.2026, gebaut am selben Tag, noch nicht veröffentlicht; `flex/bridgeown.go`): ein Port (8063) und ein Schalter `openwebrx-server` für alle, gestreamt wird der in AetherSDR gewählte Empfänger. Entscheidungen in `.claude/context/bridge-plan.md`. Geprüft nur an Simulatoren und Nachbauten, nicht mit echten Geräten und nicht mit dem Webclient von OpenWebRX.
- Mithörer hören das Senden (`flex/onair.go`, `listen-along`, ab Werk an, gebaut 27.12.2026, noch nicht veröffentlicht): Ton und Taste aus AetherSDR werden für Hörer über Web-888 und OpenWebRX kopiert, am Senden ändert sich nichts. Geprüft nur mit Nachbauten. Am echten FlexRadio klären: ob es beim TUNE `transmit tune=1` meldet, ob es bei CW-Text zwischen den Wörtern auf Empfang geht, ob es nach `xmit 0` den Rest eines Textes verwirft und ob es beim Senden DAX-IQ schickt.
- Vor der nächsten Veröffentlichung: `test/nanny.py`, `test/client.py`, `test/kiwi.py` in WSL auf einem ruhigen PC wiederholen. Am 27.12.2026 zu wenige Abtastwerte je Sekunde und CW-Abweichungen von 8 bis 14 ms (erlaubt 8); der Stand davor scheiterte im direkten Vergleich ebenso, der PC war ausgelastet. Alles andere aus `test.ps1` war grün.
- Bridge-Modus (Wunsch 26.12.2026): das durchgereichte FlexRadio auf einem echten OpenWebRX-Port, es folgt dem Panadapter von AetherSDR. Gebaut in 3.13.0 (`flexradio-bridge`, seit 27.12.2026 `openwebrx-server`, Port 8063), geprüft mit dem Emulator „Rimu“, der eigenen Browserseite und dem Webclient von OpenWebRX; noch nicht mit AetherSDR und nicht an einem echten Flex. Was nur dort zu klären ist: `.claude/context/bridge-plan.md`.
- OpenWebRX von der Weltkarte läuft weiter über Port 8074 und einen Eintrag in AetherSDR; es könnte wie die KiwiSDR eine echte RX-Antenne werden.
- WDSP wurde erwogen und zurückgestellt: C-Code, bräuchte eine DLL; Nutzen höchstens beim Modulator des SunSDR.

Dem Nutzer vorgeschlagene Ideen für besseren Empfang, noch nicht entschieden:

1. Mantelwellensperren, Empfangsschleife abseits des Hauses (keine Software).
2. **Störaustastung mit dem RSPduo:** beide Tuner synchron, der zweite an einer Hilfsantenne, Störung nach Betrag und Phase abziehen. Mein Favorit für den nächsten Einbau.
3. 30-MHz-Tiefpass und Mittelwellen-Hochpass vor dem RX888.
4. Pro Slice automatisch die Antenne mit dem besten Rauschabstand vorschlagen.
5. NR2 in AetherSDR probieren.

## 5. Aufbau

Go-Modul `rx888flex` (alter Projektname), nur Standardbibliothek, kein cgo.

| Ordner | Inhalt |
|---|---|
| `main.go`, `web.go`, `web.html` | Einstellungen, Zusammenbau, Statusseite |
| `app/` | das Fenster (C++, Qt 6); startet den Funkteil als Kindprozess |
| `app.go`, `settings/` | Gegenstelle des Fensters; Beschreibung der Einstellungen, Schreiben der `sdr-nanny.conf` |
| `flex/` | Flex-Server. `source.go` Empfänger = RX-Antenne, `trx.go` Sender = TX-Antenne und PTT, `session.go` Befehle, `pan.go` Panadapter, `cw.go` CW-Geber, `txaudio.go` Sende-Audio (UDP 4991), `vita.go` Pakete, `net.go` Discovery, `kiwi.go` Web-888-Server, `relay.go` echtes FlexRadio durchreichen, `record.go` dessen Aufzeichnung, `bridge.go` und `owrxserver.go` (Seite: `bridge.html`) dasselbe FlexRadio als OpenWebRX, `owrx.go` OpenWebRX-Übersetzer, `remote.go` KiwiSDR/Web-888 als RX-Antenne |
| `dsp/` | Kanalbildung über eine große FFT, Demodulation, Spektren |
| `rx888/`, `firmware/` | USB-Treiber (WinUSB, CyUSB3) und FX3-Firmware |
| `sdrplay/` | SDRplay-API 3.15 zur Laufzeit geladen; `iq.go` I/Q → reelles Signal |
| `airspyhf/`, `app/airspyhf/` | Airspy HF+: Aufrufe der `airspyhf.dll`; deren Quelltext (BSD-3) |
| `devices.go`, `directory/` | Geräteschalter; Listen der Empfänger im Internet |
| `sunsdr/` | Netzwerktreiber, Hochtaster, Modulator |
| `rig/` | FTDX10: CAT, CW-Leitung |
| `sound/` | Ausgabe auf die USB-Soundkarte (waveOut) |
| `sim/` | künstliche Signale |
| `internal/xiph/` | Opus-Decoder aus goxiph (BSD-3), nur Paketnamen geändert |
| `packaging/` | Konfigurationsvorlage, Batch-Dateien, `build.ps1` |

Grundgedanken:

- Die Signalverarbeitung kennt nur **reelle** Abtastwerte. I/Q-Quellen werden in ein reelles Signal mit der Mittenfrequenz bei FS/4 umgerechnet; `Source.base` ist die Funkfrequenz bei 0 Hz. Raten: RX888 61,44 oder 122,88 MS/s, SDRplay 7,68 MS/s I/Q → 15,36, SunSDR 312,5 kS/s I/Q → 7,68. Die Kanalrate muss ein Vielfaches von 24 kHz ergeben.
- `Tuner.Window()` beschreibt Quellen mit begrenztem Fenster, das Slice und Panadapter folgt.
- Fällt ein Empfänger aus, weichen Slices auf einen anderen aus und kehren zurück (`want` merkt sich den Wunsch).
- Sperren: `Server.mu` (Sitzungen, Slices, Sender) vor `Server.audioMu` (Audiopuffer). Die Geräte rufen `Changed`, `Ready` und `Keyed` auf, die `Server.mu` nehmen; sie dürfen dabei keine eigene Sperre halten.
- Es sendet nie mehr als ein Gerät. Jeder Wechsel zählt `Server.tail` hoch, damit ein verzögertes Ausschalten kein neues Senden abbricht.

## 6. Fakten, die Mühe gekostet haben

**AetherSDR** (gelesen in Commit 283a311):

- Sendeaudio kommt an **UDP 4991**, die Ströme müssen von 4993 kommen. Ohne erstes UDP-Paket binnen 10 s trennt AetherSDR.
- Das Mikrofon kommt immer als Opus (24 kHz Stereo, 10 ms, 70 kbit/s, PCC 0x8005), DAX als float32 Stereo (0x03E3) oder int16 mono (0x0123).
- Der Strom `dax_tx` **muss `tx=1` melden**, sonst verweigert AetherSDR das Tasten für Digimodes. Quelle wie beim Flex: `transmit set dax=1` heißt DAX, sonst Mikrofon.
- Unter Windows hat AetherSDR kein eigenes DAX; WSJT-X geht über TCI, Port 50001.
- Fernseitiges CW: `cw key … time=0x… index=…` kommt viermal per UDP und einmal per TCP. CW-Text: `cwx send "TEXT" block`, Leerzeichen als 0x7F; Antwort `<Index des ersten Zeichens>,<block>`, Fortschritt mit `cwx sent=<Index>`.
- Antennennamen sind frei wählbar. AetherSDR verbindet sich nur mit einem Radio. Ping kommt jede Sekunde, 4 s Stille beenden bei uns das Senden.
- WSJT-X mit „Fake It“ verstellt die Frequenz unmittelbar vor und nach dem Senden. Änderungen während des Sendens müssen danach nachgeholt werden.

**FTDX10:** CAT über den Enhanced COM Port, 38400, 8N2. `TX1;`/`TX0;`, `PC005`–`PC100`, Menüs lesen mit `EX010113` (SSB MOD SOURCE, 1 = REAR), `EX010114` (REAR SELECT, 1 = USB), `EX020116` (PC KEYING, 3 = DTR), `EX030116` (Sendezeitbegrenzung). Außer dem Sendefilter (`EX010112`, `EX010212`, `EX010414`, nur wenn der Regler in AetherSDR bewegt wird) liest das Programm Menüs nur, es verstellt nichts. Einen HF-Wasserfall gibt das Gerät über CAT nach bisherigem Kenntnisstand nicht heraus.

**SDRplay:** Strukturen über feste Offsets, mit dem C-Compiler aus den Headern 3.15 bestimmt (`sdrplay/api_windows.go`). Ein Gerät je Prozess. Übersteuerungsmeldungen müssen bestätigt werden, aber nicht aus dem Callback.

**SunSDR2 PRO** (aus solsdr und ArtemisSDR, nicht selbst gemessen):

- Eigener Absenderport für Befehle muss 50001 sein, Datenport 50002 in beide Richtungen.
- Jedes Empfangspaket wird mit einem Stillepaket (0xFE) beantwortet, sonst endet der Strom nach rund 8 s.
- Rate über Index in Byte 56 und 58 des Pakets 0x01 (3 = 312,5 kS/s); Byte 54 = Zahl der Empfänger.
- 24 Bit, little endian, **Q vor I**. Frequenz in 0,1 Hz: erst 0x09, dann 0x08.
- Senden immer mit 39062,5 S/s, 200 Werte je 5,12 ms, Opcode 0xFD, egal welche Empfangsrate.
- Reihenfolge: Frequenz → 0x20 (Byte 18 = 0) → 0x17 Leistung → 0x06 = 1. Ende: 0x06 = 0 → 0x20 (Byte 18 = 1).
- 0x24 nicht anfassen: 0 kann den Sender stumm schalten.
- Während des Sendens kommt kein Empfang; `transmit()` speist Stille ein, damit die Audiouhr weiterläuft.
- 0x1D = 1 schaltet auf externe 10 MHz. Bei uns ab Werk 0 (`sunsdr-extref`).

**Go:** `simd`-Code in Methoden brachte den Compiler zum Absturz; deshalb stehen die Schleifen in freien Funktionen. `sound` weicht nie auf ein anderes Wiedergabegerät aus.

## 7. Bauen und prüfen

Gebaut mit Go 1.27.5. PowerShell im Projektordner:

```
$env:GOEXPERIMENT = "simd"
go vet ./...
go test ./...
powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version 2.2
```

`go test ./dsp` dauert etwa eine Minute. Eine vorhandene `sdr-nanny.conf` in `fertig\sdr-nanny` überschreibt es nicht.

Die Skripte in `test/` brauchen **Linux oder WSL** (Pseudo-Schnittstellen, 127.0.0.2), Python 3 mit numpy, `mic.py` zusätzlich ffmpeg mit libopus:

```
export GOEXPERIMENT=simd
go build -o sdr-nanny .
python3 test/ftdx10.py ./sdr-nanny
python3 test/icom.py   ./sdr-nanny
python3 test/mic.py    ./sdr-nanny
python3 test/nanny.py  ./sdr-nanny
python3 test/sunsdr.py ./sdr-nanny
python3 test/sunsdr_tx.py ./sdr-nanny
python3 test/owrx.py  ./sdr-nanny http://server:8073   # echter Server, z. B. von receiverbook.de
./sdr-nanny -sim &     # für die beiden folgenden, 30 s warten
python3 test/client.py; python3 test/kiwi.py
```

Unter Linux läuft das Programm nur mit `-sim` und dem SunSDR; die USB-Treiber gibt es nur für Windows.

Ports: TCP 4992, UDP 4991 bis 4993, TCP 8073 (Statusseite, RX888), 4994 (echtes FlexRadio), 8064 bis 8072 (Web-888 der anderen Empfänger und Transceiver), 8074 ff. (OpenWebRX), 8063 (OpenWebRX für Mithörer, der gerade gewählte Empfänger), UDP 50001 und 50002 (SunSDR, einstellbar). Das Flex-Protokoll kennt kein Passwort: nie ins Internet öffnen, nur über VPN.

Vorschlag für den Anfang: `git init`, alles einchecken, `fertig/` ausnehmen.

## 8. Referenzquellen

Nicht im ZIP, bei Bedarf klonen. In Klammern der gelesene Stand.

- https://github.com/aethersdr/AetherSDR (283a311) – maßgeblich für das Verhalten des Clients; `src/core/backends/flex`, `src/models`, `src/core/AudioEngine.cpp`, `src/core/TciServer.cpp`
- https://github.com/nigelfenton/Aether-gate (82f19a7) – Vorlage der Flex-Nachbildung
- https://github.com/jfrancis42/solsdr (a811e1a) – SunSDR2 PRO, `ARTEMISSDR.md`, `solsdr/tx_session.py`, `solsdr/mock_radio.py`
- https://github.com/kk68/ArtemisSDR (63869a4) und https://github.com/kk68/ArtemisSDR-NXT (2fa88ac) – SunSDR2 DX; NXT baut auf AetherSDR auf
- https://github.com/srcejon/sdrplayapi (4d83f83) – SDRplay-Header; https://github.com/msiner/sdrplay-go (890c259)
- https://github.com/ka9q/ka9q-radio (4a4bb64), https://github.com/ringof/rx888-tools (7c2eee6), https://github.com/ringof/rx888-firmware (f97f213), https://github.com/ik1xpv/ExtIO_sddc (331b35c) – RX888
- https://github.com/luarvique/openwebrx (2753bcf) – OpenWebRX
- https://github.com/faide/goxiph (da6c86d) – Opus-Decoder
- https://rigpix.com/yaesu/ftdx10_cat_manual.pdf – CAT-Handbuch

**Lizenz:** SDR-Nanny steht unter GPL-3.0-or-later. solsdr steht unter **GPL-2.0-only**, das passt nicht zusammen: nur Protokollfakten übernehmen, keinen Code. Herkunft steht in `NOTICE.md`.
