package dsp

import (
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func audioOf(t testing.TB, p RxParams, sec float64, sig func(int) float64) ([]float32, *Receiver) {
	w := NewWideband(2)
	var mu sync.Mutex
	var got []float32
	var cal atomic.Uint64
	r := NewReceiver(fs, &cal, func(x []float32) { mu.Lock(); got = append(got, x...); mu.Unlock() })
	r.SetParams(p)
	w.Add(r.Ch)
	buf := make([]int16, 65536)
	for n := 0; float64(n) < sec*fs; {
		for i := range buf {
			buf[i] = int16(math.Round(max(-32768, min(32767, sig(n)))))
			n++
		}
		w.Write(buf)
		for len(w.free) < 3 {
			time.Sleep(200 * time.Microsecond)
		}
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	return got, r
}

// af returns the amplitude (dB) at f and what is left after removing it,
// relative to it.
func af(x []float32, f float64) (float64, float64) {
	h := x[len(x)/2:]
	var cs, sn, ww float64
	at := func(i int) (float64, float64, float64) {
		s, c := math.Sincos(2 * math.Pi * f / AudioRate * float64(i))
		return .5 - .5*math.Cos(2*math.Pi*float64(i)/float64(len(h)-1)), c, s
	}
	for i, v := range h {
		w, c, s := at(i)
		cs, sn, ww = cs+w*c*float64(v), sn+w*s*float64(v), ww+w
	}
	cs, sn = 2*cs/ww, 2*sn/ww
	var e float64
	for i, v := range h {
		w, c, s := at(i)
		d := float64(v) - cs*c - sn*s
		e += w * d * d
	}
	a2 := cs*cs + sn*sn
	return 10 * math.Log10(a2), 10 * math.Log10(e/ww/(a2/2))
}

func TestDemod(t *testing.T) {
	const f0 = 14.2e6 + 37
	base := RxParams{Freq: f0, AGC: "fast", AGCT: 65, Pitch: 600, Mark: 2125}
	mk := func(mode string, lo, hi float64) RxParams { p := base; p.Mode, p.Lo, p.Hi = mode, lo, hi; return p }
	am := func(n int) float64 {
		ts := float64(n) / fs
		return 3000 * (1 + .5*math.Sin(2*math.Pi*1000*ts)) * math.Cos(2*math.Pi*math.Mod((f0+3)*ts, 1))
	}
	fmSig := func(n int) float64 {
		ts := float64(n) / fs
		return 3000 * math.Cos(2*math.Pi*math.Mod(f0*ts, 1)+3*math.Sin(2*math.Pi*1000*ts))
	}
	for _, c := range []struct {
		name string
		p    RxParams
		sig  func(int) float64
		f    float64
	}{
		{"USB", mk("USB", 100, 2900), tone(f0+1000, 3000), 1000},
		{"LSB", mk("LSB", -2900, -100), tone(f0-1000, 3000), 1000},
		{"CW", mk("CW", -200, 200), tone(f0+50, 3000), 650},
		{"RTTY mark", mk("RTTY", -335, 165), tone(f0, 3000), 2125},
		{"RTTY space", mk("RTTY", -335, 165), tone(f0-170, 3000), 2295},
		{"AM", mk("AM", -4000, 4000), am, 1000},
		{"SAM", mk("SAM", -4000, 4000), am, 1000},
		{"DFM", mk("DFM", -8000, 8000), fmSig, 1000},
		{"FM", mk("FM", -8000, 8000), fmSig, 1000},
	} {
		x, r := audioOf(t, c.p, .5, c.sig)
		db, rest := af(x, c.f)
		t.Logf("%-10s %6.0f Hz: %6.1f dBFS, distortion+noise %6.1f dB, S-meter %.1f dBFS", c.name, c.f, db, rest, r.SMeter())
		if db < -30 || db > -5 || rest > -40 {
			t.Errorf("%s: bad audio", c.name)
		}
		if c.name == "USB" && math.Abs(r.SMeter()-20*math.Log10(3000./32768)) > .1 {
			t.Error("S-meter off")
		}
	}
}

func TestSideband(t *testing.T) {
	p := RxParams{Freq: 7.1e6, Mode: "LSB", Lo: -2900, Hi: -100, AGC: "off", AGCOff: 50}
	_, a := audioOf(t, p, .3, tone(7.1e6-1000, 10000))
	_, b := audioOf(t, p, .3, tone(7.1e6+1000, 10000))
	t.Logf("opposite sideband: %.1f dB", b.SMeter()-a.SMeter())
	if b.SMeter()-a.SMeter() > -70 {
		t.Error("sideband rejection")
	}
}

func TestSpectrum(t *testing.T) {
	w := NewWideband(2)
	z := NewZoomSpec(fs)
	w.Add(z.Ch)
	const f1, f2 = 14.0740e6, 7.03e6
	stop := make(chan struct{})
	go func() {
		buf := make([]int16, 65536)
		a, b := tone(f1, 328), tone(f2, 32.8)
		for n := 0; ; {
			for i := range buf {
				buf[i] = int16(math.Round(a(n) + b(n) + rand.Float64() - .5))
				n++
			}
			w.Write(buf)
			select {
			case <-stop:
				return
			default:
			}
			for len(w.free) < 3 {
				time.Sleep(200 * time.Microsecond)
			}
		}
	}()
	defer close(stop)
	s := NewWideSpec(fs)
	if !s.Update(w, nil) {
		t.Fatal("no snapshot")
	}
	peak := func(x []float32) (int, float32) {
		k := 0
		for i, v := range x {
			if v > x[k] {
				k = i
			}
		}
		return k, x[k]
	}
	for _, c := range []struct{ c, span, f, want float64 }{
		{14.1e6, 14.7e6, f1, -40}, {14.1e6, 1e6, f1, -40}, {7.1e6, 2e6, f2, -60}, {14.05e6, 200e3, f1, -40}, {14.0745e6, 5e3, f1, -40}, {7.04e6, 48e3, f2, -60}} {
		out := make([]float32, 1500)
		if c.span > MaxZoomSpan(fs) {
			s.Render(c.c, c.span, out)
		} else {
			z.Render(c.c, c.span, out)
			for i := 0; i < 40; i++ { // slow synthetic signal: wait for a full window
				time.Sleep(250 * time.Millisecond)
				z.Render(c.c, c.span, out)
				if z.have >= zoomMax/4 {
					break
				}
			}
			z.Render(c.c, c.span, out)
		}
		k, v := peak(out)
		f := c.c - c.span/2 + (float64(k)+.5)*c.span/1500
		t.Logf("span %8.0f: peak %.1f dBFS (want %.0f) at %+.0f Hz off, %.0f Hz/pixel", c.span, v, c.want, f-c.f, c.span/1500)
		if math.Abs(float64(v)-c.want) > 1 || math.Abs(f-c.f) > max(c.span/1500*1.01, 240) {
			t.Error("wrong")
		}
	}
}

// The automatic AGC threshold puts the noise below full level, finds it again on another band, and does not take a
// steady station or the silence while transmitting for the noise.
func TestAutoThreshold(t *testing.T) {
	const sec = AudioRate / aBlock
	n, p, cal := noise{}, &RxParams{RF: 7.1e6, Mode: "LSB"}, 0.
	run := func(s int, level func(i int) float64) (k float64) {
		for i := range s * sec {
			k = n.add(p, cal, level(i))
		}
		return
	}
	db := func(k, want float64) {
		t.Helper()
		if d := 20 * math.Log10(k/want); math.Abs(d) > 1.5 {
			t.Errorf("%.1f dB away", d)
		}
	}
	flat := func(v float64) func(int) float64 { return func(int) float64 { return v } }
	db(run(2, flat(.001)), .0025)
	speech := func(i int) float64 { // syllables with pauses
		if i%sec < sec*7/10 {
			return .5
		}
		return .001
	}
	db(run(30, speech), .0025)
	db(run(25, flat(.004)), .01) // the noise has risen
	run(5, flat(0))
	db(run(1, flat(.004)), .01) // a gap in the stream
	run(25, flat(.004))
	n.add(p, cal, .0001) // the filters run out, then nothing comes
	n.add(p, cal, 5e-9)
	db(run(1, flat(.004)), .01)
	cal = -20 // 20 dB more gain
	db(run(1, flat(.04)), .1)
	cal = 0
	db(run(1, flat(.004)), .01)
	run(25, flat(.5)) // a carrier; what comes after it is not lost
	if k := run(2, flat(.004)); k > .015 {
		t.Errorf("still %.3f after a carrier", k)
	}
	run(25, flat(.0005*20))
	p = &RxParams{RF: 14.1e6, Mode: "LSB"} // the same place in the stream of a tuner
	db(run(2, flat(.0005)), .00125)        // another band, at once

	rnd := rand.New(rand.NewSource(1))
	hiss := func(int) float64 { return rnd.NormFloat64() * 20 }
	q := RxParams{Freq: 7.1e6, Mode: "USB", Lo: 100, Hi: 2900, AGC: "med", AGCT: 100}
	rms := func(x []float32) float64 {
		var e float64
		x = x[len(x)/2:]
		for _, v := range x {
			e += float64(v * v)
		}
		return 10 * math.Log10(e/float64(len(x)))
	}
	loud, _ := audioOf(t, q, 1.5, hiss)
	q.AGCAuto = true
	soft, r := audioOf(t, q, 1.5, hiss)
	if d := rms(loud) - rms(soft); d < 3 || d > 12 || r.AutoAGCT() < 1 || r.AutoAGCT() > 100 {
		t.Errorf("noise %.1f dB softer, threshold %.0f", d, r.AutoAGCT())
	}
}
