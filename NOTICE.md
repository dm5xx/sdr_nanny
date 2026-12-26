# Herkunft und Lizenzen

SDR-Nanny steht unter der GNU GPL, Version 3 oder neuer (LICENSE).

- **Aether-gate**, © 2026 Nigel Fenton (G0JKN), GPL-3.0-or-later, https://github.com/nigelfenton/Aether-gate – Vorlage für die FlexRadio-Emulation (Ablauf, Paketaufbau).
- **AetherSDR**, GPL-3.0, https://github.com/aethersdr/AetherSDR – maßgeblich dafür, welche Befehle gesendet und wie Status und Pakete dekodiert werden; Messkurve der Wasserfallrate; Bilder seiner Bedienfelder in `app/aether.png`.
- **rx888-tools** und **rx888-firmware**, © David Goncalves (W1EUJ) u. a., MIT, https://github.com/ringof – USB-Protokoll des RX888 mk2.
- **ka9q-radio**, © Phil Karn (KA9Q), GPL-3.0, https://github.com/ka9q/ka9q-radio – Verstärkungskennlinie und Pegelkalibrierung; aus diesem Repository stammt die beiliegende Firmware-Datei.
- **ExtIO_sddc**, © Oscar Steila (IK1XPV), MIT, https://github.com/ik1xpv/ExtIO_sddc – Ablauf der Aufrufe des Cypress-Treibers unter Windows.
- **ArtemisSDR**, K0KOZ, https://github.com/kk68/ArtemisSDR, und **solsdr**, Jeff Francis (N0GQ), https://github.com/jfrancis42/solsdr – ihre Entschlüsselung des Netzwerkprotokolls des SunSDR2 (Paketaufbau, Befehle, Einschaltfolge). Der Code in `sunsdr` ist neu geschrieben.
- **OpenWebRX**, © Jakob Ketterl u. a., AGPL-3.0, https://github.com/jketterl/openwebrx – nur Protokollkenntnisse (Nachrichten, Kompression) für den Anschluss an seine Server und für den eigenen OpenWebRX-Port; kein Code übernommen, auch die Browserseite ist eigen.
- **goxiph**, © 2026 the goxiph authors, BSD-3-Clause, https://github.com/faide/goxiph (da6c86d) – Opus-Decoder in `internal/xiph`, unverändert bis auf die Paketnamen; Lizenz und Herkunft in `internal/xiph/LICENSE` und `internal/xiph/NOTICE`.
- **Qt 6**, © The Qt Company Ltd. und andere, LGPL-3.0, https://www.qt.io – Fenster. Qt und die Bibliotheken, die es braucht, liegen unverändert als DLL bei (Pakete von MSYS2, https://packages.msys2.org, dort auch die Quelltexte); Lizenzen im Ordner `Lizenzen`.
- **airspyhf 1.8.2**, © Youssef Touil, Ian Gilmour u. a., BSD-3-Clause, https://github.com/airspy/airspyhf (2e2bf92) – Bibliothek für Airspy HF+ in `app/airspyhf`, unverändert; liegt als `airspyhf.dll` bei.
- **libusb**, LGPL-2.1-or-later, https://libusb.info – liegt unverändert als DLL bei (Paket von MSYS2).
- **Natural Earth**, gemeinfrei, https://www.naturalearthdata.com – Ländergrenzen und Namen der Weltkarte (`app/world.bin`, erzeugt mit `tools/gen_map.py`).
- **Listen der Empfänger im Internet**, zur Laufzeit geladen, nicht enthalten: http://rx.linkfanel.net (Spiegel der Liste von kiwisdr.com, Pierre Ynard), https://www.rx-888.com, https://www.receiverbook.de.
- **SDRplay API 3.15** – nur Schnittstellenbeschreibung (Aufrufe, Speicherlayout); die Bibliothek selbst liegt nicht bei und wird vom Benutzer installiert.

## Firmware (firmware/rx888.img)

Die Datei ist W1EUJ_0.1.0_FX3.img (SHA-256 f1c682293c5cb1714b75e8b8cfad0e6cfe86b5f83b987082d425404dc56e4a06). Sie läuft nicht auf dem Computer, sondern im Cypress FX3 des RX888, und wird unverändert dorthin übertragen. Der Anwendungsteil steht unter der MIT-Lizenz (© 2017-2020 Oscar Steila, © 2024-2026 David Goncalves); darin eingebunden sind Bibliotheken des Cypress-FX3-SDK und ThreadX unter deren eigenen Bedingungen, die nur die Benutzung mit einem Cypress-Baustein erlauben. Mit `-firmware` lässt sich eine andere Datei verwenden.

FlexRadio, SmartSDR und FLEX-6700R sind Marken der FlexRadio Systems. Dieses Projekt steht in keiner Verbindung zu FlexRadio oder zu AetherSDR.
