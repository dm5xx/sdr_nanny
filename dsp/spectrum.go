package dsp

import (
	"math"
	"sync"
	"sync/atomic"
)

// Spectra for the panadapters. Wide pans share one windowed FFT over raw ADC
// samples per frame; narrow pans run their own FFT on a zoomed channel.

// SnapN raw samples give 234 Hz bins at 61.44 MS/s.
const SnapN = 262144

var snapWin = sync.OnceValue(func() []float32 { return blackmanHarris(SnapN) })

// blackmanHarris returns the 4-term window (-92 dB sidelobes) scaled to unit
// coherent gain.
func blackmanHarris(n int) []float32 {
	w := make([]float32, n)
	for i := range w {
		x := 2 * math.Pi * float64(i) / float64(n)
		w[i] = float32((.35875 - .48829*math.Cos(x) + .14128*math.Cos(2*x) - .01168*math.Cos(3*x)) / .35875 / float64(n))
	}
	return w
}

// WideSpec is the full 0..fs/2 power spectrum of one snapshot, in dBFS power
// (linear, full-scale sine = 1).
type WideSpec struct {
	fs             float64
	fft            *BigFFT
	raw            []int16
	xr, xi, zr, zi []float32
	tw             []complex64
	Pow            []float32
}

func NewWideSpec(fs float64) *WideSpec {
	n := SnapN / 2
	s := &WideSpec{fs: fs, fft: NewBigFFT(n), raw: make([]int16, SnapN), xr: make([]float32, n), xi: make([]float32, n),
		zr: make([]float32, n), zi: make([]float32, n), tw: make([]complex64, n), Pow: make([]float32, n)}
	for k := range s.tw {
		si, c := math.Sincos(-2 * math.Pi * float64(k) / SnapN)
		s.tw[k] = complex(float32(c), float32(si))
	}
	return s
}

// Update takes a new snapshot; false means the stream has stalled.
func (s *WideSpec) Update(w *Wideband, stop <-chan struct{}) bool {
	if !w.Snapshot(s.raw, stop) {
		return false
	}
	split(s.raw, s.xr, s.xi)
	win := snapWin()
	const k = 2.0 / 32768
	for i := range s.xr {
		s.xr[i] *= win[2*i] * k
		s.xi[i] *= win[2*i+1] * k
	}
	s.fft.Transform(s.xr, s.xi, s.zr, s.zi)
	n := len(s.Pow)
	for i := range s.Pow {
		j := (n - i) & (n - 1)
		ar, ai, br, bi := s.zr[i], s.zi[i], s.zr[j], -s.zi[j]
		er, ei := .5*(ar+br), .5*(ai+bi)
		or, oi := .5*(ai-bi), -.5*(ar-br)
		t := s.tw[i]
		re := er + or*real(t) - oi*imag(t)
		im := ei + or*imag(t) + oi*real(t)
		s.Pow[i] = re*re + im*im
	}
	return true
}

// Render writes n pixels of the span centred on c, in dBFS.
func (s *WideSpec) Render(c, span float64, out []float32) {
	bin := s.fs / SnapN
	render(out, (c-span/2)/bin, span/bin/float64(len(out)), func(i int) float32 {
		if i < 0 {
			i = -i
		}
		if i >= len(s.Pow) {
			return 0
		}
		return s.Pow[i]
	})
}

// render maps bins to pixels: the strongest bin inside a pixel wins, so narrow
// carriers keep their true level at any zoom; between bins it interpolates.
// first is the bin position of the left edge, step the bins per pixel.
func render(out []float32, first, step float64, at func(int) float32) {
	for p := range out {
		var v float32
		mid := first + (float64(p)+.5)*step
		if step > 1 {
			a, b := int(math.Ceil(mid-step/2)), int(math.Ceil(mid+step/2))
			for i := a; i < b; i++ {
				v = max(v, at(i))
			}
		} else {
			f := math.Floor(mid)
			t := float32(mid - f)
			v = at(int(f))*(1-t) + at(int(f)+1)*t
		}
		out[p] = float32(10 * math.Log10(float64(v)+1e-20))
	}
}

// ZoomSpec makes the spectrum of a narrow pan from its own channel.
type ZoomSpec struct {
	fs   float64
	Ch   *Channel
	mu   sync.Mutex
	ring []complex64
	pos  int
	have int

	key  atomic.Pointer[zoomKey]
	buf  []complex64
	win  []float32
	fft  *FFT
	work []float32
}

type zoomKey struct {
	c float64
	m int
}

const zoomMax = 32768

// MaxZoomSpan is the widest span ZoomSpec can show at ADC rate fs.
func MaxZoomSpan(fs float64) float64 { return Usable(fs, 2048) }

func NewZoomSpec(fs float64) *ZoomSpec {
	z := &ZoomSpec{fs: fs, ring: make([]complex64, zoomMax)}
	z.Ch = NewChannel(func(x []complex64) {
		z.mu.Lock()
		for _, v := range x {
			z.ring[z.pos] = v
			z.pos = (z.pos + 1) & (zoomMax - 1)
		}
		z.have = min(z.have+len(x), zoomMax)
		z.mu.Unlock()
	})
	return z
}

// Idle stops the channel until the next Render.
func (z *ZoomSpec) Idle() {
	if z.key.Swap(nil) != nil {
		z.Ch.Stop()
	}
}

// Render writes the span centred on c in dBFS; false until enough signal has
// arrived after a change of centre or zoom.
func (z *ZoomSpec) Render(c, span float64, out []float32) bool {
	m := 128
	for Usable(z.fs, m) < span && m < 2048 {
		m *= 2
	}
	k := zoomKey{c, m}
	if o := z.key.Load(); o == nil || *o != k {
		z.key.Store(&k)
		z.Ch.Tune(z.fs, c, m)
		// Samples from before the change belong to another frequency. A short pan
		// drag keeps showing data because only the FFT length below adapts.
		z.mu.Lock()
		z.have = -m // the filter's own run-in
		z.mu.Unlock()
	}
	rate := Rate(z.fs, m)
	n := 256
	for float64(n) < 1.5*rate*float64(len(out))/span && n < zoomMax {
		n *= 2
	}
	z.mu.Lock()
	for n > max(z.have, 256) {
		n /= 2
	}
	if z.have < n {
		z.mu.Unlock()
		return false
	}
	if cap(z.buf) < n {
		z.buf = make([]complex64, zoomMax)
	}
	b := z.buf[:n]
	st := (z.pos - n) & (zoomMax - 1)
	k1 := copy(b, z.ring[st:])
	copy(b[k1:], z.ring)
	z.mu.Unlock()
	if len(z.win) != n {
		z.win, z.fft = blackmanHarris(n), plan(n)
	}
	for i, w := range z.win {
		b[i] = complex(real(b[i])*w, imag(b[i])*w)
	}
	z.fft.Forward(b)
	bin := rate / float64(n)
	render(out, -span/2/bin, span/bin/float64(len(out)), func(i int) float32 {
		if i < -n/2 || i >= n/2 {
			return 0
		}
		v := b[i&(n-1)]
		return real(v)*real(v) + imag(v)*imag(v)
	})
	return true
}
