package settings

import (
	"strings"

	"rx888flex/airspyhf"
	"rx888flex/rig"
)

// Kind says how a field is edited.
type Kind int

const (
	Text   Kind = iota // free text or number
	Switch             // on or off
	Choice             // one of Options
	Serial             // a COM port of this computer
	Output             // a playback device
	Input              // a recording device
	Secret             // a password
)

// Option is one entry of a Choice.
type Option struct{ Value, Label string }

// Field is one option of the program. Key is its name in sdr-nanny.conf.
type Field struct {
	Key, Label, Help, Unit string
	Kind                   Kind
	Options                []Option
	Transmit               bool // allows transmitting
}

// Group is one device or topic.
type Group struct {
	Title, Note string
	Maker       string // groups the devices in the window; those of one maker follow each other
	Switch      string // the option that switches the device on; empty: not a device
	Connection  string // the option that used to do so, and still does without a switch
	Fields      []Field
}

func opts(v ...string) (o []Option) {
	for _, x := range v {
		value, label, ok := strings.Cut(x, "|")
		if !ok {
			label = value
		}
		o = append(o, Option{value, label})
	}
	return
}

const txNote = "Vor dem ersten Senden: Empfänger sicher von der Antenne trennen, an der Dummy-Load mit kleiner Leistung anfangen."

