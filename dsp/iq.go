package dsp

import (
	"math"
	"sync/atomic"
)

// A stream that is narrow and complex already, like the DAX IQ of a FlexRadio: every listener takes his frequency out of it
// directly, without the large FFT of the wideband path.

// NewIQReceiver makes a receiver for complex samples at rate, a multiple of 24 kHz. Feed it with WriteIQ;
// RxParams.Freq is the distance from the middle.
func NewIQReceiver(rate float64, cal *atomic.Uint64, out func([]float32)) *Receiver {
	return newReceiver(rate, cal, out)
}

// WriteIQ takes the next samples, from one goroutine. x is left as it is.
func (r *Receiver) WriteIQ(x []complex64) {
	p := r.par.Load()
	if p == nil {
		return
	}
	if cap(r.mix) < len(x) {
		r.mix = make([]complex64, len(x))
	}
	m := r.mix[:len(x)]
	st := -2 * math.Pi * p.Freq / r.rate
	s, c := math.Sincos(r.nco)
	ds, dc := math.Sincos(st)
	o, d := complex(c, s), complex(dc, ds)
	for i, v := range x {
		m[i] = v * complex64(o)
		o *= d
	}
	r.nco = math.Mod(r.nco+st*float64(len(x)), 2*math.Pi)
	r.process(m)
}

// Resampler turns the 24 kHz audio of a receiver into another rate.
type Resampler struct {
	step  float64
	table [][stretchTaps]float32
	buf   []float32
	pos   float64
}

func NewResampler(hz float64) *Resampler {
	return &Resampler{step: AudioRate / hz, table: stretchTable(.47 * min(1, hz/AudioRate))}
}

// Run appends to out what a completes.
func (s *Resampler) Run(a, out []float32) []float32 {
	s.buf = append(s.buf, a...)
	for {
		at := int(s.pos)
		if at+stretchTaps > len(s.buf) {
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
		out = append(out, v)
		s.pos += s.step
	}
	n := min(int(s.pos), len(s.buf))
	s.buf = s.buf[:copy(s.buf, s.buf[n:])]
	s.pos -= float64(n)
	return out
}

// IQSpec is the spectrum of a whole complex stream, one for all who look at it.
type IQSpec struct {
	fft     *FFT
	win     []float32
	buf     []complex64
	fill    int
	pow     []float32
	sum, at int // spectra in pow, samples since the last row
	row     []float32
}

func NewIQSpec(n int) *IQSpec {
	return &IQSpec{fft: plan(n), win: blackmanHarris(n), buf: make([]complex64, n), pow: make([]float32, n), row: make([]float32, n)}
}

// Write calls out with a row in dB (a carrier of amplitude 1 is 0 dB) from the lowest frequency to the highest, as soon as at
// least every samples have come since the last one. The row is only valid during the call.
func (s *IQSpec) Write(x []complex64, every int, out func([]float32)) {
	n := len(s.buf)
	for len(x) > 0 {
		k := copy(s.buf[s.fill:], x)
		x = x[k:]
		s.at += k
		if s.fill += k; s.fill < n {
			return
		}
		s.fill = 0
		for i, w := range s.win {
			s.buf[i] = complex(real(s.buf[i])*w, imag(s.buf[i])*w)
		}
		s.fft.Forward(s.buf)
		for i, v := range s.buf {
			s.pow[i] += real(v)*real(v) + imag(v)*imag(v)
		}
		if s.sum++; s.at < every {
			continue
		}
		for i := range s.row {
			s.row[i] = float32(10 * math.Log10(float64(s.pow[(i+n/2)&(n-1)])/float64(s.sum)+1e-20))
		}
		clear(s.pow)
		s.sum, s.at = 0, 0
		out(s.row)
	}
}
