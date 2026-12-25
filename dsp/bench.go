package dsp

import (
	"errors"
	"math"
	"math/rand"
	"runtime"
	"sync/atomic"
	"time"
)

// SelfTest checks the SIMD transform against the plain one.
func SelfTest() error {
	if fftOK() {
		return nil
	}
	return errors.New("Selbsttest der Signalverarbeitung fehlgeschlagen")
}

func fftOK() bool {
	const n = 32768
	raw := make([]int16, 2*n)
	for i := range raw {
		raw[i] = int16(rand.Intn(65536) - 32768)
	}
	xr, xi, yr, yi := make([]float32, n), make([]float32, n), make([]float32, n), make([]float32, n)
	split(raw, xr, xi)
	NewBigFFT(n).Transform(xr, xi, yr, yi)
	c := make([]complex64, n)
	for i := range c {
		c[i] = complex(float32(raw[2*i]), float32(raw[2*i+1]))
	}
	NewFFT(n).Forward(c)
	var e, p float64
	for i, v := range c {
		dr, di := float64(real(v)-yr[i]), float64(imag(v)-yi[i])
		e += dr*dr + di*di
		p += float64(real(v))*float64(real(v)) + float64(imag(v))*float64(imag(v))
	}
	return e < p*1e-9
}

// Bench measures the full receive chain. It returns how many times faster than
// real time one worker is, and all workers together.
func Bench(fs float64, workers int, d time.Duration) (one, all float64) {
	if workers <= 0 {
		workers = min(max(runtime.NumCPU()-1, 1), 4)
	}
	for i, n := range []int{1, workers} {
		w := NewWideband(n)
		for k := range 6 {
			var c *Channel
			if k < 4 {
				var cal atomic.Uint64
				r := NewReceiver(fs, &cal, func([]float32) {})
				r.SetParams(RxParams{Freq: 7.1e6 * float64(k+1), Mode: "USB", Lo: 100, Hi: 2900, AGC: "med", AGCT: 65})
				c = r.Ch
			} else {
				c = NewZoomSpec(fs).Ch
				c.Tune(fs, 3.6e6*float64(k), 1024)
			}
			w.Add(c)
		}
		blocks := 0
		for b := range cap(w.free) {
			_ = b
			x := <-w.free
			for j := range x.in {
				x.in[j] = int16(rand.Intn(2000) - 1000)
			}
			w.free <- x
		}
		start := time.Now()
		for time.Since(start) < d/2 {
			b := <-w.free
			b.n = w.n
			w.n++
			w.order <- b
			w.work <- b
			blocks++
		}
		r := float64(blocks) * Hop / fs / time.Since(start).Seconds()
		if math.IsNaN(r) {
			r = 0
		}
		if i == 0 {
			one = r
		} else {
			all = r
		}
		w.Shutdown()
	}
	return
}
