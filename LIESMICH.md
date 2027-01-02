# SDR-Nanny – deine Funkgeräte als ein FlexRadio für AetherSDR

> **Nur Software.** Ein Programm für den PC. Es arbeitet mit den Empfängern und Transceivern, die du schon hast.

**Einmal einrichten, immer benutzen.** Du richtest AetherSDR ein einziges Mal ein. Welchen Empfänger oder Transceiver du heute nutzen willst, schaltest du vorher in SDR-Nanny ein, dann funkst du los. Für AetherSDR bleibt es immer dasselbe FlexRadio:

- **Kein Umlernen:** dasselbe Fenster, dieselben Knöpfe, dieselben Einstellungen, egal welches Gerät dranhängt.
- **Keine Konfigurations-Hölle:** Ein neues Gerät stellst du einmal in SDR-Nanny ein, nicht in AetherSDR.
- **Keine Sammlung von SDR-Programmen:** ein Programm zum Funken statt eines eigenen für jedes Gerät.

Ein Programm, eine Einstellungsdatei, ein Radio: AetherSDR sieht ein FlexRadio namens „SDR-Nanny“. Dahinter stecken deine Geräte. Du wählst sie in AetherSDR als Antenne:

| Gerät | in AetherSDR |
|---|---|
| RX888 mk2 | RX-Antenne „RX888“, ganze Kurzwelle auf einmal |
| Airspy HF+, Airspy HF+ Discovery | RX-Antennen „AIRSPYHF“ und „DISCOVERY“, 660 kHz am Stück, bis 31 MHz |
| KiwiSDR und Web-888 im Internet | je eine RX-Antenne mit dem Namen des Ortes, auf der Weltkarte ausgesucht |
| SDRplay am HF-Abgriff des FTDX10 | RX-Antenne „FTDX10“, 6 MHz am Stück |
| FTDX10 | TX-Antenne „FTDX10“ |
| Icom IC-7300, IC-7110, IC-7610, IC-7760, IC-7851, IC-7800 | TX-Antennen „IC7300“, „IC7110“, „IC7610“, „IC7760“, „IC7851“, „IC7800“; auf Wunsch auch RX-Antennen mit demselben Namen (Ton und Wasserfall des Geräts), sonst Empfang über einen der anderen Empfänger |
| SunSDR2 PRO (LAN) | RX-Antenne „SUNSDR“, 300 kHz am Stück, bis 6 m; TX-Antenne „SUNSDR“ |

Jeder Slice hat seine eigene RX-Antenne, alle laufen gemischt im selben Fenster. Schaltest du ein Gerät aus, verschwindet seine Antenne und die Slices weichen auf die andere aus; kommt es wieder, kehren sie zurück.

## Einrichten

1. ZIP entpacken und `sdr-nanny.exe` starten. Alle Dateien müssen im selben Ordner bleiben, am besten in einem eigenen wie `C:\sdr-nanny`: In „Dokumente“ und auf dem Desktop kann der Ransomware-Schutz von Windows das Speichern verhindern. Fragt die Windows-Firewall, den Zugriff für **private Netzwerke** erlauben. Warnt SmartScreen: „Weitere Informationen“ → „Trotzdem ausführen“ (das Programm ist nicht signiert).
2. Auf der Seite „Geräte“ einschalten, was du hast, und „Speichern und neu starten“ drücken. Nur eingeschaltete Geräte werden gesucht und haben eine Seite unter „Einstellungen“; FTDX10 und Icom brauchen dort noch ihre COM-Schnittstelle. Gespeichert wird in `sdr-nanny.conf` neben dem Programm; die Datei lässt sich weiterhin auch mit dem Editor ändern, deine Kommentare bleiben erhalten.
   **Update von einer älteren Version:** Der RX888 ist nicht mehr von selbst eingeschaltet. Wer ihn benutzt und keine Zeile `rx888 = true` hat, schaltet ihn einmal ein. Alle anderen eingetragenen Geräte bleiben an.
3. In AetherSDR das Radio „SDR-Nanny“ auswählen.

Das Fenster startet den Funkteil `sdr-nanny-engine.exe` unsichtbar mit und beendet ihn beim Schließen; die Geräte gehen dabei auf Empfang, auch wenn das Fenster abstürzt. Die folgenden Abschnitte nennen die Einstellungen so, wie sie in `sdr-nanny.conf` heißen; im Fenster stehen dieselben mit deutschem Namen. Die alte Statusseite im Browser gibt es weiter unter http://localhost:8073, sie öffnet sich nicht mehr von selbst.

