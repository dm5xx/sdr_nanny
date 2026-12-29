package flex

import (
	"log"
	"slices"
	"strings"
)

// What AetherSDR's controls do with the devices behind this program, for the table and the pictures in the window.
// app/aether.json names every control in the pictures (tools/aether_shots.py makes both from a real AetherSDR);
// TestAetherControls fails for a control that nobody has decided on here, e.g. after a new release.

// AetherVersion is the release of AetherSDR this program has been checked against (tools/aether_check.py).
const AetherVersion = "26.12.4"

// Where a control works.
const (
	InAether  = iota // in AetherSDR
	OnCard           // on the card in the window
	Nowhere          // no function at this device
	Elsewhere        // belongs to the other half, e.g. the transmitter's controls at a receiver
)

// MappingInfo tells what a control of AetherSDR does at a device.
type MappingInfo struct {
	Control, Effect string
	Where           int
	Marks           []string `json:",omitempty"` // its places in app/aether.json; "x/a*" means all that begin so
}

// Reception is how a device receives.
type Reception int

const (
	NoReception      Reception = iota
	Samples                    // a tuner: everything is computed here
	OwnReceiver                // a transceiver's own receiver: audio only
	InternetReceiver           // KiwiSDR and Web-888
)

// ReceiveMappings are the controls for receiving.
func ReceiveMappings(r Reception) (l []MappingInfo) {
	add := func(where int, control, effect string, marks ...string) {
		l = append(l, MappingInfo{control, effect, where, marks})
	}
	add(InAether, "Slices, Band, Antenne", "neue Slices, Bandwahl, Empfänger als RX-Antenne",
		"menu/Add receive slice", "menu/Band panel", "menu/Antenna panel", "rx/RX antenna", "vfo/RX antenna", "bar/Band stack panel", "bar/Add Panadapter",
		"rx/A", "rx/B", "rx/C", "rx/D", "rx/E", "rx/F", "rx/G", "rx/H")
	add(InAether, "Anzeige", "Panadapter und Wasserfall", "menu/Display panel")
	add(InAether, "Frequenz, Betriebsart, Filter", "auch Schrittweite und Sperre", "rx/VFO lock", "rx/Step size*", "rx/Operating mode", "rx/1.8K", "rx/2.1K", "rx/2.4K",
		"rx/2.7K", "rx/2.9K", "rx/3.3K", "vfo/Mode settings", "vfo/DSP settings", "vfo/X/RIT settings")
	add(InAether, "Lautstärke, Balance, Stumm", "je Slice", "rx/AF gain", "rx/Audio pan", "rx/Slice audio mute", "vfo/Audio settings")
	if r == OwnReceiver {
		add(InAether, "AGC, Squelch", "zusätzlich zu denen des Geräts", "rx/AGC*", "rx/Squelch*")
	} else {
		add(InAether, "AGC, Squelch", "je Slice", "rx/AGC*", "rx/Squelch*")
	}
	add(InAether, "NR, ANF", "Rauschminderung und Pfeiftonfilter von SDR-Nanny", "vfo/Noise reduction", "vfo/Auto notch filter")
	add(InAether, "DAX, AetherRX, AetherTX, Texterkennung", "macht AetherSDR selbst, unabhängig vom Gerät", "menu/DAX panel", "vfo/DAX settings", "vfo/AetherRX", "vfo/AetherTX", "bar/Speech-to-text*")
	if r == Samples {
		add(InAether, "NB", "Störaustaster von SDR-Nanny", "vfo/Noise blanker")
		add(InAether, "RF Gain", "Verstärkung vor dem Wandler, auch auf der Karte in der Übersicht")
	} else {
		why := "bitte am Gerät einstellen"
		if r == InternetReceiver {
			why = "stellt der Betreiber des Empfängers ein"
		}
		add(Nowhere, "NB", "braucht die Abtastwerte des Empfängers, hier kommt nur Ton an", "vfo/Noise blanker")
		add(Nowhere, "RF Gain", why)
	}
	if r == OwnReceiver {
		add(Nowhere, "RIT", "der Empfänger folgt immer der Slice-Frequenz", "rx/RIT*")
	} else {
		add(InAether, "RIT", "verstimmt nur den Empfang", "rx/RIT*")
	}
	add(Nowhere, "NRL, ANFL, ANFT, Advanced DSP", "Rechenverfahren im Flex selbst; NR und ANF benutzen oder die Filter in AetherRX",
		"vfo/Leaky LMS noise reduction", "vfo/LMS notch filter", "vfo/FFT notch filter", "vfo/Advanced DSP", "vfo/DSP parameter reset target", "vfo/Reset DSP parameters")
	add(Nowhere, "WNB, APF, DAX-IQ, Diversity", "gibt es nur im Flex")
	add(Nowhere, "TNF", "Kerbfilter gibt es nicht; ANF unterdrückt Pfeiftöne von selbst", "menu/Add tracking notch filter", "bar/Tracking notch filters")
	add(InAether, "Automatische AGC-Schwelle", "SDR-Nanny stellt sie dicht über das Rauschen und führt sie nach; der Schieber schaltet zurück auf Hand", "rx/Auto AGC-T")
	add(Nowhere, "Memory", "die Speicher liegen sonst im Flex, SDR-Nanny hat keine", "menu/Memory panel")
	add(Nowhere, "RX-Equalizer", "der Equalizer sitzt im Flex; stattdessen den in AetherRX benutzen", "eq/RX equalizer")
	return
}

