package sunsdr

import (
	"math"
	"sync"
	"time"
)

// The transmitter gets finished baseband samples, so SSB, AM, FM and CW are
// made here: 48 kHz audio in, complex samples at TXRate out.

const (
	micRate = 48000
	fold    = 48 // audio is processed in blocks of 1 ms
	ssbTaps = 511
	prefill = 60 * fold // collected before playing: rides out network jitter
	micMax  = 250 * fold
	peakOut = .9

	rsNum  = 625 // TXRate / micRate = 625/768
	rsDen  = 768
	rsTaps = 24

	cwDelay = 25 * time.Millisecond // from the key to the air, constant
	cwRise  = .005                  // seconds, raised cosine
)

type edge struct {
	at   time.Time
	down bool
}

type modulator struct {
	mu    sync.Mutex
	mic   []float32
	going bool
	mode  string
	keys  []edge
	gaps  int // times the audio ran out during this transmission
	over  int // samples thrown away because too many were waiting

	// only the transmit loop touches the rest
	cur    string
	taps   []complex64
	hist   []float32
	blocks [][fold]complex64 // look-ahead of the limiter
	peaks  []float32
	gain   float32
	fm     float64
	rs     [][rsTaps]float32
	rsIn   []complex64
	phase  int
	down   bool
	env    float64 // CW: position on the edge, 0..1
}

func newModulator() *modulator {
	m := &modulator{gain: 1, hist: make([]float32, ssbTaps-1), rsIn: make([]complex64, rsTaps-1), rs: make([][rsTaps]float32, rsNum)}
	for p := range m.rs {
		var sum float64
		var h [rsTaps]float64
		for k := range h {
			x := float64(k) - (rsTaps/2 - 1) - float64(p)/rsNum
			w := .5 + .5*math.Cos(math.Pi*x/(rsTaps/2)) // pass 0..10 kHz, stop from 27 kHz
			const fc = .75
			h[k] = fc * w
			if x != 0 {
				h[k] = math.Sin(math.Pi*fc*x) / (math.Pi * x) * w
			}
			sum += h[k]
		}
		for k := range h {
			m.rs[p][k] = float32(h[k] / sum)
		}
	}
	return m
}

func (m *modulator) write(x []float32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mic = append(m.mic, x...)
	if n := len(m.mic) - micMax; n > 0 {
		m.mic = m.mic[:copy(m.mic, m.mic[n:])]
		m.over += n
	}
}

func (m *modulator) reset() {
	m.mu.Lock()
	m.mic, m.going, m.keys, m.gaps, m.over = m.mic[:0], false, nil, 0, 0
	m.mu.Unlock()
}

// trim drops audio that has piled up before the radio was ready, or it would
// stay behind for the whole transmission.
func (m *modulator) trim() {
	m.mu.Lock()
	if n := len(m.mic) - prefill; n > 0 {
		m.mic = m.mic[:copy(m.mic, m.mic[n:])]
	}
	m.mu.Unlock()
}

func (m *modulator) setMode(s string) { m.mu.Lock(); m.mode = s; m.mu.Unlock() }

func (m *modulator) key(down bool) {
	m.mu.Lock()
	m.keys = append(m.keys, edge{time.Now(), down})
	m.mu.Unlock()
}

// start clears all filters for a new transmission.
func (m *modulator) start() {
	clear(m.hist)
	m.rsIn = m.rsIn[:rsTaps-1]
	clear(m.rsIn)
	m.blocks, m.peaks, m.gain, m.fm, m.phase, m.down, m.env, m.cur = nil, nil, 1, 0, 0, false, 0, ""
	m.mu.Lock()
	m.keys = nil
	m.mu.Unlock()
}

// band is the audio range transmitted in a mode, and whether it is one sideband.
func band(mode string) (lo, hi float64, side int) {
	switch mode {
	case "LSB":
		return 150, 2850, -1
	case "DIGL":
		return 80, 3500, -1
	case "DIGU", "RTTY":
		return 80, 3500, 1
	case "AM", "SAM":
		return 80, 3500, 0
	case "FM", "NFM", "DFM":
		return 200, 3000, 0
	}
	return 150, 2850, 1
}

func (m *modulator) design(mode string) {
	lo, hi, side := band(mode)
	c, bw := (lo+hi)/2, (hi-lo)/2
	m.taps = make([]complex64, ssbTaps)
	for i := range m.taps {
		x := float64(i) - (ssbTaps-1)/2
		w := .42 + .5*math.Cos(2*math.Pi*x/(ssbTaps-1)) + .08*math.Cos(4*math.Pi*x/(ssbTaps-1))
		h := 2 * bw / micRate
		if x != 0 {
			h = math.Sin(2*math.Pi*bw*x/micRate) / (math.Pi * x)
		}
		s, co := math.Sincos(2 * math.Pi * c * x / micRate)
		if side == 0 { // both sides: a real filter
			m.taps[i] = complex(float32(2*h*w*co), 0)
			continue
		}
		// The radio's transmit mixer turns the sidebands round: the upper one
		// has to be handed over as negative frequencies. block() applies the taps
		// without reversing them, so +side passes negative frequencies for USB.
		m.taps[i] = complex(float32(2*h*w*co), float32(float64(side)*2*h*w*s))
	}
}

