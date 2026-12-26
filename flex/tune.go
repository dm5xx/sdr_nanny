package flex

import (
	"log"
	"math"
	"sync"
	"time"
)

const (
	tuneLimit = 15 * time.Second // long enough for an antenna tuner or an amplifier
	atuLimit  = 20 * time.Second
	tuneTone  = 1500 // Hz
)

// AutoTuner is a Rig with an antenna tuner. AntennaTuner(true) starts it, exactly like
// the button at the radio, which then transmits by itself for some seconds;
// false takes the tuner out. Every start ends in Keyed(false), also one the radio
// does not carry out or that is taken back, but not before the radio receives.
type AutoTuner interface {
	AntennaTuner(start bool)
}

// PowerKeeper is a Rig whose power setting outlives this program. PowerAfter names
// the power it has to leave behind when the session ends during a TUNE. 0 = the TUNE is
// over: a power set just before is still owed until the radio has it, over a lost link too.
type PowerKeeper interface {
	PowerAfter(w int)
}

// tuning is a carrier asked for with TUNE.
type tuning struct {
	t     *TRX
	power int // to go back to afterwards, 0 = unknown
	cw    bool
	once  sync.Once
	over  bool // asked to end
	quit  chan struct{}
}

// tune transmits a carrier with the tune power: in CW with the key, else as a tone
// through the audio path. It is an ordinary transmission with a shorter limit, so
// everything that ends one ends this, too. The caller holds mu.
func (s *Server) tune(x *session) bool {
	l := s.txSlice()
	if l == nil || l.sess != x || l.trx == nil || !l.trx.TX || !l.trx.up || s.txT != nil || s.txOn.Load() || s.tuned != nil {
		return false
	}
	t := l.trx
	n := &tuning{t: t, power: t.rig.Power(), cw: l.p.Mode == "CW", quit: make(chan struct{})}
	if n.power == 0 || n.cw && !t.rig.Key(false) || !n.cw && t.mic == nil {
		return false // without a known power it could not be lowered and restored
	}
	keep(t, n.power)
	t.rig.SetPower(max(x.tunePwr, 1))
	if !s.key(x) {
		t.rig.SetPower(n.power)
		keep(t, 0)
		return false
	}
	s.tuned = n
	s.cw.manual.Store(true)
	if !n.cw {
		if d, ok := t.mic.out.(interface{ Digital(bool) }); ok {
			d.Digital(true)
		}
		go n.tone(heardMic{t.mic.out, t}, .5*t.mic.gain)
	}
	time.AfterFunc(tuneLimit, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.tuned == n {
			log.Printf("[%s] Abstimmen nach %v beendet", t.Name, tuneLimit)
			s.unkey()
		}
	})
	return true
}

func keep(t *TRX, w int) {
	if r, ok := t.rig.(PowerKeeper); ok {
		r.PowerAfter(w)
	}
}

// tone plays the carrier's tone in real time.
func (n *tuning) tone(m Mic, amp float32) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	start, sent := time.Now(), 0
	for {
		x := make([]float32, max(int(time.Since(start).Seconds()*48000)+960-sent, 0))
		for i := range x {
			k := sent + i
			x[i] = amp * float32(min(float64(k)/480, 1)*math.Sin(2*math.Pi*tuneTone*float64(k%48000)/48000))
		}
		sent += len(x)
		select {
		case <-n.quit:
			return
		default:
			m.Write(x)
		}
		select {
		case <-n.quit:
			return
		case <-tick.C:
		}
	}
}

// hush ends the carrier before the radio goes to receive: an open key line would
// key it again.
func (n *tuning) hush() {
	if n == nil {
		return
	}
	n.over = true
	n.once.Do(func() { close(n.quit) })
	if n.cw {
		n.t.key(false)
	}
}

// tuneOver restores the power once the radio is on receive, never before. The caller holds mu.
func (s *Server) tuneOver(t *TRX) {
	if n := s.tuned; n != nil && n.t == t {
		n.hush()
		s.tuned = nil
		t.rig.SetPower(n.power)
		keep(t, 0)
		for x := range s.sessions {
			x.transmit()
		}
	}
}

// setPower keeps a turn at RF Power out of a running TUNE.
func (s *Server) setPower(t *TRX, w int) {
	if n := s.tuned; n != nil && n.t == t {
		n.power = max(w, 1)
		keep(t, n.power)
		return
	}
	t.rig.SetPower(w)
}

// atu starts the radio's antenna tuner. Until it is done nothing else may
// transmit and the receive antennas are off. The caller holds mu.
func (s *Server) atu(x *session) bool {
	l := s.txSlice()
	if l == nil || l.sess != x || l.trx == nil || !l.trx.TX || !l.trx.up || s.txT != nil || s.txOn.Load() {
		return false
	}
	t := l.trx
	r, ok := t.rig.(AutoTuner)
	if !ok {
		return false
	}
	s.tail++
	n := &atuRun{t}
	s.txT, s.atuOf = t, n
	s.txOn.Store(true)
	r.AntennaTuner(true)
	time.AfterFunc(atuLimit, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.atuOf == n { // the lock stays until the radio is known to receive
			log.Printf("[%s] Antennentuner nach %v nicht fertig, wird ausgeschaltet – bitte am Gerät prüfen", t.Name, atuLimit)
			r.AntennaTuner(false)
		}
	})
	return true
}

// atuRun is one start of an antenna tuner.
type atuRun struct{ t *TRX }

func (s *Server) atuOver(t *TRX) {
	if s.atuOf != nil && s.atuOf.t == t {
		s.atuOf = nil
		for x := range s.sessions {
			x.atuStatus()
		}
	}
}

func (x *session) atuStatus() {
	st := "TUNE_NOT_STARTED" // the radios do not tell whether a match was found
	if x.s.atuOf != nil {
		st = "TUNE_IN_PROGRESS"
	}
	x.status("atu status=%s atu_enabled=0 memories_enabled=0 using_mem=0", st)
}

// txOwner tells whether the transmit slice belongs to a client.
func (s *Server) txOwner(x *session) bool { l := s.txSlice(); return l != nil && l.sess == x }