// Offer is what a transmitter has.
type Offer struct {
	Rig      Rig      // may be one without a connection: only its abilities count
	Controls []string // names of the Mapper it answers to
	Mic      bool     // takes audio from the computer
	Own      bool     // its own receiver is in use, too
}

func (o Offer) has(name string) bool { return slices.Contains(o.Controls, name) }

// TransmitMappings are the controls for transmitting.
func TransmitMappings(o Offer) (l []MappingInfo) {
	add := func(where int, control, effect string, marks ...string) {
		l = append(l, MappingInfo{control, effect, where, marks})
	}
	// try is for a control the radio may lack; without a name of its own effect it is e.
	try := func(control, name string, marks ...string) {
		e := ""
		if m, ok := o.Rig.(Mapper); ok {
			e = m.Effect(name)
		}
		if o.has(name) {
			add(InAether, control, e, marks...)
		} else {
			add(Nowhere, control, "hat dieses Gerät nicht oder wird nicht abgefragt", marks...)
		}
	}
	_, driver := o.Rig.(Driver)
	_, tuner := o.Rig.(AutoTuner)
	_, watts := o.Rig.(Wattmeter)
	add(InAether, "TX, MOX, Split", "Sender wählen und tasten; Split mit einem zweiten Slice", "rx/TX slice selector", "vfo/TX slice selector", "rx/TX antenna", "vfo/TX antenna", "vfo/Split mode", "tx/MOX transmit")
	add(InAether, "RF Power", "Leistungseinstellung des Geräts", "tx/RF power")
	if o.Mic {
		e := "Pegel des Mikrofons am PC, regelt AetherSDR selbst"
		if o.has(MicLevel) {
			e += "; mit der Auswahl MIC die Mikrofonverstärkung am Gerät"
		}
		add(InAether, "Mic Level", e, "pcw/Microphone source", "pcw/Microphone gain")
		add(InAether, "DAX", "Ton aus WSJT-X und anderen Programmen", "pcw/DAX digital audio")
	} else {
		try("Mic Level", MicLevel, "pcw/Microphone source", "pcw/Microphone gain")
		add(Nowhere, "DAX", "erst mit eingestelltem Sende-Audio", "pcw/DAX digital audio")
	}
	try("PROC", Proc, "pcw/Speech processor", "pcw/Processor level")
	try("MON", Monitor, "pcw/TX monitor", "pcw/Monitor volume")
	try("TX-Filter", FilterLow, "phone/TX low cut*", "phone/TX high cut*")
	add(InAether, "CW Speed, Pitch, Delay, CWX", "Tastgeber von SDR-Nanny", "bar/CW keyer")
	add(InAether, "TUNE", "Träger mit der Tune Power, höchstens 15 s; in CW mit der Taste, sonst als Ton über den Audioweg", "tx/Tune", "tx/Tune power")
	if tuner {
		add(InAether, "ATU", "startet den Tuner im Gerät; ob er eine Anpassung gefunden hat, zeigt nur das Gerät", "tx/ATU tune")
	} else {
		add(Nowhere, "ATU", "das Gerät hat keinen Tuner", "tx/ATU tune")
	}
	if watts {
		add(InAether, "SWR- und Leistungsanzeige", "Messwerte des Geräts", "tx/Forward power gauge", "tx/SWR gauge")
	} else {
		add(Nowhere, "SWR- und Leistungsanzeige", "bitte am Gerät ablesen", "tx/Forward power gauge", "tx/SWR gauge")
	}
	if _, ok := o.Rig.(ALCMeter); ok {
		add(InAether, "ALC-Anzeige", "Ausschlag des ALC-Instruments am Gerät: links kein, rechts voller Ausschlag, die dB-Zahlen gelten nicht", "pcw/ALC gauge*")
	} else {
		add(Nowhere, "ALC-Anzeige", "wird nicht gemessen, bitte am Gerät ablesen", "pcw/ALC gauge*")
	}
	add(Nowhere, "Kompressionsanzeige", "wird nicht gemessen", "pcw/Compression gauge")
	if o.Own {
		add(InAether, "XIT", "verstimmt nur das Senden; nicht möglich, wenn der Slice auch mit diesem Gerät empfängt, dafür Split benutzen", "rx/XIT*")
	} else {
		add(InAether, "XIT", "verstimmt nur das Senden", "rx/XIT*")
	}
	add(Nowhere, "VOX", "mit Absicht aus: Das Gerät würde ohne Zeitgrenze und Frequenzprüfung senden", "phone/VOX*")
	add(Nowhere, "DEXP, AM Carrier", "gibt es am Gerät nicht als Fernsteuerbefehl", "phone/AM carrier level", "phone/Downward expander", "phone/DEXP threshold")
	add(Nowhere, "Mic Boost, Bias, ACC", "Schalter der Mikrofonbuchse eines Flex", "pcw/Accessory mic input")
	add(Nowhere, "TX-Equalizer", "der Equalizer sitzt im Flex; stattdessen den in AetherTX benutzen", "eq/TX equalizer", "eq/Equalizer enable", "eq/Reset equalizer bands", "eq/EQ *")
	add(Nowhere, "Profile, ATU-Speicher", "liegen sonst im Flex", "tx/TX profile", "tx/ATU memories", "pcw/Microphone profile")
	add(Nowhere, "DVK, Vollduplex", "Sprachspeicher und gleichzeitiger Empfang gibt es nur im Flex", "bar/Digital Voice Keyer", "bar/Full duplex")
	if driver {
		add(OnCard, "Drive", "Aussteuerung des Signals, bei Digimodes unabhängig vom Pegel aus WSJT-X")
	} else if o.Mic {
		add(OnCard, "Audio-Pegel", "Ton zum Gerät, vor allem für Digimodes: so weit zurücknehmen, dass die ALC nicht anspricht")
	}
	return
}