// block makes 1 ms of baseband at 48 kHz.
func (m *modulator) block() (o [fold]complex64) {
	var a [fold]float32
	m.mu.Lock()
	mode := m.mode
	if m.going || len(m.mic) >= prefill {
		m.going = true
		n := copy(a[:], m.mic)
		m.mic = m.mic[:copy(m.mic, m.mic[n:])]
		if m.going = n == fold; !m.going {
			m.gaps++
		}
	}
	m.mu.Unlock()
	if mode != m.cur {
		m.cur = mode
		m.design(mode)
	}
	m.hist = append(m.hist, a[:]...)
	_, _, side := band(mode)
	for i := range o {
		x := m.hist[i : i+ssbTaps]
		var re, im float32
		for k, t := range m.taps {
			re += x[k] * real(t)
			im += x[k] * imag(t)
		}
		switch {
		case side != 0:
			o[i] = complex(re, im)
		case mode == "AM" || mode == "SAM":
			o[i] = complex(.45*(1+min(max(re, -.95), .95)), 0)
		default:
			dev := 2500.0
			m.fm += 2 * math.Pi * dev * float64(min(max(re, -1), 1)) / micRate
			s, c := math.Sincos(m.fm)
			o[i] = complex(float32(peakOut*c), float32(peakOut*s))
		}
	}
	m.fm = math.Mod(m.fm, 2*math.Pi)
	m.hist = m.hist[:copy(m.hist, m.hist[fold:])]
	return
}

// limited is block with a peak limiter that looks 5 ms ahead.
func (m *modulator) limited() [fold]complex64 {
	for len(m.blocks) < 6 {
		b := m.block()
		var p float32
		for _, v := range b {
			p = max(p, real(v)*real(v)+imag(v)*imag(v))
		}
		m.blocks, m.peaks = append(m.blocks, b), append(m.peaks, float32(math.Sqrt(float64(p))))
	}
	want := float32(1)
	for i, p := range m.peaks {
		if p*want > peakOut && p > 0 {
			// blocks further ahead leave time to get there gradually
			g := peakOut / p
			want = min(want, m.gain+(g-m.gain)/float32(max(i, 1)), 1)
			if i <= 1 {
				want = min(want, g)
			}
		}
	}
	if want > m.gain { // release within about 200 ms
		want = min(want, m.gain+(1-m.gain)*.01+.0005)
	}
	b := m.blocks[0]
	for i := range b {
		g := m.gain + (want-m.gain)*float32(i+1)/fold
		b[i] *= complex(g, 0)
	}
	m.gain = want
	m.blocks, m.peaks = append(m.blocks[:0:0], m.blocks[1:]...), append(m.peaks[:0:0], m.peaks[1:]...)
	return b
}

// packet fills one packet of samples that will go out at time at.
func (m *modulator) packet(o *[pktSamples]complex64, at time.Time) {
	m.mu.Lock()
	cw := m.mode == "CW"
	m.mu.Unlock()
	if cw {
		m.cwPacket(o, at)
		return
	}
	for i := range o {
		for len(m.rsIn) < rsTaps {
			b := m.limited()
			m.rsIn = append(m.rsIn, b[:]...)
		}
		var re, im float32
		for k, h := range &m.rs[m.phase] {
			re += real(m.rsIn[k]) * h
			im += imag(m.rsIn[k]) * h
		}
		if a := re*re + im*im; a > .97*.97 {
			g := .97 / float32(math.Sqrt(float64(a)))
			re, im = re*g, im*g
		}
		o[i] = complex(re, im)
		if m.phase += rsDen; m.phase >= rsNum {
			n := m.phase / rsNum
			m.phase -= n * rsNum
			for len(m.rsIn) < n+rsTaps {
				b := m.limited()
				m.rsIn = append(m.rsIn, b[:]...)
			}
			m.rsIn = m.rsIn[:copy(m.rsIn, m.rsIn[n:])]
		}
	}
}

// cwPacket keys a carrier on the tuned frequency, with soft edges and every
// element exactly as long as the key was down.
func (m *modulator) cwPacket(o *[pktSamples]complex64, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t0 := at.Add(-cwDelay)
	for i := range o {
		t := t0.Add(time.Duration(float64(i) / TXRate * 1e9))
		for len(m.keys) > 0 && !m.keys[0].at.After(t) {
			m.down = m.keys[0].down
			m.keys = m.keys[1:]
		}
		if m.down {
			m.env = min(m.env+1/(cwRise*TXRate), 1)
		} else {
			m.env = max(m.env-1/(cwRise*TXRate), 0)
		}
		o[i] = complex(float32(peakOut*(.5-.5*math.Cos(math.Pi*m.env))), 0)
	}
}
