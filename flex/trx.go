package flex

import (
	"math"
	"time"
)

// Rig is a transceiver that follows the transmit slice.
type Rig interface {
	Follow(hz float64, mode string)
	PTT(on bool) bool
	Key(down bool) bool // CW key; false if there is no key line
	Online() bool
	Dial() (hz float64, mode string, ok bool)
	Power() int // watts, 0 = unknown
	SetPower(w int)
	State() string
	Hints() []string // settings at the radio that should be changed
}

// TRX is a transceiver behind the server; clients see it as a transmit antenna.
type TRX struct {
	Name string
	TX   bool // the user has allowed transmitting

	s   *Server
	rig Rig
	mic *txAudio
	up  bool   // guarded by Server.mu
	pwr int    // last reported
	led *slice // the slice the radio follows, guarded by Server.mu

	remote bool // only the listening half of a Remote; not among Server.trxs
}

// AddTRX attaches a transceiver before Run. The rig has to call Changed and Keyed.
func (s *Server) AddTRX(name string, tx bool) *TRX {
	t := &TRX{Name: name, TX: tx, s: s}
	s.trxs = append(s.trxs, t)
	return t
}

func (t *TRX) SetRig(r Rig) { t.rig = r }

// SetMic attaches the transmitter's audio input.
func (t *TRX) SetMic(m Mic, gainDB float64, delay time.Duration) {
	t.mic = &txAudio{out: m, gain: float32(math.Pow(10, gainDB/20)), delay: delay}
}

func (s *Server) txSlice() *slice {
	for _, l := range s.slices {
		if l.tx {
			return l
		}
	}
	return nil
}

// txTRX is the transceiver that would transmit now.
func (s *Server) txTRX() *TRX {
	if l := s.txSlice(); l != nil {
		return l.trx
	}
	return nil
}

// follow hands the radio the slice it follows.
func (t *TRX) follow(l *slice) {
	if r, ok := t.rig.(*Remote); ok {
		rit := 0.0
		if l.rit {
			rit = l.ritHz
		}
		r.Listen(l.p, rit)
		return
	}
	t.rig.Follow(l.p.Freq, l.p.Mode)
}

// leader is the slice a transceiver follows: the transmit slice if it transmits
// there, else one that listens to its receiver, the active one first.
func (s *Server) leader(t *TRX) *slice {
	if l := s.txSlice(); l != nil && l.trx == t {
		return l
	}
	var best *slice
	for _, l := range s.slices {
		if l.src.trx != t {
			continue
		}
		rank := func(o *slice) int {
			switch {
			case o.active:
				return 0
			case o == t.led:
				return 1
			}
			return 2
		}
		if best == nil || rank(l) < rank(best) || rank(l) == rank(best) && l.id < best.id {
			best = l
		}
	}
	return best
}

func (s *Server) canTX() bool {
	for _, t := range s.trxs {
		if t.TX {
			return true
		}
	}
	return false
}

func (s *Server) hasMic() bool {
	for _, t := range s.trxs {
		if t.mic != nil {
			return true
		}
	}
	return false
}

// defaultTRX is the first transceiver that is switched on, else the first.
func (s *Server) defaultTRX() *TRX {
	for _, t := range s.trxs {
		if t.up {
			return t
		}
	}
	if len(s.trxs) > 0 {
		return s.trxs[0]
	}
	return nil
}

func (s *Server) txAntennas(cur *TRX) string {
	l := ""
	for _, t := range s.trxs {
		if t.up || t == cur {
			l += "," + t.Name
		}
	}
	if l == "" {
		return noTX
	}
	return l[1:]
}

const noTX = "KEINE" // transmit antenna when there is no transceiver

func (t *TRX) name() string {
	if t == nil {
		return noTX
	}
	return t.Name
}

func (s *Server) interlocks() {
	for x := range s.sessions {
		x.interlock()
	}
}

// Ready tells that the radio has been switched on, for radios without knobs.
func (t *TRX) Ready() {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.arrive()
	if l := t.s.txSlice(); l != nil && l.trx == t {
		l.apply()
	}
}

func (t *TRX) arrive() {
	s := t.s
	if !t.up {
		t.up = true
		// A transmit slice whose transceiver is off goes to the one just switched on.
		if l := s.txSlice(); l != nil && (l.trx == nil || !l.trx.up) {
			l.trx = t
		}
		s.interlocks()
		s.tellAntennas()
	}
}