**Updates:** SDR-Nanny sucht kurz nach dem Start und dann alle 6 Stunden auf https://dm5xx.hamradioland.de/sdr-nanny/ nach einer neuen Fassung, prüft ihre Unterschrift und spielt sie ein: wenn eine Minute lang kein Programm verbunden war, oder beim Beenden. Es startet dann neu, deine `sdr-nanny.conf` bleibt unverändert. Unter „Einstellungen → Allgemein“ lässt sich das auf „nur melden“ oder „nicht suchen“ stellen (`update = auto`, `melden` oder `aus`). Die vorige Fassung liegt bis zum nächsten Update im Ordner `update\old`.

Von einem anderen Rechner im Netz geht es genauso. Über das Internet nur mit VPN: Das Protokoll kennt kein Passwort, die Ports dürfen nicht offen im Internet stehen. Ports: TCP 4992, UDP 4991 bis 4993, TCP 8064 bis 8073, für ein echtes FlexRadio dazu TCP 4994, für dessen Mithörer TCP 8063.

**RX888:** an eine USB-3-Buchse. Läuft er schon mit HDSDR oder SDR Console über den Cypress-Treiber, ist nichts zu tun. Meldet die Übersicht einen fehlenden Treiber: [Zadig](https://zadig.akeo.ie/) starten, „Options → List All Devices“, das Gerät mit der USB-ID **04B4 00F3** wählen, Treiber WinUSB installieren; danach dasselbe für die neue ID **04B4 00F1**. Unbedingt auf die ID achten: Zadig ersetzt den Treiber des gewählten Geräts.

**Airspy HF+ und HF+ Discovery** (noch nie an einem echten Gerät erprobt): einschalten und anstecken. SDR# und andere Programme müssen geschlossen sein. Das Fenster von 660 kHz folgt Slice und Panadapter; Slices außerhalb sind so lange stumm. VHF wird nicht benutzt. Die Pegel sind nicht geeicht (`discovery-trim`). Stecken mehrere, gehört die Seriennummer dazu (`discovery-serial`).

**SDRplay:** die SDRplay-API 3.15 von sdrplay.com installieren; SDRuno und SDRconnect müssen geschlossen sein. Unterstützt sind RSPduo (ein Tuner), RSP1, RSP1A, RSP1B, RSP2, RSP2pro, RSPdx und RSPdx-R2, immer einer davon; am RSPdx heißen die Eingänge A, B und C. Den Eingang von RSPduo und RSP2 wählt `sdrplay-ant` (A, B oder HiZ). Das 6-MHz-Fenster springt beim Bandwechsel mit; Slices auf anderen Bändern sind über diese Antenne so lange stumm. Die Pegel sind nicht geeicht (`sdrplay-trim`).

**SunSDR2 PRO, Antennen und Frequenz:** Die beiden Kurzwellenbuchsen erscheinen in AetherSDR als Antennen `SUNSDR-1` und `SUNSDR-2`; umgeschaltet wird immer das ganze Gerät, also für alle Slices. Gesendet wird immer über die Buchse aus `sunsdr-ant`, die beim Start auch für den Empfang gilt. Liegen alle Sender um denselben Anteil daneben, mit `sunsdr-ppm` ausgleichen: Erscheint ein Sender auf 9,600 MHz um 100 Hz zu hoch, sind das 100 / 9,6 = 10,4 ppm, einzutragen als `-10.4`.

**SunSDR2 PRO:** `sunsdr = auto` genügt, wenn er im selben Netz hängt. ExpertSDR muss geschlossen sein, beide zugleich geht nicht. SDR-Nanny weckt das Gerät, schaltet es ein und beim Beenden wieder ab. Das Empfangsfenster ist 300 kHz breit und folgt Slice und Panadapter; Slices außerhalb sind so lange stumm. Der RF-Gain-Regler schaltet Abschwächer und Vorverstärker in Stufen (-20, -10, 0, +10 dB). Die Pegel sind nicht geeicht (`sunsdr-trim`). Das Protokoll ist nicht vom Hersteller veröffentlicht, sondern von Funkamateuren entschlüsselt. Der SunSDR2 DX wird nicht unterstützt. Sind die Netzwerk-Ports am Gerät geändert (ab Werk UDP 50001 und 50002), dieselben bei `sunsdr-port` und `sunsdr-data-port` eintragen; SDR-Nanny benutzt sie auf beiden Seiten. Über ein VPN (z. B. WireGuard) die IP-Adresse des Geräts statt `auto` eintragen, denn die Suche kommt dort nicht durch. Es braucht etwa 16 Mbit/s, und immer nur ein Programm auf einem Rechner darf das Gerät benutzen. **Über ein VPN nicht senden:** Reißt die Verbindung dabei ab, kann SDR-Nanny das Gerät erst nach dem Neuverbinden auf Empfang schalten.

## Senden mit dem FTDX10

Der FTDX10 folgt dem Slice, der in AetherSDR das TX trägt. Frequenz und Betriebsart laufen in beide Richtungen, auch wenn du am Gerät drehst. Die Sendeleistung stellst du ebenfalls in AetherSDR.

Nach `ftdx10-tx = true` und dem Neustart geht:

- **SSB, AM, FM:** mit dem Mikrofon am PC, auch aus der Ferne (`ftdx10-audio`).
- **Digimodes:** unter Windows über den TCI-Server von AetherSDR (Port 50001). In WSJT-X (Improved oder ab 3.x) als Rig „Expert Electronics (TCI)“ wählen und TCI-Audio einschalten. Audio, Frequenz und PTT laufen darüber, Soundkarten sind nicht einzustellen. `ftdx10-audio` muss auch dafür gesetzt sein.
- **Einpegeln (FTDX10):** RF Power einstellen, „Pwr“ in WSJT-X aufdrehen, in der Übersicht von SDR-Nanny „Einpegeln“ drücken und dann in WSJT-X „Tune“ einschalten. Das Programm sucht in höchstens 15 Sekunden den Audio-Pegel mit der vollen Leistung und merkt ihn sich. Spricht vorher die ALC an, bleibt es darunter. Es sendet nie von selbst; bei zu hohem SWR beendet es die Sendung. Du kannst es beliebig oft wiederholen. Mit dem Regler „Audio-Pegel“ darüber regelst du von Hand nach (Pfeiltasten: 0,1 dB), auch dieser Wert wird gespeichert.
- **SWR-Schutz (FTDX10, SunSDR):** Liegt das SWR länger als etwa eine halbe Sekunde über `swr-limit` (ab Werk 3), beendet das Programm die Sendung und sperrt das Senden, bis du es in der Übersicht mit „Senden wieder freigeben“ erlaubst. Der Antennentuner darf auch gesperrt abstimmen. 0 schaltet den Schutz aus. Er ersetzt nicht die Schutzschaltung des Geräts; wer am Gerät selbst sendet, den unterbricht er nicht.
- **CW:** Text und Makros aus AetherSDR oder eine Taste am PC (`ftdx10-cw`).

### Einstellungen am FTDX10

| Menü | Punkt | Wert |
|---|---|---|
| RADIO SETTING → MODE SSB | SSB MOD SOURCE | REAR |
| RADIO SETTING → MODE SSB | REAR SELECT | USB |
| RADIO SETTING → MODE PSK/DATA | DATA MOD SOURCE, REAR SELECT | REAR, USB |
| CW SETTING → MODE CW | PC KEYING | DTR |
| OPERATION SETTING → GENERAL | TX TIME OUT TIMER | z. B. 5 Minuten |

Das Programm liest die SSB-, CW- und Zeit-Einstellung und zeigt in der Übersicht, was nicht passt. Es verstellt nichts. Mit REAR ist das Mikrofon am Gerät in SSB abgeschaltet.

### Vor dem ersten Senden

- **Empfänger schützen:** RX888 und SDRplay vertragen keine Sendeleistung. Ihre Antennen müssen beim Senden sicher abgetrennt sein.
- An der Dummy-Load mit kleiner Leistung anfangen. `ftdx10-audio-gain` und RPORT GAIN so weit verringern, dass die ALC im erlaubten Bereich bleibt. Die USB-Soundkarte des FTDX10 verzerrt sonst.

Vor jedem Tasten liest das Programm Frequenz und Betriebsart am FTDX10 nach und sendet nur, wenn sie zum Slice passen. Ist am Gerät SPLIT oder TX CLAR an oder sendet es mit VFO-B, bleibt das Senden gesperrt; die Karte in der Übersicht nennt den Grund. Für Split nimmst du in AetherSDR einen zweiten Slice, für einen kleinen Versatz XIT.

Die Regler „Low Cut“ und „High Cut“ in AetherSDR stellen den Sendefilter des FTDX10 (Menü TX BPF SEL): fünf feste Breiten von 50–3050 bis 400–2600 Hz, getrennt für SSB, AM und Digimodes. Das ist die einzige Menü-Einstellung, die das Programm verstellt, und nur, wenn du den Regler bewegst.

Auf Empfang schaltet das Programm von selbst, wenn die Sendedauer `ftdx10-tx-limit` überschritten ist, AetherSDR sich trennt oder 4 s verstummt, und beim Beenden. Stürzt der PC ab, kann nur das Gerät sich noch abschalten; deshalb den TX TIME OUT TIMER einschalten.

## Senden mit Icom

**Noch nie an einem echten Gerät erprobt**, nur an einem nachgebauten. Eingebunden sind sie wie der FTDX10: Das Gerät folgt dem Slice, der das TX trägt, wenn dort seine TX-Antenne gewählt ist, und der Slice folgt dem Drehknopf. Wasserfall und Ton des Icom selbst: siehe nächster Abschnitt. `ic7300 = COM…` bindet das Gerät ein, `ic7300-tx = true` gibt das Senden frei (entsprechend `ic7110…`, `ic7610…`, `ic7760…`, `ic7851…` und `ic7800…`). Die Leistung ist in Prozent.

Beim **IC-7110** stammen alle Angaben aus Icoms vorläufiger Anleitung, das Gerät ist noch nicht im Handel; eingebunden ist es bis 74,8 MHz, 2 m und 70 cm nicht. Auch eine Relaisablage (DUP) sperrt dort das Senden, gemeldet als „SPLIT ist an“. Beim **IC-7760** hängt der PC am USB-Anschluss des Bedienteils. **IC-7851** und **IC-7800** gehen auch über das Netzwerk, siehe unten.

| Einstellung am Gerät | alle außer IC-7800 | IC-7800 |
|---|---|---|
| Anschluss | USB | RS-232 (`RS-232C Function` auf CI-V) oder REMOTE über CI-V-Adapter |
| USB SEND | **OFF** | – |
| MOD-Eingang für DATA OFF und DATA (IC-7610, IC-7760, IC-7851: DATA1) | USB | ACC oder S/P DIF, Ton über eine eigene Soundkarte |
| USB Keying (CW) | wie `…-cw`, z. B. DTR (IC-7851: USB1 DTR) | – (`…-cw` braucht eine eigene Schnittstelle an der Tastenbuchse) |
| Time-Out Timer | z. B. 5 Minuten | – |
| SPLIT | aus | aus |

Das Programm liest (außer beim IC-7800) diese Einstellungen und zeigt in der Übersicht, was nicht passt. Es verstellt sie nicht. Vor jedem Tasten liest es Frequenz und Betriebsart am Gerät nach und sendet nur, wenn sie zum Slice passen. Bei SPLIT, ΔTX oder gewähltem Zweitempfänger (SUB) verweigert es das Senden; beim IC-7800 selbst darauf achten, sein Handbuch nennt für diese Abfragen keine Befehle. Reißt die Verbindung beim Senden ab, schaltet das Programm das Gerät nach dem Wiederverbinden zuerst auf Empfang. Bis dahin kann nur der Time-Out Timer des Geräts das Senden beenden. Vor dem ersten Senden gilt dasselbe wie beim FTDX10: Empfänger sicher abtrennen, an der Dummy-Load mit kleiner Leistung anfangen.

## Empfangen mit dem Icom selbst

**Auch das ist noch nie an einem echten Gerät erprobt.** `ic7300-rx = <Aufnahmegerät>` macht den Icom zusätzlich zur RX-Antenne „IC7300“ (bei den anderen entsprechend, z. B. `ic7610-rx`). Das Aufnahmegerät ist die USB-Soundkarte des Icom; ihren Namen zeigt „Audiogeraete anzeigen.bat“ unter „Aufnahme“. Ein anderer Empfänger ist dann nicht nötig.

| Einstellung (alle außer IC-7800) | Wert |
|---|---|
| CI-V USB Port (nicht bei IC-7110 und IC-7760) | Unlink from [REMOTE] |
| CI-V-Baudrate für USB | 115200, dazu `ic7300-rate = 115200` |
| AF/IF-Ausgang zu USB | AF, Pegel nicht 0 |

- **Nur eine Frequenz:** Das Gerät folgt dem Slice mit dem TX, wenn der über den Icom sendet, sonst dem aktiven Slice auf seiner RX-Antenne. Weitere Slices auf dieser Antenne sind stumm, wenn sie nicht auf derselben Frequenz stehen.
- **Wasserfall:** höchstens 1 MHz breit, um die Frequenz des Geräts. Das Programm schaltet dafür das Spektrum am Gerät ein und stellt dessen Spanne passend zum Panadapter, solange es im CENTER-Modus läuft. Beim Beenden schaltet es die Datenausgabe wieder ab, die Spanne bleibt. Der IC-7800 liefert nach unserem Kenntnisstand keine Spektrumdaten, dort bleibt der Wasserfall leer.
- **Pegel:** Das S-Meter kommt vom Gerät. Die Höhe des Wasserfalls ist geschätzt, denn das Gerät schickt nur ein Bild; `ic7300-trim` verschiebt beides.
- **Ton:** Filter, NR, Notch, AGC und Squelch in AetherSDR wirken zusätzlich zu denen des Geräts. Der Störaustaster (NB) und RIT in AetherSDR wirken nicht, dafür die Bedienung am Gerät benutzen. Beim Senden ist die Antenne stumm.
- **IC-7800:** Er hat keine USB-Soundkarte. Ohne Netzwerk bei `ic7800-rx` die Soundkarte angeben, an der sein NF-Ausgang hängt.

## IC-7851 und IC-7800 über das Netzwerk

**Noch nie an einem echten Gerät erprobt**, nur an einem nachgebauten. Beide haben einen Netzwerk-Server eingebaut (der IC-7800 ab Firmware 3.00). Statt USB oder RS-232 genügt dann das Netzwerkkabel: Steuerung, Empfangston und Sende-Audio laufen darüber, beim IC-7851 auch der Wasserfall. Das Gerät ist damit immer auch RX-Antenne. Beide Geräte können gleichzeitig laufen.

```
ic7851-lan          = 192.168.1.50   # IP-Adresse des Geräts
ic7851-lan-user     = nanny          # wie im Gerät unter Network User
ic7851-lan-password = geheim         # steht lesbar in dieser Datei
```

Beim IC-7800 entsprechend `ic7800-lan…`. Schnittstelle, CI-V-Rate und Soundkarten (`…-rx`, `…-audio`) gelten dann nicht. Senden muss wie sonst mit `ic7851-tx = true` freigegeben werden.

| Einstellung am Gerät (Set-Menü „Others“ und „Level“) | IC-7851 | IC-7800 |
|---|---|---|
| Network Control | ON | ON |
| Network User und Kennwort | eintragen | eintragen |
| UDP-Ports | 50001 bis 50003 lassen | 50001 bis 50003 lassen |
| Höchste Abtastrate für Empfangston und für Modulation | – | beide auf **48 kHz** (ab Werk 16 und 8 kHz) |
| Sende-Audio aus dem Netzwerk | – | ON |
| MOD-Eingang für DATA OFF und DATA1 | LAN | LAN |
| AF/IF-Ausgang zum LAN | AF | – |
| Time-Out Timer | z. B. 5 Minuten | z. B. 5 Minuten |

- **Danach das Gerät neu starten**, vorher gelten die Netzwerkeinstellungen nicht.
- **Nur ein Programm:** Solange SDR-Nanny verbunden ist, kommt kein anderes (RS-BA1, wfview, AetherSDR direkt) ans Gerät, und umgekehrt.
- **CW:** Über das Netzwerk gibt es keine Tastleitung. `…-cw` braucht eine eigene Schnittstelle an der Tastenbuchse, sonst geht CW nur mit der Taste am Gerät.
- **Fällt das Netzwerk beim Senden aus**, erreicht kein Befehl mehr das Gerät. Dann beendet nur sein Time-Out Timer das Senden, deshalb unbedingt einschalten.
- **Nur im eigenen Netz benutzen:** Kennwort und Ton sind nicht verschlüsselt, das Kennwort ist nur verschleiert.

## Senden mit dem SunSDR2 PRO

**Noch nie an einem echten Gerät erprobt**, nur an einem nachgebauten. Ab Werk ist es gesperrt; `sunsdr-tx = true` und ein Neustart schalten es frei. Danach gehen SSB, AM, FM, Digimodes und CW wie beim FTDX10, ohne Soundkarte und ohne Einstellungen am Gerät. Der SunSDR sendet auf dem Slice, der in AetherSDR das TX trägt, wenn dort die TX-Antenne „SUNSDR“ gewählt ist.

Vor dem ersten Senden:

- **Nur an der Dummy-Load** anfangen, mit kleiner Leistung und dem Netzschalter in Reichweite. Ob das Gerät von selbst auf Empfang geht, wenn der PC beim Senden abstürzt oder das Netzwerk ausfällt, ist unbekannt.
- **Endstufe abstecken:** Beim Senden schaltet immer auch der PTT-Ausgang auf der Rückseite.
- **Bandgrenzen selbst einhalten:** Weder das Gerät noch SDR-Nanny verhindert das Senden außerhalb der Amateurbänder.
- RX888 und SDRplay müssen auch hier beim Senden sicher abgetrennt sein.

Die Leistung stellst du in AetherSDR, in Prozent der Höchstleistung (etwa 6 W auf 160 m bis 17 W auf 10 m), `sunsdr-power` gilt nur beim Start. Zeigt ein Wattmeter andere Watt als AetherSDR, gleicht `sunsdr-power-trim` die Anzeige aus (in dB, 16,2 W statt 19 W sind `-0.7`). Auf der Karte des Senders in der Übersicht stehen nur Regler, die AetherSDR nicht hat: Drive (SunSDR) oder Audio-Pegel (FTDX10, Icom); das „i“ erklärt sie. „Zuordnung der Regler“ zeigt, was du in AetherSDR bedienst, was auf der Karte und was ohne Funktion ist. **TUNE** sendet höchstens 15 s einen Träger mit der Tune Power, **ATU** startet den Tuner in FTDX10 und Icom. Beides zuerst an der Dummy-Load versuchen. VOX ist mit Absicht aus. **Drive** ist die Aussteuerung: 100 % wie bei ExpertSDR, bei Digimodes unabhängig vom Pegel aus WSJT-X. Dadurch kommt jetzt deutlich mehr Leistung heraus als bis Fassung 3.4.4, also zuerst mit wenig Prozent an der Dummy-Load messen. Eine neue Frequenz gilt erst ab dem nächsten Tastendruck. Auf Empfang schaltet das Programm nach `sunsdr-tx-limit` Sekunden, wenn AetherSDR sich trennt oder 4 s verstummt, und beim Beenden. Meldet es „bestätigt das Ende der Sendung nicht“, sofort am Gerät nachsehen.

## Was in AetherSDR geht und was nicht

Die Seite „AetherSDR“ zeigt die Bedienfelder von AetherSDR und streicht für das gewählte Gerät rot durch, was dort nicht geht. Abgedunkelt ist, was zum anderen Gerät gehört, bei einem Empfänger also alles zum Senden. Zeigt die Maus auf einen Regler, steht dort warum; darunter ist dasselbe als Liste. Die Schalter, die kein Gerät hat (NRL, ANFL, ANFT, XIT, WNB …), springen in AetherSDR von selbst zurück.

**Neues AetherSDR:** Du kannst es jederzeit aktualisieren. Ist es neuer als das hier geprüfte, steht das oben im Fenster, und SDR-Nanny sucht sofort nach einer passenden Fassung. Benutzt AetherSDR etwas, das SDR-Nanny nicht kennt, steht es auf derselben Seite und im Protokoll.

## Über das Internet hören, mit dem eigenen Gerät senden

1. Weltkarte: einen KiwiSDR oder Web-888 wählen, „Als RX-Antenne hinzufügen“, dann „Speichern und neu starten“.
2. Einstellungen des Senders: „Senden erlauben“ einschalten, beim FTDX10 und Icom auch „Sende-Audio“ (für CW „CW-Tastung“).
3. In AetherSDR im Slice als RX-Antenne den Namen des Empfängers wählen, als TX-Antenne den Sender, und TX einschalten.

Der Sender folgt Frequenz und Betriebsart des Slices. Beim Senden ist der Ton stumm, du hörst dich also nicht über den fernen Empfänger. Der Ton von dort kommt über das Internet verzögert, das stört vor allem bei schnellem Wechsel zwischen Hören und Senden. OpenWebRX geht nicht auf diesem Weg, sondern über den Eintrag als Web-888 in AetherSDR (nächster Abschnitt). Die alten „WebSDR“-Seiten (websdr.org) lassen sich nicht einbinden, dort bleibt nur der Browser. Ob das Senden mit einem fernen Empfänger in einem Contest zählt, sagen dessen Regeln.

## Mit anderen Empfängern mischen

- **Echtes FlexRadio:** AetherSDR mit dem Flex verbinden und SDR-Nanny als RX-Antenne vom Typ „Web-888“ hinzufügen (IP dieses Rechners), dann im Slice als RX-Antenne wählen. Jeder Empfänger hat seinen Port: RX888 8073, SDRplay 8072, Airspy HF+ 8071, Discovery 8070, SunSDR 8069, IC7300 8068, IC7110 8067, IC7610 8066, IC7760 8065, IC7851 8064 (die Icom nur mit eingetragenem `-rx`-Aufnahmegerät); er steht auch in der Übersicht. Gesendet wird mit dem Flex, AetherSDR schaltet den Empfänger dabei stumm. Den Eingang des Empfängers schützt das nicht. Der Ton hat 12 kHz Abtastrate. SDRplay und Airspy sehen nur einen Ausschnitt (beim Airspy 660 kHz): Er folgt dem Slice, den du zuletzt abgestimmt hast; Slices außerhalb sind still und der Rest des Wasserfalls leer.
- **Transceiver als Web-888:** Der Transceiver folgt dem, der dort zuletzt abgestimmt hat, solange ihn kein Slice von SDR-Nanny braucht. Ein Icom hat nur einen Empfänger: Wer eine andere Frequenz hört als die am Gerät, hört nichts, und der Wasserfall zeigt nur den Ausschnitt um diese Frequenz. Gesendet wird auf diesem Weg nicht.
- **FlexRadio durchreichen** (`flexradio = auto` oder die IP-Adresse): Das FlexRadio erscheint in AetherSDR als zweites Radio „… via SDR-Nanny“ und kann dort alles, was es direkt kann. Befehle und Daten gehen unverändert durch, auch Senden; es gelten nur die Grenzen des Geräts, stelle dort also die Sendezeitbegrenzung ein. Verschwindet AetherSDR beim Senden, schaltet SDR-Nanny das FlexRadio auf Empfang. Geprüft an einem Emulator (FLEX-6600, Firmware 4.3), noch nicht an einem echten Gerät. Die eigenen Empfänger kommen dort vorerst weiter als „Web-888“ dazu. `flexradio-record = true` schreibt das Gespräch ohne Rufzeichen, Seriennummer und Adressen nach `%LocalAppData%\SDR-Nanny` (höchstens 20 MB je Verbindung, die letzten 10 bleiben); bitte vor dem Weitergeben trotzdem ansehen.
- **OpenWebRX für Mithörer** (`openwebrx-server = true`, unter „Einstellungen“, Allgemein): Andere hören mit, im Browser unter `http://IP-dieses-Rechners:8063` oder mit einem Programm für OpenWebRX. Ein Port für alle Geräte: Zu hören ist immer der Empfänger, der gerade in AetherSDR gewählt ist, auch das durchgereichte FlexRadio. Die Hörer sehen den Ausschnitt des Panadapters (eigene Empfänger bis knapp 1 MHz, FlexRadio bis 192 kHz) und stellen darin jeder seine eigene Frequenz ein; verschiebst du das Panadapter, wandern sie mit. Ein Icom hört nur eine Frequenz, dort hören alle dasselbe. Ist kein AetherSDR verbunden, dürfen die Hörer bei SDRplay, Airspy, SunSDR und Icom das Band wählen, und beim Icom stellt der letzte das Gerät ein; RX888, Empfänger aus dem Internet und FlexRadio sind dann still. Sobald AetherSDR wieder da ist, hat es Vorrang. Senden kann darüber niemand. Sind AetherSDR an SDR-Nanny und am durchgereichten FlexRadio gleichzeitig verbunden, geht der eigene Empfänger vor. Beim FlexRadio ist, solange jemand zuhört, ein DAX-IQ-Kanal belegt; einen, den AetherSDR oder eine andere Station benutzt, nimmt SDR-Nanny nicht weg, und der Pegel ist in dB unter Vollaussteuerung angegeben, nicht in dBm. Es gibt kein Passwort: nur im eigenen Netz oder über VPN. Port und Zahl der Hörer: `openwebrx-server-port`, `openwebrx-server-users`. Die alten Namen `flexradio-bridge…` gelten weiter. Geprüft an Simulatoren, noch nicht an echten Geräten.
- **Mithörer hören das Senden** (`listen-along`, eingeschaltet): Wer über Web-888 oder OpenWebRX auf deiner Sendefrequenz mithört, hört auch deine Sendung: Sprache vom PC-Mikrofon, Digimodes und CW aus AetherSDR, etwa eine Zehntelsekunde später. Beim FTDX10 mit SDRplay hört man so über den Port des SDRplay (8072) beide Seiten, beim SunSDR und den Icom über deren Port, beim durchgereichten FlexRadio über 8063 (OpenWebRX, dort auch jeder andere gerade gewählte Empfänger). Ein Mikrofon oder eine Taste direkt am Funkgerät und im FlexRadio gespeicherte CW-Makros kennt SDR-Nanny nicht; dann bleibt es, wie es ohne diese Funktion wäre. Es ist der Ton auf dem Weg zum Sender, nicht das ausgesendete Signal. In deinem AetherSDR hörst du dich dadurch nicht. Abschalten: „Einstellungen“, Allgemein.
- **OpenWebRX:** auf der Weltkarte wählen oder `openwebrx = http://adresse:port` eintragen und in AetherSDR als „Web-888“ mit der IP dieses Rechners hinzufügen; der Empfänger erscheint als Web-888 auf Port 8074. Er deckt nur das Band ab, das sein Betreiber eingestellt hat.

Das Fenster ist immer dunkel; die Seiten stehen oben in der Kopfzeile.

## Weltkarte: Empfänger im Internet

Die Seite „Weltkarte“ zeigt die öffentlichen KiwiSDR, Web-888 und OpenWebRX. Die Listen kommen aus dem Internet (rx.linkfanel.net für die KiwiSDR, rx-888.com, receiverbook.de), werden nur geladen, solange die Seite offen ist, und dann alle 15 Minuten erneuert. Ziehen und Mausrad bewegen die Karte, Zahlen stehen für mehrere Empfänger, die Suche findet Ort, Name und Antenne.

**Eigener Empfänger:** Steht er nicht auf der Karte, unten rechts Adresse und Port eintippen (`192.168.1.50:8073`, ohne Port gilt 8073) und „Kiwi / Web-888“ oder „OpenWebRX“ drücken.

- **KiwiSDR und Web-888** werden mit „Als RX-Antenne hinzufügen“ und „Speichern und neu starten“ zu RX-Antennen im Radio (`kiwi = NAME@http://adresse:port`, höchstens 8). In AetherSDR ist nichts einzutragen.
- **Nur eine Frequenz je Empfänger**, wie beim Icom: Weitere Slices auf derselben Antenne sind stumm, wenn sie woanders stehen.
- Ein Platz beim Betreiber wird nur belegt, solange ein Slice dort zuhört. Ist alles besetzt oder die Zeitgrenze erreicht, steht es in der Übersicht, und das Programm versucht es später wieder.
- **Graue Empfänger:** Der Betreiber erlaubt nur den Browser oder sagt nichts dazu. Dann bleibt „Im Browser öffnen“. Die Liste der Web-888 nennt diese Angabe nicht, dort zeigt es sich erst beim Verbinden. Empfänger mit Passwort gehen nicht.

## Ausprobieren ohne Geräte

„Test ohne Geraete.bat“ erzeugt künstliche Signale, zum Beispiel Träger auf 14,074 MHz (-73 dBm), CW auf 14,025 MHz und einen AM-Sender auf 6,070 MHz.

## Wenn etwas nicht geht

| Anzeige | Abhilfe |
|---|---|
| „Noch kein Empfänger eingeschaltet“ | auf der Seite „Geräte“ einen einschalten oder auf der Weltkarte einen wählen |
| „airspyhf.dll … fehlt“ | alle Dateien des ZIP müssen im selben Ordner liegen |
| Radio fehlt in AetherSDR | Es erscheint erst, wenn mindestens ein Empfänger da ist. Danach Firewall prüfen. |
| „hängt nur an USB 2“ oder „nur … % der Daten angekommen“ | andere USB-3-Buchse, kürzeres Kabel, kein passiver Hub |
| „Rechner zu langsam“ | weniger Panadapter öffnen; `sdr-nanny-engine -bench` zeigt die Reserve |
| „Wiedergabegerät … nicht gefunden“ | Namen mit „Audiogeraete anzeigen.bat“ nachsehen und bei `ftdx10-audio` eintragen |
| „Aufnahmegerät … nicht gefunden“ | Namen mit „Audiogeraete anzeigen.bat“ nachsehen und bei `ic7300-rx` eintragen |
| „UDP-Port 4991 … belegt“ | SDR-Nanny läuft schon, oder ein anderes Programm benutzt den Port |
| Wandler übersteuert | Verstärkung verringern, RF-Gain in AetherSDR oder in der Übersicht |

## Was nicht geht

- **Eigenes Signal im Panorama:** Beim Senden liegt das eigene Signal als Kurve über dem Empfang. Kommt der Ton oder die Taste vom PC (AetherSDR, WSJT-X), ist es das gesendete Audio, nicht das echte HF-Signal. Tastest du am FTDX10 selbst, ist es nur angedeutet: in CW eine Linie, sonst eine Fläche in Breite des Sendefilters, die Höhe folgt der Leistung.
- Leistung und SWR in AetherSDR gibt es beim SunSDR und beim FTDX10 (dort Näherungswerte aus seinen Anzeigen), bei Icom bitte am Gerät ablesen. Die ALC-Anzeige gibt es nur beim FTDX10; sie zeigt Prozent der ALC-Zone am Gerät, in CW hält die Leistung kurz den Spitzenwert, die dB-Zahlen darunter gelten nicht. VOX gibt es nicht.
- **Spiegelempfang am RX888:** Starke Signale zwischen 30,7 und etwa 60 MHz erscheinen gespiegelt im Kurzwellenbereich. Abhilfe: 30-MHz-Tiefpass oder `rx888-6m = true`.
- DAX-IQ, TNF-Notches, NRL/NRS/RNN/NRF und APF im „Radio“. NB, NR und ANF arbeiten, die Filter von AetherSDR selbst ebenfalls.
- SmartLink. Über das Internet geht es mit einem VPN.

**Stand der Prüfung:** Alles ist gegen nachgebaute Geräte und einen nachgebauten AetherSDR-Client geprüft, noch nichts an echten Geräten. Nur OpenWebRX, KiwiSDR und Web-888 liefen schon mit echten Servern im Internet.

## Selbst übersetzen

Der Funkteil braucht Go 1.27, das Fenster (`app/`) Qt 6, CMake und Ninja aus MSYS2 (UCRT64: `qt6-base`, `cmake`, `ninja`, `gcc` und `libusb` für den Airspy HF+):

```
powershell -ExecutionPolicy Bypass -File packaging\build.ps1 -Version 3.0
```

Die Prüfskripte in `test` laufen unter Linux, wo das Programm nur mit `-sim` arbeitet: `nanny.py` (alles zusammen, CW), `ftdx10.py` (CAT, Senden), `icom.py` (CI-V, Senden, CW), `mic.py` (Mikrofon, Digimodes, SDRplay), `sunsdr.py` und `sunsdr_tx.py` (SunSDR2 PRO, Empfang und Senden), `owrx.py` (braucht die Adresse eines echten OpenWebRX-Servers), `client.py` und `kiwi.py` gegen ein laufendes `sdr-nanny -sim`.

Lizenz: GPL-3.0-or-later, Quellen und Urheber in NOTICE.md.
