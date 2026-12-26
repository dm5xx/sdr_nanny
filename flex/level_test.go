package flex

import (
	"math"
	"strings"
	"testing"
	"time"
)

// levelRig makes full watts at a level of knee dB and no more above it.
type levelRig struct {
	testRig
	mic        *txAudio
	full, knee float64
	swr        float64
	frozen     bool // the same reading for ever
	n          int64
}

func (r *levelRig) Output() (float64, float64, time.Time, bool) {
	if !r.frozen {
		r.n++
	}
	return r.full * min(1, math.Pow(10, (decibel(r.mic.gain)-r.knee)/10)), r.swr, time.Unix(r.n, 0), true
}

func levelServer(full, knee, swr float64) (*Server, *session, *TRX, *levelRig) {
	s, x, t, _, _ := tuneServer("DIGU")
	r := &levelRig{full: full, knee: knee, swr: swr, mic: t.mic}
	t.rig, x.txDax = r, true
	t.mic.gain = factor(-12)
	return s, x, t, r
}

// play lets d pass with a tone of the given peak and says how long the levelling took.
func play(s *Server, t *TRX, peak float32, d time.Duration) time.Duration {
	at := time.Now()
	for n := time.Duration(0); n < d; n += 200 * time.Millisecond {
		s.mu.Lock()
		if t.mic.raw = max(t.mic.raw, peak); peak > 0 {
			t.mic.level.at = at.Add(n)
		}
		s.tickLevel(at.Add(n))
		s.tickSWR()
		busy := s.level != nil
		s.mu.Unlock()
		if !busy {
			return n
		}
	}
	return d
}

func onAir(s *Server, x *session, t *TRX, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.key(x)
	}
	s.txOn.Store(on)
}

func TestLevel(t *testing.T) {
	for _, c := range []struct{ full, knee float64 }{{100, -8}, {50, -13.3}, {5, -20}, {100, 2}, {30, -25}} {
		s, x, trx, _ := levelServer(c.full, c.knee, 1.2)
		if !s.Level("X", true) || s.Level("X", true) {
			t.Fatal("nicht genau einmal scharf")
		}
		if play(s, trx, 0, 5*time.Second); decibel(trx.mic.gain) > -11.9 || decibel(trx.mic.gain) < -12.1 {
			t.Fatal("schon vor dem Ton verstellt")
		}
		onAir(s, x, trx, true)
		took := play(s, trx, .5, 30*time.Second)
		if g := decibel(trx.mic.gain); trx.level.Done != 1 || g > c.knee+.1 || g < c.knee-1.2 || took > levelLimit {
			t.Errorf("%v W ab %v dB: %.1f dB nach %v, %q", c.full, c.knee, g, took, trx.level.Text)
		}
		clear(s.slices) // this one has no receiver to report
		if i := s.Info().TRX[0].Level; i == nil || i.Busy || i.Done != 1 || math.Abs(i.DB-decibel(trx.mic.gain)) > .01 {
			t.Errorf("gemeldet: %+v", i)
		}
	}
}

type alcRig struct {
	levelRig
	at, rest float64 // dB where the ALC sets in
}

func (r *alcRig) ALC() (float64, bool) {
	return r.rest + max(0, (decibel(r.mic.gain)-r.at)*.08), true
}

// The ALC ends it before the power does, whatever its meter shows at rest.
func TestLevelALC(t *testing.T) {
	for _, rest := range []float64{0, .3} {
		s, x, trx, r := levelServer(100, -4, 1.2)
		trx.rig = &alcRig{levelRig: *r, at: -10, rest: rest}
		s.Level("X", true)
		onAir(s, x, trx, true)
		play(s, trx, .5, 30*time.Second)
		if g := decibel(trx.mic.gain); trx.level.Done != 1 || g > -8.7 || g < -12.1 || !strings.Contains(trx.level.Text, "ALC") {
			t.Errorf("Ruhewert %v: %.1f dB, %q", rest, g, trx.level.Text)
		}
	}
}

// Never above the full scale of the sound card.
func TestLevelQuietTone(t *testing.T) {
	s, x, trx, _ := levelServer(100, 12, 1.2)
	s.Level("X", true)
	onAir(s, x, trx, true)
	play(s, trx, .5, 30*time.Second)
	if g := decibel(trx.mic.gain); trx.level.Done != 1 || math.Abs(g-6) > .1 || !strings.Contains(trx.level.Text, "Pwr") {
		t.Errorf("%.1f dB, %q", g, trx.level.Text)
	}
}

func TestLevelFails(t *testing.T) {
	for name, c := range map[string]struct {
		full, swr float64
		peak      float32
		act       func(s *Server, x *session, trx *TRX)
		text      string
		on        bool // still transmitting
	}{
		"SWR":            {100, 4, .5, nil, "SWR 4.0", false},
		"keine Leistung": {0, 0, .5, nil, "keine Leistung", true},
		"kein Ton":       {100, 1, 0, nil, "15 s", true},
		"leiser Ton":     {100, 1, .05, nil, "zu leise", true},
		"Leistung bricht ein": {100, 1, .5, func(s *Server, x *session, trx *TRX) {
			play(s, trx, .5, 6*time.Second)
			trx.rig.(*levelRig).full = 5
		}, "eingebrochen", true},
		"Ton hört auf": {100, 1, 0, func(s *Server, x *session, trx *TRX) {
			play(s, trx, .5, 6*time.Second)
			trx.rig.(*levelRig).full = 0
		}, "15 s", true},
		"zu früh zu Ende": {100, 1, .5, func(s *Server, x *session, trx *TRX) {
			play(s, trx, .5, 2*time.Second)
			trx.Keyed(false)
		}, "zu früh", false},
		"abgebrochen": {100, 1, .5, func(s *Server, x *session, trx *TRX) {
			play(s, trx, .5, 2*time.Second)
			s.Level("X", false)
		}, "abgebrochen", true},
	} {
		s, x, trx, r := levelServer(c.full, -8, c.swr)
		s.Level("X", true)
		onAir(s, x, trx, true)
		if c.act != nil {
			c.act(s, x, trx)
		}
		play(s, trx, c.peak, 30*time.Second)
		if g := decibel(trx.mic.gain); s.level != nil || trx.level.Done != 0 || math.Abs(g+12) > .01 || !strings.Contains(trx.level.Text, c.text) || r.key != c.on {
			t.Errorf("%s: %.1f dB, %q, getastet %v", name, g, trx.level.Text, r.key)
		}
	}
	s, _, trx, _ := levelServer(100, -8, 1)
	s.Level("X", true)
	play(s, trx, 0, 2*time.Minute)
	if s.level != nil || !strings.Contains(trx.level.Text, "kein Ton") {
		t.Errorf("wartet ewig: %q", trx.level.Text)
	}
}

// The slider wins over a running measurement, and a radio without a meter cannot be levelled.
func TestLevelHand(t *testing.T) {
	s, x, trx, r := levelServer(100, -8, 1)
	s.Level("X", true)
	onAir(s, x, trx, true)
	play(s, trx, .5, 2*time.Second)
	s.SetAudio("X", -20)
	play(s, trx, .5, 30*time.Second)
	if g := decibel(trx.mic.gain); math.Abs(g+20) > .01 || s.level != nil {
		t.Errorf("%.1f dB", g)
	}
	trx.rig = &r.testRig
	clear(s.slices)
	if s.Level("X", true) || s.Info().TRX[0].Level != nil {
		t.Error("ohne Leistungsmesser")
	}
}