// Changed takes a frequency or mode set at the radio's own knobs.
func (t *TRX) Changed(hz float64, mode string) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	first := !t.up
	t.arrive()
	l := s.leader(t)
	if l == nil || s.txOn.Load() {
		return
	}
	if first && l.tx && l.trx != t {
		l.apply() // only a listener: switching it on must not move the transmitter
		return
	}
	if mode == "AM" && l.p.Mode == "SAM" {
		mode = "SAM"
	}
	if !l.tune(hz) {
		return // outside what the receiver covers
	}
	l.setMode(mode)
	l.apply()
	l.report("RF_frequency", "mode", "filter_lo", "filter_hi")
	if p := l.pan; math.Abs(hz-p.center) > p.span*.45 {
		p.setCenter(hz)
		p.report()
	}
}

// Keyed takes the radio going to transmit or back to receive.
func (t *TRX) Keyed(on bool) {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if !on && s.txT != nil && s.txT != t {
		return // another one is transmitting
	}
	s.txOn.Store(on)
	if !on {
		// A press that crossed this report would transmit with nobody in charge.
		t.rig.PTT(false)
		if t.mic != nil && !s.cwMode() {
			t.mic.report(t.Name)
		}
		s.txBy, s.txT = nil, nil
		s.cw.flush()
		s.rejoin(t)
	}
	s.interlocks()
}

// rejoin brings the radios that listened back to their slices after t has
// transmitted: what was turned at them meanwhile has been ignored.
func (s *Server) rejoin(t *TRX) {
	for _, o := range s.trxs {
		if l := s.leader(o); o != t && o.up && l != nil {
			o.rig.Follow(l.p.Freq, l.p.Mode)
		}
	}
}

// key asks the radio to transmit for a client; the caller holds mu.
func (s *Server) key(x *session) bool {
	l := s.txSlice()
	if l == nil || l.sess != x || l.trx == nil || !l.trx.TX || !l.trx.up {
		return false
	}
	t := l.trx
	if s.txT != nil && s.txT != t {
		return false // never two transmitters at once
	}
	if t.mic != nil && s.txBy == nil {
		t.mic.out.Reset()
		t.mic.began, t.mic.got, t.mic.lost, t.mic.why, t.mic.peak = time.Now(), 0, 0, "", 0
	}
	if !t.rig.PTT(true) {
		return false
	}
	s.txBy, s.txT = x, t
	s.tail++
	return true
}

// unkey ends any transmission at once.
func (s *Server) unkey() {
	s.tail++
	s.cw.flush()
	for _, t := range s.trxs {
		t.rig.PTT(false)
	}
	s.txBy = nil
}

// release ends a transmission at the operator's wish, once the audio that is
// still under way has been transmitted.
func (s *Server) release() {
	t := s.txT
	if t == nil || t.mic == nil || s.txBy == nil || s.txBy.mic != "PC" && !s.txBy.txDax || s.cwMode() {
		s.unkey()
		return
	}
	if s.ending == s.tail {
		return // already ending
	}
	s.tail++
	n := s.tail
	s.ending = n
	time.AfterFunc(t.mic.delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.tail == n {
			s.unkey()
		}
	})
}

func (s *Server) cwMode() bool { l := s.txSlice(); return l != nil && l.p.Mode == "CW" }

// tickTRX runs every 200 ms.
func (s *Server) tickTRX() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.trxs {
		if up := t.rig.Online(); !up && t.up {
			t.up = false
			if s.txT == t {
				s.txOn.Store(false)
				s.txBy, s.txT = nil, nil
				s.cw.flush()
				s.rejoin(t)
			}
			if l := s.txSlice(); l != nil && l.trx == t {
				if o := s.defaultTRX(); o != nil && o.up {
					l.trx = o
					l.apply()
				}
			}
			s.interlocks()
			s.tellAntennas()
		}
		if l := s.leader(t); l != t.led {
			if t.led = l; l != nil && t.up {
				l.apply()
			}
		}
		if p := t.rig.Power(); p != t.pwr {
			t.pwr = p
			for x := range s.sessions {
				x.transmit()
			}
		}
	}
	for _, r := range s.sources {
		if t := r.trx; t != nil && t.remote && r.online() {
			if t.led = s.leader(t); t.led != nil {
				t.follow(t.led) // also says that somebody still listens
			}
		}
	}
	// AetherSDR pings every second. A client that keyed and fell silent has
	// crashed or lost its network.
	if x := s.txBy; x != nil && (!s.sessions[x] || time.Since(x.seen) > 4*time.Second) {
		logf("[flex] %s meldet sich nicht mehr – zurück auf Empfang", x.peer)
		s.unkey()
	}
}
