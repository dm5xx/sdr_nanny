package flex

import (
	"maps"
	"slices"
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

func (t *TRX) mappings() []MappingInfo {
	own := slices.ContainsFunc(t.s.sources, func(r *Source) bool { return r.trx == t })
	return TransmitMappings(Offer{Own: own, Rig: t.rig, Controls: slices.Collect(maps.Keys(t.controls(false))), Mic: t.mic != nil})
}