// DeviceMappings is the whole picture for one device: a nil transmitter or no reception leaves that half to another device.
func DeviceMappings(r Reception, tx *Offer) []MappingInfo {
	other := func(l []MappingInfo, why string) []MappingInfo {
		var marks []string
		for _, m := range l {
			marks = append(marks, m.Marks...)
		}
		return []MappingInfo{{"Übrige Regler", why, Elsewhere, marks}}
	}
	var l []MappingInfo
	if r == NoReception {
		l = other(ReceiveMappings(Samples), "Empfang: richtet sich nach dem Empfänger, der im Slice als RX-Antenne gewählt ist")
	} else {
		l = ReceiveMappings(r)
	}
	if tx == nil {
		return append(l, other(TransmitMappings(Offer{}), "Senden: das Gerät ist nur Empfänger, gesendet wird mit der TX-Antenne des Slices")...)
	}
	o := *tx
	o.Own = r == OwnReceiver
	return append(l, TransmitMappings(o)...)
}

// lack is the true state of a switch nobody here has.
type lack struct {
	key, value string // as AetherSDR reads it: some switches are written under another name
	flash      bool   // its button goes back only when the value changes, so the wish has to be reported first
}

// lacking are the switches of a slice or panadapter that AetherSDR offers for a Flex and nobody here has. Echoing them, as
// everything else unknown, would show them as working.
var lacking = map[string]lack{
	"nrl": {"nrl", "0", false}, "lms_nr": {"nrl", "0", false}, "nrs": {"nrs", "0", false}, "speex_nr": {"nrs", "0", false},
	"rnn": {"rnn", "0", false}, "rnnoise": {"rnn", "0", false}, "nrf": {"nrf", "0", false},
	"anfl": {"anfl", "0", false}, "lms_anf": {"anfl", "0", false}, "anft": {"anft", "0", false}, "apf": {"apf", "0", false},
	"wnb": {"wnb", "0", true}, "record": {"record", "0", true}, "play": {"play", "disabled", false},
	"diversity": {"diversity", "0", false}, "esc": {"esc", "0", false},
}

// echoed are the settings of slices and panadapters that AetherSDR 26.12.4 writes and that may simply be returned: they
// have no effect of their own, or belong to a switch in lacking. The rest is reported as new.
var echoed = strings.Fields(`lock step step_list rtty_shift digu_offset digl_offset qsk post_demod_low post_demod_high
	fm_tone_mode fm_tone_value fm_deviation fm_repeater_offset_freq repeater_offset_dir tx_offset_freq dfm_pre_de_emphasis
	nrl_level nrs_level nrf_level anfl_level apf_level lms_nr_level speex_nr_level lms_anf_level wnb_level esc_gain esc_phase_shift
	diversity_index loopa loopb daxiq_channel weighted_average noise_floor_position noise_floor_position_enable pan_position pan_position_enable
	auto_black_level slice_auto_center autopan n1mm_spectrum_enable gfx_index`)

// verbs are the first words of all commands AetherSDR 26.12.4 has; those without a case in command do nothing here.
var verbs = strings.Fields(`amplifier antenna apd atu audio client cw cwx dax daxiq display dvk eq file filt gps info interlock
	keepalive license memory meter mic mixer ntp ping profile radio slice spot stream sub tnf transmit tuner turf usb_cable wan
	waveform xmit xvtr c`)

// strange notes something AetherSDR asks for that this program has never heard of; the caller holds Server.mu.
func (s *Server) strange(what string) {
	if !safe(strings.ReplaceAll(what, " ", "_")) || slices.Contains(s.unknown, what) || len(s.unknown) >= 50 {
		return
	}
	s.unknown = append(s.unknown, what)
	log.Printf("[flex] AetherSDR benutzt etwas Neues, das SDR-Nanny nicht kennt: %q", what)
}
