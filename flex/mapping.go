package flex

import (
	"maps"
)

// A FlexRadio has controls that another radio has under another name, has in
// another way or lacks. Mapper is a Rig that offers some of them. What nobody
// offers is answered with the true state, so that the control in AetherSDR goes
// back instead of pretending. VOX stays
// refused: the radio would key itself without the time limit, the check of the
// frequency and the lock against a second transmitter.
type Mapper interface {
	Controls() map[string]int // known values by the names below; a control the radio lacks is missing
	SetControl(name string, v int)
	Effect(name string) string // what it does at this radio, for the user
}

// The names of the controls are those of "transmit set".
const (
	MicLevel   = "miclevel"                // percent
	Proc       = "speech_processor_enable" // 0, 1
	ProcLevel  = "speech_processor_level"  // 0 NOR, 1 DX, 2 DX+
	Monitor    = "mon"                     // 0, 1
	MonLevel   = "mon_gain_sb"             // percent
	FilterLow  = "filter_low"              // Hz
	FilterHigh = "filter_high"             // Hz
)

// mapped are the controls a Mapper may offer and what a radio without them reports:
// AetherSDR reads other names than it writes.
var mapped = []struct {
	set, get string
	none     int
}{{MicLevel, "mic_level", 0}, {Proc, Proc, 0}, {ProcLevel, ProcLevel, 0}, {Monitor, "sb_monitor", 0}, {MonLevel, MonLevel, 0},
	{FilterLow, "lo", 0}, {FilterHigh, "hi", 10000}}

// MappingInfo tells in the window what a control of AetherSDR does at a transmitter.
type MappingInfo struct {
	Control, Effect string
	Where           int // 0 works in AetherSDR, 1 is on the card in the window, 2 has no function here
}

// controls are the true values for one client; the caller holds Server.mu. pc: it
// uses the computer's microphone. AetherSDR then works its level itself and shows
// its own value, though it sends miclevel as well: applying that would count twice.
func (t *TRX) controls(pc bool) map[string]int {
	m := map[string]int{}
	if r, ok := t.rig.(Mapper); ok {
		maps.Copy(m, r.Controls())
	}
	if pc && t.mic != nil {
		delete(m, MicLevel)
	}
	return m
}

// control sets one; false if the radio lacks it. The caller holds Server.mu.
func (t *TRX) control(pc bool, name string, v int) bool {
	if _, ok := t.controls(pc)[name]; !ok {
		return false
	}
	t.rig.(Mapper).SetControl(name, v)
	return true
}

func (t *TRX) mappings() (l []MappingInfo) {
	have := t.controls(false)
	effect := func(name string) string {
		if r, ok := t.rig.(Mapper); ok {
			return r.Effect(name)
		}
		return ""
	}
	add := func(control string, works bool, e string) {
		where := 2
		if works {
			where = 0
		}
		l = append(l, MappingInfo{control, e, where})
	}
	try := func(control, name, e string) {
		if _, ok := have[name]; ok {
			add(control, true, e)
		} else {
			add(control, false, "hat dieses Gerät nicht oder wird nicht abgefragt")
		}
	}
	add("RF Power", true, "Leistungseinstellung des Geräts")
	if t.mic != nil {
		e := "Pegel des Mikrofons am PC, regelt AetherSDR selbst"
		if _, ok := have[MicLevel]; ok {
			e += "; mit der Auswahl MIC die Mikrofonverstärkung am Gerät"
		}
		add("Mic Level", true, e)
		add("DAX", true, "Ton aus WSJT-X und anderen Programmen")
	} else {
		try("Mic Level", MicLevel, effect(MicLevel))
	}
	try("PROC", Proc, effect(Proc))
	try("MON", Monitor, effect(Monitor))
	try("TX-Filter", FilterLow, effect(FilterLow))
	add("CW Speed, Pitch, Delay", true, "Tastgeber von SDR-Nanny")
	add("TUNE", true, "Träger mit der Tune Power, höchstens 15 s; in CW mit der Taste, sonst als Ton über den Audioweg")
	if _, ok := t.rig.(AutoTuner); ok {
		add("ATU", true, "startet den Tuner im Gerät; ob er eine Anpassung gefunden hat, zeigt nur das Gerät")
	} else {
		add("ATU", false, "das Gerät hat keinen Tuner")
	}
	add("VOX", false, "mit Absicht aus: Das Gerät würde ohne Zeitgrenze und Frequenzprüfung senden")
	add("DEXP, AM Carrier", false, "gibt es am Gerät nicht als Fernsteuerbefehl")
	add("Mic Boost, Bias, ACC", false, "Schalter der Mikrofonbuchse eines Flex")
	add("TX-Equalizer", false, "bitte am Gerät einstellen, falls vorhanden")
	if _, ok := t.rig.(Wattmeter); ok {
		add("Leistungsanzeige", true, "Messwert des Geräts, in Watt nur geschätzt; das SWR meldet es nicht")
	} else {
		add("SWR- und Leistungsanzeige", false, "bitte am Gerät ablesen")
	}
	if t.levelled() {
		l = append(l, MappingInfo{"Audio-Pegel", "Ton zum Gerät, vor allem für Digimodes: so weit zurücknehmen, dass die ALC nicht anspricht", 1})
	}
	if _, ok := t.rig.(Driver); ok {
		l = append(l, MappingInfo{"Drive", "Aussteuerung des Signals, bei Digimodes unabhängig vom Pegel aus WSJT-X", 1})
	}
	return
}
