package rig

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// The radio's own receiver: the lines of its spectrum scope (command 27 00, IC-7300
// full manual p. 19-12, IC-7850/7851 p. 18-15), S-meter and CW pitch. The audio
// comes from its USB sound card and does not pass through here.

const (
	scopeStep  = 0.5  // dB per display step: 160 steps are 80 dB in Hamlib's table
	scopeFloor = -127 // dBm at step 0. Estimated: the radio sends a picture, not a level
	scopeOld   = time.Second
)

// Half the width of the scope in centre mode, Hz.
var scopeSpans = []int64{2500, 5000, 10000, 25000, 50000, 100000, 250000, 500000}

// IcomRX is the receive side of an Icom; it satisfies flex.Direct.
type IcomRX struct {
	Trim   float64       // dB, for S-meter and scope
	Online func(on bool) // called when the radio comes and goes
	key    string        // prefix of the settings
	points int           // of a scope line, 0 = the radio sends none
	max    float64       // highest frequency
	state  func() string // the transceiver's
	mu     sync.Mutex
	level  float64 // dBm
	pitch  float64

	part   []byte // the line being received
	next   int    // number of the part that has to come, 0 = wait for a first one
	pl, ph float64
	line   []byte
	lo, hi float64
	at     time.Time
	centre bool // the scope is in centre mode

	need   float64 // width the panadapters want around the scope's middle
	needAt time.Time
}

// Receive makes the radio a receiver, too. Call it before Run.
func (r *Icom) Receive() *IcomRX {
	r.RX = &IcomRX{key: strings.ToLower(r.Model.Name), points: r.Model.scope, max: r.Model.MaxHz, state: r.State, level: -140, pitch: 600}
	return r.RX
}

func (s *IcomRX) SetGain(float64) error { return nil }
func (s *IcomRX) NetGain() float64      { return 0 }
func (s *IcomRX) GainRange() (int, int) { return 0, 0 }
func (s *IcomRX) State() string         { return s.state() }
func (s *IcomRX) MaxHz() float64        { return s.max }

// FullScaleDBm only gives AetherSDR's AGC controls a sensible range on audio
// whose level says nothing about the antenna.
func (s *IcomRX) FullScaleDBm() float64 { return -65 }

func (s *IcomRX) Level() float64 { s.mu.Lock(); defer s.mu.Unlock(); return s.level + s.Trim }
func (s *IcomRX) Pitch() float64 { s.mu.Lock(); defer s.mu.Unlock(); return s.pitch }

// meter takes the S-meter reading: 0 = S0, 120 = S9, 241 = S9 + 60 dB.
func (s *IcomRX) meter(v int) {
	db := -127 + float64(v)*54/120
	if v > 120 {
		db = -73 + float64(v-120)*60/121
	}
	s.mu.Lock()
	s.level = db
	s.mu.Unlock()
}

func (s *IcomRX) setPitch(v int) { // 0 = 300 Hz, 255 = 900 Hz, in 5 Hz steps
	s.mu.Lock()
	s.pitch = 5 * math.Round((300+float64(v)*600/255)/5)
	s.mu.Unlock()
}

// frame takes the data of one 27 00 frame. Over USB a line comes in parts: the
// first tells the frequencies, the others bring 50 points each.
func (s *IcomRX) frame(d []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.points == 0 || len(d) < 3 || d[0] != 0 { // only the main scope
		return
	}
	bcd := func(b byte) int { return int(b>>4)*10 + int(b&15) }
	n, of := bcd(d[1]), bcd(d[2])
	if n == 1 {
		s.next = 0
		if len(d) < 15 {
			return
		}
		a, ok := parseCivFreq(d[4:9])
		b, ok2 := parseCivFreq(d[9:14])
		if !ok || !ok2 {
			return
		}
		if s.centre = d[3] == 0; s.centre {
			a, b = a-b, a+b
		}
		if b <= a {
			return
		}
		s.pl, s.ph, s.part = float64(a), float64(b), s.part[:0]
		if d[14] != 0 { // out of range: there is no picture
			s.line = nil
			return
		}
		d = d[15:]
	} else {
		if s.next == 0 || n != s.next {
			s.next = 0
			return
		}
		d = d[3:]
	}
	s.part = append(s.part, d...)
	if s.next = n + 1; n < of {
		return
	}
	s.next = 0
	if len(s.part) == s.points { // else something got lost
		s.line = append(s.line[:0], s.part...)
		s.lo, s.hi, s.at = s.pl, s.ph, time.Now()
	}
}

