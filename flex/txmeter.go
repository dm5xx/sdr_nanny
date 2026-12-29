package flex

import (
	"math"
	"strings"
	"time"
)

// Transmit meters: AetherSDR shows forward power, SWR and microphone level only if the radio defines and sends them.

const (
	meterPower   = 1 // FWDPWR, dBm
	meterMicPeak = 2 // dBFS
	meterMic     = 3 // dBFS, average
	meterSWR     = 4 // as a ratio
	meterALC     = 5 // percent of the radio's meter

	quiet = -100.0 // dBFS, no audio
)

// Wattmeter is a Rig that measures its output while transmitting. swr is
// 0 while there is too little power to measure one; it is never made up. at is when it was measured.
type Wattmeter interface {
	Output() (watts, swr float64, at time.Time, ok bool)
}

func (s *Server) hasWattmeter() bool {
	for _, t := range s.trxs {
		if _, ok := t.rig.(Wattmeter); ok && t.TX {
			return true
		}
	}
	return false
}

func (s *Server) hasALC() bool {
	for _, t := range s.trxs {
		if _, ok := t.rig.(ALCMeter); ok && t.TX {
			return true
		}
	}
	return false
}

func (x *session) defineTXMeters() {
	def := func(i int, src, name, unit, low, hi, desc string) {
		x.status("meter %d.src=%s#%d.num=0#%d.nam=%s#%d.unit=%s#%d.low=%s#%d.hi=%s#%d.desc=%s#", i, src, i, i, name, i, unit, i, low, i, hi, i, desc)
	}
	if x.s.hasWattmeter() {
		def(meterPower, "TX-", "FWDPWR", "dBm", "0.0", "50.0", "RF Power Forward")
		def(meterSWR, "TX-", "SWR", "SWR", "1.0", "999.0", "RF SWR")
	}
	if x.s.hasALC() {
		def(meterALC, "TX-", "ALC", "Percent", "0.0", "100.0", "ALC")
	}
	if x.s.hasMic() {
		def(meterMicPeak, "COD-", "MICPEAK", "dBFS", "-150.0", "20.0", "Signal strength of MIC output peak")
		def(meterMic, "COD-", "MIC", "dBFS", "-150.0", "20.0", "Average signal strength of MIC output")
	}
}

// cwHold is how long a power stays on show in CW. The radio is asked five times a second and answers now a dit, now
// the gap behind it: fast dits looked like seconds with and without power.
const cwHold = 1500 * time.Millisecond

type peak struct {
	w, swr float64
	at     time.Time
}

// shown is the output of t as a wattmeter with peak hold tells it in CW, else as measured. For the eye only: the SWR
// protection and the levelling take the readings themselves. The caller holds Server.mu.
func (s *Server) shown(t *TRX) (w, swr float64, ok bool) {
	m, has := t.rig.(Wattmeter)
	if !has {
		return 0, 0, false
	}
	w, swr, at, ok := m.Output()
	if l := s.txSlice(); !ok || l == nil || l.trx != t || !strings.HasPrefix(l.p.Mode, "CW") {
		return w, swr, ok
	}
	if w >= t.top.w || at.Sub(t.top.at) > cwHold {
		t.top = peak{w, swr, at}
	}
	return t.top.w, t.top.swr, true
}

// txMeters are the values for one client now; the caller holds Server.mu.
func (x *session) txMeters() (m []meterVal) {
	s := x.s
	t := s.onAir()
	if s.hasWattmeter() {
		if !s.txOn.Load() {
			m = append(m, meterVal{meterPower, 0}) // 0 dBm is what a FlexRadio reports without a carrier
		} else if t != nil {
			if _, ok := t.rig.(Wattmeter); ok {
				if p, swr, ok := s.shown(t); ok {
					m = append(m, meterVal{meterPower, max(0, 10*math.Log10(max(p, 1e-3)*1000))})
					if swr >= 1 { // else nothing: the client then takes it as absent
						m = append(m, meterVal{meterSWR, swr})
					}
				}
			}
		}
	}
	if s.hasALC() {
		v := 0.0
		if s.txOn.Load() && t != nil {
			if r, ok := t.rig.(ALCMeter); ok {
				if a, ok := r.ALC(); ok {
					v = 100 * a
				}
			}
		}
		m = append(m, meterVal{meterALC, v / 128}) // percent go out unscaled, meters multiplies by 128
	}
	if s.hasMic() {
		peak, mean := quiet, quiet
		if s.txBy == x && s.txT != nil && s.txT.mic != nil {
			peak, mean = s.txT.mic.level.read(time.Now())
		}
		m = append(m, meterVal{meterMicPeak, peak}, meterVal{meterMic, mean})
	}
	return
}

// vu is the level of the audio since it was last read.
type vu struct {
	peak, sum  float64
	n          int
	at         time.Time // of the last audio
	last, mean float64   // dBFS, shown until the next packets arrive
}

func (v *vu) add(x []float32, now time.Time) {
	for _, a := range x {
		f := float64(a)
		v.peak = max(v.peak, f, -f)
		v.sum += f * f
	}
	v.n += len(x)
	v.at = now
}

func (v *vu) read(now time.Time) (peak, mean float64) {
	if v.n > 0 {
		db := func(a float64) float64 { return max(quiet, 20*math.Log10(max(a, 1e-9))) }
		v.last, v.mean = db(v.peak), db(math.Sqrt(v.sum/float64(v.n)))
		v.peak, v.sum, v.n = 0, 0, 0
	}
	if now.Sub(v.at) > 300*time.Millisecond { // longer than the network's jitter
		return quiet, quiet
	}
	return v.last, v.mean
}
