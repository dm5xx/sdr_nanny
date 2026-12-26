package dsp

import "math"

// Stretcher turns audio that arrives over the internet in uneven lumps, at the
// clock of a distant receiver, into a steady 24 kHz stream. It holds back a
// little audio for the pauses and runs up to 0.05 % faster or slower, so that
// this store neither runs dry nor grows. Not safe for concurrent use.
type Stretcher struct {
	Target float64 // seconds held back
	rate   float64
	table  [][stretchTaps]float32
	buf    []float32
	pos    float64
	run    bool
}

const (
	stretchTaps   = 32
	stretchPhases = 256
	stretchPull   = 5e-4 // the largest change of speed: 0.7 Hz at 1.5 kHz
)

// SetRate tells the sample rate of what Push brings, and starts afresh.
func (s *Stretcher) SetRate(hz float64) {
	s.rate, s.buf, s.pos, s.run = hz, nil, 0, false
	s.table = stretchTable(.47 * min(1, AudioRate/hz))
}

// stretchTable holds a low-pass for every fraction of a sample; fc is its edge in cycles per sample.
func stretchTable(fc float64) [][stretchTaps]float32 {
	t := make([][stretchTaps]float32, stretchPhases+1)
	for p := range t {
		var h [stretchTaps]float64
		var sum float64
		for k := range h {
			x := float64(k-stretchTaps/2+1) - float64(p)/stretchPhases
			v := 2 * fc
			if math.Abs(x) > 1e-9 {
				v = math.Sin(2*math.Pi*fc*x) / (math.Pi * x)
			}
			h[k] = v * kaiser(min(max(x/stretchTaps+.5, 0), 1), 7)
			sum += h[k]
		}
		for k := range h {
			t[p][k] = float32(h[k] / sum)
		}
	}
	return t
}

// Push takes received audio. After a long pause it may come all at once: then
// the oldest is dropped, because nobody wants to listen a second behind.
func (s *Stretcher) Push(x []float32) {
	if s.rate == 0 {
		return
	}
	s.buf = append(s.buf, x...)
	if s.Held() > 3*s.Target {
		drop := int(s.pos + (s.Held()-s.Target)*s.rate)
		s.buf = s.buf[:copy(s.buf, s.buf[min(drop, len(s.buf)):])]
		s.pos = 0
	}
}

// Held is the audio in store, in seconds.
func (s *Stretcher) Held() float64 { return (float64(len(s.buf)) - s.pos) / s.rate }

// Pull fills out, with silence while there is nothing to play.
func (s *Stretcher) Pull(out []float32) {
	clear(out)
	if s.rate == 0 || !s.run && s.Held() < s.Target {
		return
	}
	s.run = true
	off := (s.Held() - s.Target) / s.Target
	step := s.rate / AudioRate * (1 + stretchPull*min(max(off, -1), 1))
	for i := range out {
		at := int(s.pos)
		if at+stretchTaps > len(s.buf) {
			s.run = false // ran dry: fill up first
			break
		}
		f := (s.pos - float64(at)) * stretchPhases
		p := int(f)
		mix := float32(f - float64(p))
		a, b, x := &s.table[p], &s.table[p+1], s.buf[at:at+stretchTaps]
		var v float32
		for k, y := range x {
			v += y * (a[k] + (b[k]-a[k])*mix)
		}
		out[i] = v
		s.pos += step
	}
	n := int(s.pos)
	s.buf = s.buf[:copy(s.buf, s.buf[n:])]
	s.pos -= float64(n)
}

// Plot draws n points of a spectrum that reaches from lo to hi into a
// panadapter; what lies outside becomes -200.
func Plot(n int, at func(int) float64, lo, hi, centre, span float64, out []float32) {
	pt := func(k float64) float64 {
		return (centre - span/2 + k*span/float64(len(out)) - lo) / (hi - lo) * float64(n)
	}
	for i := range out {
		out[i] = -200
		a, b := pt(float64(i)), pt(float64(i+1)) // the pixel's edges in points
		m := (a + b) / 2
		if m < 0 || m >= float64(n) {
			continue
		}
		v := math.Inf(-1)
		if b-a > .5 { // the strongest: between two points a narrow carrier would fade
			for k := max(int(a), 0); k < min(int(math.Ceil(b)), n); k++ {
				v = max(v, at(k))
			}
		} else {
			k := min(max(m-.5, 0), float64(n-1))
			j := int(k)
			v = at(j)
			if j+1 < n {
				v += (at(j+1) - v) * (k - float64(j))
			}
		}
		out[i] = float32(v)
	}
}