// Groups lists everything the window can set.
func Groups() []Group {
	g := []Group{
		{Title: "RX888", Maker: "RX888", Switch: "rx888", Note: "RX888 mk2 an USB 3: die ganze Kurzwelle auf einmal.", Fields: []Field{
			{Key: "rx888-gain", Label: "Verstärkung beim Start", Unit: "dB", Help: "-30 bis 34 oder auto. Im Betrieb stellst du sie in der Übersicht."},
			{Key: "rx888-6m", Label: "Empfang bis 60 MHz", Kind: Switch, Help: "Doppelte Abtastrate und doppelte Rechenlast."},
			{Key: "rx888-trim", Label: "Pegelkorrektur", Unit: "dB", Help: "Verschiebt S-Meter und Panadapter."},
			{Key: "rx888-ppm", Label: "Frequenzkorrektur", Unit: "ppm", Help: "Positiv, wenn der Takt zu schnell läuft."},
			{Key: "rx888-dither", Label: "Dither des A/D-Wandlers", Kind: Switch},
			{Key: "rx888-bias", Label: "Fernspeisung (Bias-T)", Kind: Switch, Help: "Legt Gleichspannung auf den HF-Eingang. Nur einschalten, wenn dort eine aktive Antenne hängt."},
			{Key: "rx888-firmware", Label: "Andere Firmware-Datei", Help: "Leer: die eingebaute."},
		}},
		{Title: "SDRplay", Maker: "SDRplay", Switch: "sdrplay-on", Connection: "sdrplay", Note: "Alle RSP von RSP1 bis RSPdx-R2, an eigener Antenne oder am HF-Abgriff des FTDX10. Von mehreren angesteckten läuft einer. Braucht die SDRplay-API 3.15.", Fields: []Field{
			{Key: "sdrplay", Label: "Gerät", Kind: Text, Options: opts("|automatisch", "duo|RSPduo", "rsp1|RSP1 / RSP1A / RSP1B", "rsp2|RSP2 / RSP2pro", "dx|RSPdx / RSPdx-R2"), Help: "Oder die Seriennummer."},
			{Key: "sdrplay-ant", Label: "Eingang (RSPduo, RSP2, RSPdx)", Kind: Choice, Options: opts("A|A (50 Ohm)", "B|B (50 Ohm)", "HiZ|HiZ (RSPduo, RSP2)", "C|C (RSPdx)")},
			{Key: "sdrplay-gain", Label: "Verstärkung beim Start", Unit: "dB", Help: "-40 bis 40 oder auto."},
			{Key: "sdrplay-trim", Label: "Pegelkorrektur", Unit: "dB"},
			{Key: "sdrplay-ppm", Label: "Frequenzkorrektur", Unit: "ppm"},
		}},
	}
	for _, m := range airspyhf.Models {
		g = append(g, Group{Title: m.Name, Maker: "Airspy", Switch: m.Key, Note: "An USB, 9 kHz bis 31 MHz, 660 kHz davon auf einmal. Noch nie an einem echten Gerät erprobt.", Fields: []Field{
			{Key: m.Key + "-serial", Label: "Seriennummer", Help: "Nur nötig, wenn mehrere angesteckt sind. Leer: das Modell entscheidet."},
			{Key: m.Key + "-gain", Label: "Verstärkung beim Start", Unit: "dB", Help: "-48 bis 6 in Schritten von 6 oder auto. Über 0 mit Vorverstärker."},
			{Key: m.Key + "-trim", Label: "Pegelkorrektur", Unit: "dB", Help: "Verschiebt S-Meter und Panadapter."},
			{Key: m.Key + "-ppm", Label: "Frequenzkorrektur", Unit: "ppm"},
		}})
	}
	g = append(g, []Group{
		{Title: "FlexRadio", Maker: "FlexRadio", Switch: "flexradio-on", Connection: "flexradio", Note: "Ein echtes FlexRadio. Es erscheint in AetherSDR als zweites Radio „… via SDR-Nanny“, mit allem, was es kann. Gesendet wird damit wie direkt am Gerät; es gelten nur dessen eigene Grenzen.", Fields: []Field{
			{Key: "flexradio", Label: "Gerät", Kind: Text, Options: opts("auto|automatisch suchen"), Help: "Oder die IP-Adresse des FlexRadio."},
			{Key: "flexradio-port", Label: "TCP-Port für AetherSDR", Help: "Muss ein anderer sein als der von SDR-Nanny selbst."},
			{Key: "flexradio-record", Label: "Gespräch aufzeichnen", Kind: Switch, Help: "Für die Weiterentwicklung: Befehle und Antworten ohne Rufzeichen, Seriennummer und Adressen, unter %LocalAppData%\\SDR-Nanny."},
		}},
		{Title: "FTDX10", Maker: "Yaesu", Switch: "ftdx10-on", Connection: "ftdx10", Note: "Folgt dem Slice, der in AetherSDR das TX trägt. " + txNote, Fields: []Field{
			{Key: "ftdx10", Label: "CAT-Schnittstelle", Kind: Serial, Help: "Der „Enhanced COM Port“ aus dem Geräte-Manager."},
			{Key: "ftdx10-cat-rate", Label: "CAT-Rate", Kind: Choice, Options: opts("4800", "9600", "19200", "38400", "115200"), Help: "Wie im Menü des FTDX10."},
			{Key: "ftdx10-tx", Label: "Senden erlauben", Kind: Switch, Transmit: true, Help: "Aus: Das Gerät folgt nur."},
			{Key: "ftdx10-tx-limit", Label: "Längste Sendedauer", Unit: "s", Help: "5 bis 600. Danach schaltet das Programm auf Empfang."},
			{Key: "ftdx10-audio", Label: "Sende-Audio", Kind: Output, Help: "Für SSB und Digimodes: die USB-Soundkarte des FTDX10."},
			{Key: "ftdx10-audio-gain", Label: "Pegel des Sende-Audios", Unit: "dB"},
			{Key: "ftdx10-cw", Label: "CW-Tastung", Kind: Serial, Help: "Der „Standard COM Port“ aus dem Geräte-Manager."},
		}},
		{Title: "SunSDR2 PRO", Maker: "Expert Electronics", Switch: "sunsdr-on", Connection: "sunsdr", Note: "Im Netzwerk, ExpertSDR muss geschlossen sein. " + txNote, Fields: []Field{
			{Key: "sunsdr", Label: "Gerät", Kind: Text, Options: opts("|automatisch suchen"), Help: "Oder die IP-Adresse des Geräts."},
			{Key: "sunsdr-port", Label: "Port für Befehle", Help: "UDP, ab Werk 50001. Nur ändern, wenn er am Gerät geändert ist."},
			{Key: "sunsdr-data-port", Label: "Port für Daten", Help: "UDP, ab Werk 50002."},
			{Key: "sunsdr-ant", Label: "Antennenbuchse", Kind: Choice, Options: opts("1", "2"), Help: "Zum Senden immer diese. Zum Empfang beim Start, danach in AetherSDR SUNSDR-1 oder SUNSDR-2 wählen."},
			{Key: "sunsdr-ppm", Label: "Frequenzkorrektur", Unit: "ppm", Help: "Positiv, wenn der Takt zu schnell läuft, also Sender zu tief erscheinen."},
			{Key: "sunsdr-gain", Label: "Abschwächer/Vorverstärker", Unit: "dB", Kind: Choice, Options: opts("-20", "-10", "0", "10")},
			{Key: "sunsdr-trim", Label: "Pegelkorrektur", Unit: "dB"},
			{Key: "sunsdr-extref", Label: "Externe 10-MHz-Referenz", Kind: Switch, Help: "Nur einschalten, wenn sie angeschlossen ist."},
			{Key: "sunsdr-tx", Label: "Senden erlauben", Kind: Switch, Transmit: true, Help: "Noch nie an einem echten Gerät erprobt. Endstufe abstecken."},
			{Key: "sunsdr-tx-limit", Label: "Längste Sendedauer", Unit: "s", Help: "5 bis 600. Danach schaltet das Programm auf Empfang."},
			{Key: "sunsdr-power", Label: "Sendeleistung beim Start", Unit: "%", Help: "Einstellung der Endstufe. Danach regelt sie AetherSDR oder die Übersicht."},
			{Key: "sunsdr-power-trim", Label: "Korrektur der Leistungsanzeige", Unit: "dB", Help: "Ändert nur die angezeigten Watt, nicht die Sendeleistung. Zeigt ein Wattmeter 16,2 W und AetherSDR 19 W, sind das -0.7."},
			{Key: "sunsdr-drive", Label: "Drive beim Start", Unit: "%", Help: "Aussteuerung des Signals. 100 % wie ExpertSDR; bei Digimodes unabhängig vom Pegel aus WSJT-X und AetherSDR."},
			{Key: "sunsdr-audio-gain", Label: "Pegel des Mikrofons", Unit: "dB", Help: "Bei Digimodes ohne Wirkung, dort gilt nur Drive."},
		}},
	}...)
	for _, m := range rig.IcomModels {
		k := strings.ToLower(m.Name)
		cw := opts("|nicht benutzt")
		if m.HasUSBKey {
			cw = append(cw, opts("DTR|DTR der CI-V-Schnittstelle", "RTS|RTS der CI-V-Schnittstelle")...)
		}
		var lan []Field
		if m.HasLAN() {
			lan = []Field{
				{Key: k + "-lan", Label: "Im Netzwerk: IP-Adresse", Help: "Statt der CI-V-Schnittstelle: Steuerung und Ton über das Netzwerkkabel. Schnittstelle, CI-V-Rate und beide Soundkarten gelten dann nicht."},
				{Key: k + "-lan-user", Label: "Im Netzwerk: Benutzer", Help: "Wie im Gerät unter Network User eingetragen."},
				{Key: k + "-lan-password", Label: "Im Netzwerk: Kennwort", Kind: Secret, Help: "Steht lesbar in der sdr-nanny.conf auf diesem Rechner."},
			}
		}
		g = append(g, Group{Title: m.Name, Maker: "Icom", Switch: k + "-on", Connection: k, Note: "Noch nie an einem echten Gerät erprobt. " + txNote, Fields: append([]Field{
			{Key: k, Label: "CI-V-Schnittstelle", Kind: Serial},
			{Key: k + "-rate", Label: "CI-V-Rate", Kind: Choice, Options: opts("4800", "9600", "19200", "38400", "57600", "115200"), Help: "Wie im Gerätemenü."},
			{Key: k + "-addr", Label: "CI-V-Adresse", Help: "Hexadezimal. Leer: die Adresse ab Werk."},
			{Key: k + "-rx", Label: "Empfangston des Geräts", Kind: Input, Help: "Macht das Gerät auch zur RX-Antenne."},
			{Key: k + "-trim", Label: "Pegelkorrektur", Unit: "dB", Help: "Verschiebt S-Meter und Panadapter."},
			{Key: k + "-tx", Label: "Senden erlauben", Kind: Switch, Transmit: true, Help: "Aus: Das Gerät folgt nur."},
			{Key: k + "-tx-limit", Label: "Längste Sendedauer", Unit: "s", Help: "5 bis 600. Danach schaltet das Programm auf Empfang."},
			{Key: k + "-audio", Label: "Sende-Audio", Kind: Output, Help: "Für SSB und Digimodes: die Soundkarte, an der das Gerät hängt."},
			{Key: k + "-audio-gain", Label: "Pegel des Sende-Audios", Unit: "dB"},
			{Key: k + "-cw", Label: "CW-Tastung", Kind: Serial, Options: cw},
		}, lan...)})
	}
	return append(g, Group{Title: "Allgemein", Fields: []Field{
		{Key: "name", Label: "Name des Radios", Help: "So heißt es in AetherSDR."},
		{Key: "call", Label: "Rufzeichen", Help: "Meldet das Radio an AetherSDR."},
		{Key: "slices", Label: "Höchste Zahl der Slices", Kind: Choice, Options: opts("1", "2", "3", "4", "5", "6", "7", "8")},
		{Key: "kiwi", Label: "KiwiSDR und Web-888", Help: "RX-Antennen aus dem Internet: NAME@Adresse, mit Komma getrennt. Leichter geht es auf der Weltkarte."},
		{Key: "openwebrx", Label: "OpenWebRX-Empfänger", Help: "Adressen, mit Komma getrennt. Jeder erscheint als Web-888 ab Port 8074."},
		{Key: "openwebrx-server", Label: "Als OpenWebRX anbieten", Kind: Switch, Help: "Andere hören im Browser oder mit einem OpenWebRX-Programm mit: immer den Empfänger, der gerade in AetherSDR gewählt ist, jeder auf eigener Frequenz im Panadapter. Nur Empfang. Ohne Passwort: nicht ins Internet stellen."},
		{Key: "openwebrx-server-port", Label: "Port dafür", Help: "Im Browser: http://dieser-Rechner:8063"},
		{Key: "openwebrx-server-users", Label: "Höchstens Hörer", Help: "1 bis 16. Jeder kostet etwa 1 bis 3 % eines Prozessorkerns."},
		{Key: "announce", Label: "AetherSDR über VPN", Help: "IP-Adressen von Rechnern außerhalb des eigenen Netzes, mit Komma getrennt."},
		{Key: "ip", Label: "Nur diese eigene IP-Adresse", Help: "Leer: alle Netzwerke."},
		{Key: "port", Label: "TCP-Port für AetherSDR"},
		{Key: "web", Label: "Web-888 und Statusseite", Help: "Adresse und Port der Statusseite. Darüber benutzt AetherSDR an einem echten FlexRadio auch den RX888; SDRplay, Airspy HF+, Discovery und SunSDR liegen 1 bis 4 darunter, die Icom mit Wasserfall 5 bis 9."},
		{Key: "update", Label: "Neue Fassungen von SDR-Nanny", Kind: Choice, Options: opts("auto|laden und einspielen", "melden|nur melden", "aus|nicht suchen"),
			Help: "Eingespielt wird nur, wenn AetherSDR nicht verbunden ist, oder beim Beenden. Deine Einstellungen bleiben."},
		{Key: "listen-along", Label: "Mithörer hören das Senden", Kind: Switch, Help: "Wer über Web-888 oder OpenWebRX auf deiner Sendefrequenz mithört, hört auch deine Sprache, Digimodes und CW, soweit sie aus AetherSDR kommen. Ein Mikrofon oder eine Taste direkt am Funkgerät kennt SDR-Nanny nicht."},
		{Key: "swr-limit", Label: "SWR-Grenze beim Senden", Help: "1.5 bis 10, 0: aus. Ist das SWR länger als etwa eine halbe Sekunde höher, endet die Sendung, und das Senden bleibt gesperrt, bis du es in der Übersicht wieder freigibst. Für FTDX10 und SunSDR; der Antennentuner darf weiter abstimmen."},
		{Key: "workers", Label: "Rechen-Threads", Help: "0: automatisch."},
	}})
}
