package flex

import (
	"fmt"
	"math"
	"time"
)

// Levelling sets the audio level of a transceiver by its own power meter. It never keys: the user arms it and lets
// WSJT-X transmit its tone ("Tune"), so what is measured is the way the signal really goes. The level starts low and
// rises until the power does not follow any more, or the ALC of a radio that tells it sets in; the answer is the point
// where that began.

const (
	levelStart = -30.0                  // dB
	levelStep  = 700 * time.Millisecond // audio on its way, the radio, its meter; with the 200 ms ticks 0.8 s
	levelWait  = time.Minute            // for the tone, once armed
	levelLimit = 15 * time.Second       // of measuring
	levelSWR   = 3.0                    // more than this ends the transmission, unless Config.SWRLimit says otherwise
	levelTone  = .1                     // peak; a level found with less would overdrive a louder tone later
	levelWatts = 2.0                    // below it the meter says nothing
	levelALC   = .1                     // of the meter's scale above its rest: the ALC has set in
)

// ALCMeter is a Rig that tells how far its ALC works, 0 to 1 of the meter's scale. Where that starts to matter differs
// from maker to maker, so only the rise counts.
type ALCMeter interface {
	ALC() (level float64, ok bool)
}

type levelling struct {
	t       *TRX
	from    float32 // the level before, restored if it fails
	until   time.Time
	next    time.Time // zero: still waiting for the tone
	db      float64
	d1, w1  float64 // level and power one step ago
	d2, w2  float64 // two steps ago
	highest float64 // power
	rest    float64 // ALC at the first step, -1 = not known
}

// LevelInfo is what the window shows; nil for a radio without a power meter.
type LevelInfo struct {
	Busy bool
	Text string
	Done int     // counts the levels found
	DB   float64 // the last one
}

func decibel(g float32) float64    { return 20 * math.Log10(float64(g)) }
func factor(db float64) float32    { return float32(math.Pow(10, db/20)) }
func (t *TRX) levelable() bool     { _, ok := t.rig.(Wattmeter); return ok && t.levelled() }
func (n *levelling) set(d float64) { n.db = d; n.t.mic.gain = factor(d) }

// Level arms the levelling of a transceiver or gives it up.
func (s *Server) Level(name string, on bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.trxs {
		if t.Name != name {
			continue
		}
		if !on {
			if s.level != nil && s.level.t == t {
				s.levelFailed("abgebrochen")
			}
			return true
		}
		if !t.levelable() || s.level != nil {
			return false
		}
		s.level = &levelling{t: t, from: t.mic.gain, until: time.Now().Add(levelWait), rest: -1}
		t.level.Text = "wartet auf den Ton: jetzt in WSJT-X „Tune“ drücken"
		return true
	}
	return false
}

// levelFailed puts the old level back. The caller holds mu, as for all below.
func (s *Server) levelFailed(why string) {
	n := s.level
	s.level = nil
	n.t.mic.gain = n.from
	n.t.level.Text = "Einpegeln: " + why + fmt.Sprintf(", es bleibt bei %.0f dB", decibel(n.from))
	logf("[%s] %s", n.t.Name, n.t.level.Text)
}

func (s *Server) levelDone(db float64, more string) {
	n := s.level
	s.level = nil
	db = math.Round(db*10) / 10
	n.set(db)
	n.t.level.DB = db
	n.t.level.Done++
	n.t.level.Text = fmt.Sprintf("Eingepegelt auf %.1f dB, höchste Leistung etwa %.0f W%s", db, n.highest, more)
	logf("[%s] %s", n.t.Name, n.t.level.Text)
}

// tickLevel runs every 200 ms.
func (s *Server) tickLevel(now time.Time) {
	n := s.level
	if n == nil {
		return
	}
	t := n.t
	tone := s.txOn.Load() && s.txT == t && s.txBy != nil && s.txBy.txDax && s.tuned == nil && !s.cwMode()
	started := !n.next.IsZero()
	switch {
	case !t.up:
		s.levelFailed("das Gerät ist weg")
		return
	case !tone && started:
		s.levelFailed("die Sendung war zu früh zu Ende")
		return
	case now.After(n.until) && started:
		s.levelFailed("nach 15 s kein Ergebnis")
		return
	case now.After(n.until):
		s.levelFailed("es kam kein Ton aus WSJT-X")
		return
	case !tone:
		return
	case !started:
		n.set(levelStart)
		n.next, n.until = now.Add(levelStep), now.Add(levelLimit)
		t.mic.raw = 0
		t.level.Text = "misst …"
		return
	}
	w, swr, _, ok := t.rig.(Wattmeter).Output()         // the SWR is watched by tickSWR
	if now.Sub(t.mic.level.at) > 300*time.Millisecond { // no tone: what is measured now says nothing
		n.next, t.mic.raw = now.Add(levelStep), 0
		return
	}
	if now.Before(n.next) || !ok {
		return
	}
	if t.mic.raw < levelTone {
		s.levelFailed("der Ton ist zu leise, bitte „Pwr“ in WSJT-X aufdrehen")
		return
	}
	raw := float64(t.mic.raw)
	t.mic.raw = 0
	alc := -1.0
	if m, has := t.rig.(ALCMeter); has {
		if a, ok := m.ALC(); ok {
			alc = a
		}
	}
	about := fmt.Sprintf("[%s] Einpegeln: %.1f dB, %.1f W, SWR %.1f", t.Name, n.db, w, swr)
	if alc >= 0 {
		about += fmt.Sprintf(", ALC %.0f %%", alc*100)
	}
	logf("%s", about)
	switch {
	case alc < 0:
	case n.rest < 0:
		n.rest = alc
	case alc > n.rest+levelALC && n.w1 >= levelWatts:
		n.highest = n.w1
		s.levelDone(n.d1, "; darüber spricht die ALC an")
		return
	}
	n.highest = max(n.highest, w)
	if n.w1 >= levelWatts && w < .8*n.w1 {
		s.levelFailed("die Leistung ist eingebrochen")
		return
	}
	if n.w1 >= levelWatts && w < 1.15*n.w1 { // 2 dB more should have given 58 % more
		// Below that point power follows the level dB by dB: from the step before, go to 95 % of the top.
		db := n.d1
		if n.w2 >= levelWatts {
			db = min(n.d1, max(n.d2, n.d2+10*math.Log10(.95*n.highest/n.w2)))
		}
		s.levelDone(db, "")
		return
	}
	top := -20 * math.Log10(raw) // full scale of the sound card: more would only distort
	if n.db >= top-.05 {
		if w < levelWatts {
			s.levelFailed("das Gerät zeigt keine Leistung (Sende-Audio, Menü MODE PSK/DATA und RF Power prüfen)")
			return
		}
		s.levelDone(n.db, "; mehr gibt der Ton nicht her (Pwr in WSJT-X, RPORT GAIN am Gerät)")
		return
	}
	n.d2, n.w2, n.d1, n.w1 = n.d1, n.w1, n.db, w
	step := 2.0
	if w < levelWatts {
		step = 4
	}
	n.set(min(n.db+step, top))
	n.next = now.Add(levelStep)
}