// Spectrum fills a panadapter from the last line, and notes how wide the scope
// ought to be.
func (s *IcomRX) Spectrum(c, span float64, out []float32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fresh := len(s.line) > 0 && time.Since(s.at) < scopeOld
	need := span
	if fresh {
		need += 2 * math.Abs(c-(s.lo+s.hi)/2)
	}
	if need >= s.need || time.Since(s.needAt) > scopeOld { // the widest of several counts
		s.need, s.needAt = need, time.Now()
	}
	n := float64(len(s.line))
	for i := range out {
		out[i] = -200
		if !fresh {
			continue
		}
		at := func(k float64) float64 { return (c - span/2 + k*span/float64(len(out)) - s.lo) / (s.hi - s.lo) * n }
		a, b := at(float64(i)), at(float64(i+1)) // the pixel's edges in points
		m := (a + b) / 2
		if m < 0 || m >= n {
			continue
		}
		var v float64
		if b-a > .5 { // the strongest: between two points a narrow carrier would fade
			for k := max(int(a), 0); k < min(int(math.Ceil(b)), len(s.line)); k++ {
				v = max(v, float64(s.line[k]))
			}
		} else {
			k := min(max(m-.5, 0), n-1)
			j := int(k)
			v = float64(s.line[j])
			if j+1 < len(s.line) {
				v += (float64(s.line[j+1]) - v) * (k - float64(j))
			}
		}
		out[i] = float32(v*scopeStep + scopeFloor + s.Trim)
	}
}

// want is the half width to set at the radio; 0 = leave it alone.
func (s *IcomRX) want() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.centre || len(s.line) == 0 || time.Since(s.needAt) > 2*scopeOld {
		return 0
	}
	for _, h := range scopeSpans {
		if float64(2*h) >= s.need*.98 {
			return h
		}
	}
	return scopeSpans[len(scopeSpans)-1]
}

func (s *IcomRX) clear() {
	s.mu.Lock()
	s.line, s.next, s.level = nil, 0, -140
	s.mu.Unlock()
}

// scopeRun switches the radio's scope output on and off; it belongs to one session.
type scopeRun struct {
	on     bool // confirmed
	out    bool // asked for and not refused: lines may come
	wasOff bool
	span   int64
	hint   string
}

const scopeHint = `Das Gerät gibt keine Spektrumdaten aus, der Wasserfall bleibt leer – im Menü "CI-V USB Port" auf "Unlink from [REMOTE]" ` +
	`und die CI-V-Baudrate für USB auf 115200 stellen, dazu "%s-rate = 115200" in der sdr-nanny.conf`

// tick starts the output, tries again while the radio refuses, and follows the
// panadapter's width. It must not be called while transmitting.
func (o *scopeRun) tick(b *civBus, s *IcomRX, n int) error {
	soft := func(err error) bool { return errors.Is(err, errRefused) || errors.Is(err, errSilent) }
	if !o.on {
		if s.points == 0 || n%50 != 0 {
			return nil
		}
		d, err := b.ask(0x27, 0x10)
		if err == nil && len(d) == 1 && d[0] == 0 {
			o.wasOff = true
			err = b.set(0x27, 0x10, 1)
		}
		if err == nil {
			o.out = true
			if err = b.set(0x27, 0x11, 1); errors.Is(err, errRefused) {
				o.out = false
			}
		}
		if err != nil {
			o.hint = fmt.Sprintf(scopeHint, s.key)
			if soft(err) {
				return nil
			}
			return err
		}
		o.on, o.hint = true, ""
	}
	if h := s.want(); h != 0 && h != o.span {
		o.span = h // also when refused: the operator may have a reason
		if err := b.set(append([]byte{0x27, 0x15, 0}, civFreq(h)...)...); err != nil && !soft(err) {
			return err
		}
	}
	return nil
}

// stop leaves the radio as it was found.
func (o *scopeRun) stop(b *civBus) {
	if o.out {
		b.set(0x27, 0x11, 0)
	}
	if o.wasOff {
		b.set(0x27, 0x10, 0)
	}
}
