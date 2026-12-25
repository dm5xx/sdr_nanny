package settings

import (
	"strings"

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
		{Title: "RX888", Note: "RX888 mk2 an USB 3: die ganze Kurzwelle auf einmal.", Fields: []Field{
			{Key: "rx888", Label: "RX888 benutzen", Kind: Switch, Help: "Fehlt das Gerät, sucht das Programm weiter."},
			{Key: "rx888-gain", Label: "Verstärkung beim Start", Unit: "dB", Help: "-30 bis 34 oder auto. Im Betrieb stellst du sie in der Übersicht."},
			{Key: "rx888-6m", Label: "Empfang bis 60 MHz", Kind: Switch, Help: "Doppelte Abtastrate und doppelte Rechenlast."},
			{Key: "rx888-trim", Label: "Pegelkorrektur", Unit: "dB", Help: "Verschiebt S-Meter und Panadapter."},
			{Key: "rx888-ppm", Label: "Frequenzkorrektur", Unit: "ppm", Help: "Positiv, wenn der Takt zu schnell läuft."},
			{Key: "rx888-dither", Label: "Dither des A/D-Wandlers", Kind: Switch},
			{Key: "rx888-bias", Label: "Fernspeisung (Bias-T)", Kind: Switch, Help: "Legt Gleichspannung auf den HF-Eingang. Nur einschalten, wenn dort eine aktive Antenne hängt."},
			{Key: "rx888-firmware", Label: "Andere Firmware-Datei", Help: "Leer: die eingebaute."},
		}},
		{Title: "SDRplay", Note: "RSPduo oder RSP1 am HF-Abgriff des FTDX10. Braucht die SDRplay-API 3.15.", Fields: []Field{
			{Key: "sdrplay", Label: "Gerät", Kind: Text, Options: opts("|nicht benutzt", "auto|automatisch", "duo|RSPduo", "rsp1|RSP1"), Help: "Oder die Seriennummer."},
			{Key: "sdrplay-ant", Label: "Eingang des RSPduo", Kind: Choice, Options: opts("A|A (50 Ohm)", "B|B (50 Ohm)", "HiZ|HiZ")},
			{Key: "sdrplay-gain", Label: "Verstärkung beim Start", Unit: "dB", Help: "-40 bis 40 oder auto."},
			{Key: "sdrplay-trim", Label: "Pegelkorrektur", Unit: "dB"},
			{Key: "sdrplay-ppm", Label: "Frequenzkorrektur", Unit: "ppm"},
		}},
		{Title: "FTDX10", Note: "Folgt dem Slice, der in AetherSDR das TX trägt. " + txNote, Fields: []Field{
			{Key: "ftdx10", Label: "CAT-Schnittstelle", Kind: Serial, Help: "Der „Enhanced COM Port“ aus dem Geräte-Manager."},
			{Key: "ftdx10-cat-rate", Label: "CAT-Rate", Kind: Choice, Options: opts("4800", "9600", "19200", "38400", "115200"), Help: "Wie im Menü des FTDX10."},
			{Key: "ftdx10-tx", Label: "Senden erlauben", Kind: Switch, Transmit: true, Help: "Aus: Das Gerät folgt nur."},
			{Key: "ftdx10-tx-limit", Label: "Längste Sendedauer", Unit: "s", Help: "5 bis 600. Danach schaltet das Programm auf Empfang."},
			{Key: "ftdx10-audio", Label: "Sende-Audio", Kind: Output, Help: "Für SSB und Digimodes: die USB-Soundkarte des FTDX10."},
			{Key: "ftdx10-audio-gain", Label: "Pegel des Sende-Audios", Unit: "dB"},
			{Key: "ftdx10-cw", Label: "CW-Tastung", Kind: Serial, Help: "Der „Standard COM Port“ aus dem Geräte-Manager."},
		}},
		{Title: "SunSDR2 PRO", Note: "Im Netzwerk, ExpertSDR muss geschlossen sein. " + txNote, Fields: []Field{
			{Key: "sunsdr", Label: "Gerät", Kind: Text, Options: opts("|nicht benutzt", "auto|automatisch suchen"), Help: "Oder die IP-Adresse des Geräts."},
			{Key: "sunsdr-gain", Label: "Abschwächer/Vorverstärker", Unit: "dB", Kind: Choice, Options: opts("-20", "-10", "0", "10")},
			{Key: "sunsdr-trim", Label: "Pegelkorrektur", Unit: "dB"},
			{Key: "sunsdr-extref", Label: "Externe 10-MHz-Referenz", Kind: Switch, Help: "Nur einschalten, wenn sie angeschlossen ist."},
			{Key: "sunsdr-tx", Label: "Senden erlauben", Kind: Switch, Transmit: true, Help: "Noch nie an einem echten Gerät erprobt. Endstufe abstecken."},
			{Key: "sunsdr-tx-limit", Label: "Längste Sendedauer", Unit: "s", Help: "5 bis 600. Danach schaltet das Programm auf Empfang."},
			{Key: "sunsdr-power", Label: "Sendeleistung beim Start", Unit: "%"},
			{Key: "sunsdr-audio-gain", Label: "Pegel des Sende-Audios", Unit: "dB"},
		}},
	}
	for _, m := range rig.IcomModels {
		k := strings.ToLower(m.Name)
		cw := opts("|nicht benutzt")
		if m.HasUSBKey {
			cw = append(cw, opts("DTR|DTR der CI-V-Schnittstelle", "RTS|RTS der CI-V-Schnittstelle")...)
		}
		g = append(g, Group{Title: m.Name, Note: "Noch nie an einem echten Gerät erprobt. " + txNote, Fields: []Field{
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
		}})
	}
	return append(g, Group{Title: "Allgemein", Fields: []Field{
		{Key: "name", Label: "Name des Radios", Help: "So heißt es in AetherSDR."},
		{Key: "call", Label: "Rufzeichen", Help: "Meldet das Radio an AetherSDR."},
		{Key: "slices", Label: "Höchste Zahl der Slices", Kind: Choice, Options: opts("1", "2", "3", "4", "5", "6", "7", "8")},
		{Key: "openwebrx", Label: "OpenWebRX-Empfänger", Help: "Adressen, mit Komma getrennt. Jeder erscheint als Web-888 ab Port 8074."},
		{Key: "announce", Label: "AetherSDR über VPN", Help: "IP-Adressen von Rechnern außerhalb des eigenen Netzes, mit Komma getrennt."},
		{Key: "ip", Label: "Nur diese eigene IP-Adresse", Help: "Leer: alle Netzwerke."},
		{Key: "port", Label: "TCP-Port für AetherSDR"},
		{Key: "web", Label: "Web-888 und Statusseite", Help: "Adresse und Port, über die ein echtes FlexRadio den RX888 mitbenutzt."},
		{Key: "workers", Label: "Rechen-Threads", Help: "0: automatisch."},
	}})
}
