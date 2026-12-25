package dsp

import (
	"math"
	"sync"
	"testing"
	"time"
)

const fs = 61440000.0

// run pushes seconds of a synthetic ADC signal through a channel.
func run(t testing.TB, m int, tune float64, sec float64, sig func(n int) float64) []complex64 {
	w := NewWideband(2)
	var mu sync.Mutex
	var got []complex64
	c := NewChannel(func(x []complex64) { mu.Lock(); got = append(got, x...); mu.Unlock() })
	c.Tune(fs, tune, m)
	w.Add(c)
	buf := make([]int16, 50000)
	n := 0
	for float64(n) < sec*fs {
		for i := range buf {
			buf[i] = int16(math.Round(sig(n)))
			n++
		}
		w.Write(buf)
		for len(w.free) < 3 {
			time.Sleep(time.Millisecond)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if w.Lost.Load() != 0 {
		t.Fatal("lost blocks")
	}
	mu.Lock()
	defer mu.Unlock()
	return got
}

func tone(f, amp float64) func(int) float64 {
	return func(n int) float64 {
		return amp * math.Cos(2*math.Pi*math.Mod(f/fs*float64(n), 1))
	}
}

// level measures |tone at df| in dB and everything else relative to it.
func level(x []complex64, rate, df float64) (db, rest float64) {
	x = x[len(x)/4:]
	var s complex128
	var p, ws float64
	for i, v := range x {
		w := .5 - .5*math.Cos(2*math.Pi*float64(i)/float64(len(x)-1))
		si, co := math.Sincos(-2 * math.Pi * math.Mod(df/rate*float64(i), 1))
		s += complex128(v) * complex(co*w, si*w)
		ws += w
		p += float64(real(v))*float64(real(v)) + float64(imag(v))*float64(imag(v))
	}
	s /= complex(ws, 0)
	a := real(s)*real(s) + imag(s)*imag(s)
	return 10 * math.Log10(a), 10 * math.Log10(math.Abs(p/float64(len(x))-a)/a)
}

func TestChannelTone(t *testing.T) {
	for _, c := range []struct {
		m        int
		tune, df float64
	}{{256, 14.074e6, 1500}, {128, 7.1001e6, -12345}, {256, 3.6e6 + 77, 40000}, {512, 28.5e6 + 123, -99000}, {128, 0.2e6, 700}} {
		x := run(t, c.m, c.tune, .06, tone(c.tune+c.df, 16384))
		db, rest := level(x, Rate(fs, c.m), c.df)
		t.Logf("m=%d tune=%.0f df=%.0f: %.3f dBFS, spurious+noise %.1f dB", c.m, c.tune, c.df, db, rest)
		if math.Abs(db+6.02) > .05 || rest > -75 {
			t.Errorf("bad level or purity")
		}
	}
}

func TestChannelRejection(t *testing.T) {
	// A strong signal well outside the channel must not alias into it.
	for _, off := range []float64{64000, 90000, 1e6, -5e6} {
		x := run(t, 256, 14.1e6, .03, tone(14.1e6+off, 30000))
		var p float64
		for _, v := range x[len(x)/4:] {
			p += float64(real(v))*float64(real(v)) + float64(imag(v))*float64(imag(v))
		}
		db := 10 * math.Log10(p/float64(len(x)*3/4))
		t.Logf("off %.0f: %.1f dBFS", off, db)
		if db > -85 {
			t.Error("alias")
		}
	}
}

func BenchmarkWideband(b *testing.B) { // time per second of ADC data, 4 slices + 1 pan
	w := NewWideband(1)
	for i := range 5 {
		c := NewChannel(func([]complex64) {})
		c.Tune(fs, 5e6+float64(i)*3e6+100, []int{256, 256, 256, 256, 1024}[i])
		w.Add(c)
	}
	bl := <-w.free
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bl.n = w.n
		w.n++
		w.order <- bl
		w.work <- bl
		bl = <-w.free
	}
	b.ReportMetric(float64(b.Elapsed().Seconds())/float64(b.N)*fs/Hop*100, "%core")
}

// After dropped blocks the channel must keep its timing and phase.
func TestLostBlocks(t *testing.T) {
	w := NewWideband(1)
	var mu sync.Mutex
	var got []complex64
	c := NewChannel(func(x []complex64) { mu.Lock(); got = append(got, x...); mu.Unlock() })
	c.Tune(fs, 14.1e6, 256)
	w.Add(c)
	sig := tone(14.1e6+3000, 16384)
	buf := make([]int16, 10007)
	var held []*block
	n := 0
	for n < Hop*60 {
		if n/Hop == 20 && held == nil {
			for range cap(w.free) - 1 {
				held = append(held, <-w.free)
			}
		}
		if n/Hop == 27 && len(held) > 0 {
			for _, b := range held {
				w.free <- b
			}
			held = held[:0]
		}
		for i := range buf {
			buf[i] = int16(sig(n))
			n++
		}
		w.Write(buf)
		if len(held) == 0 {
			for len(w.free) < 3 {
				time.Sleep(time.Millisecond)
			}
		}
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if w.Lost.Load() == 0 {
		t.Fatal("nothing was lost")
	}
	if want := int(w.Blocks.Load()) * 192; len(got) != want {
		t.Errorf("%d samples, want %d", len(got), want)
	}
	// Every sample is either silence (lost) or exactly the reference tone.
	bad, zero := 0, 0
	ref := got[192*10]
	for i := 192 * 10; i < len(got); i++ {
		if got[i] == 0 {
			zero++
			continue
		}
		s, co := math.Sincos(2 * math.Pi * math.Mod(3000.0/120000*float64(i-192*10), 1))
		if d := got[i] - ref*complex(float32(co), float32(s)); math.Hypot(float64(real(d)), float64(imag(d))) > .01 {
			bad++
		}
	}
	t.Logf("%d blocks lost, %d silent samples, %d wrong", w.Lost.Load(), zero, bad)
	if bad > 0 || int64(zero) != w.Lost.Load()*192 {
		t.Error("discontinuity")
	}
}
