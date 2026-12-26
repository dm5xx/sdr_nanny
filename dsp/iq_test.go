package dsp

import (
	"math"
	"sync/atomic"
	"testing"
)

// carriers makes n complex samples; each entry is frequency and amplitude.
func carriers(rate float64, n, from int, l ...[2]float64) []complex64 {
	x := make([]complex64, n)
	for i := range x {
		for _, c := range l {
			s, co := math.Sincos(2 * math.Pi * math.Mod(c[0]*float64(from+i)/rate, 1))
			x[i] += complex(float32(c[1]*co), float32(c[1]*s))
		}
	}
	return x
}

// strongest is the strongest frequency in audio and how far it stands above everything 100 Hz away.
func strongest(a []float32, rate float64) (hz, db float64) {
	n := 8192
	x := make([]complex64, n)
	w := blackmanHarris(n)
	for i := range x {
		x[i] = complex(a[len(a)-n+i]*w[i], 0)
	}
	NewFFT(n).Forward(x)
	pw := func(i int) float64 { return float64(real(x[i])*real(x[i]) + imag(x[i])*imag(x[i])) }
	best := 1
	for i := range n / 2 {
		if pw(i) > pw(best) {
			best = i
		}
	}
	rest := 1e-30
	for i := range n / 2 {
		if math.Abs(float64(i-best))*rate/float64(n) > 100 {
			rest = max(rest, pw(i))
		}
	}
	return float64(best) * rate / float64(n), 10 * math.Log10(pw(best)/rest)
}

func TestIQReceiver(t *testing.T) {
	for _, rate := range []float64{24e3, 48e3, 96e3, 192e3} {
		var cal atomic.Uint64
		var got []float32
		r := NewIQReceiver(rate, &cal, func(a []float32) { got = append(got, a...) })
		at := rate / 5
		r.SetParams(RxParams{Freq: at, Mode: "USB", Lo: 300, Hi: 3000, AGC: "med", AGCT: 40})
		for i := 0; i < int(rate)*2; i += 512 {
			// The wanted tone, and the same strength on the other sideband and at the mirror frequency.
			r.WriteIQ(carriers(rate, 512, i, [2]float64{at + 1000, .01}, [2]float64{at - 1500, .01}, [2]float64{-at - 700, .01}))
		}
		if n := len(got); math.Abs(float64(n)-2*AudioRate) > 2*aBlock {
			t.Errorf("%.0f: %d Werte", rate, n)
		}
		if hz, db := strongest(got, AudioRate); math.Abs(hz-1000) > 4 || db < 50 {
			t.Errorf("%.0f: %.0f Hz, %.0f dB über dem Rest", rate, hz, db)
		}
		if m := r.SMeter(); math.Abs(m+40) > 1 {
			t.Errorf("%.0f: S-Meter %.1f statt -40", rate, m)
		}
	}
}

func TestResampler(t *testing.T) {
	for _, hz := range []float64{8000, 11025, 12000, 24000, 44100, 48000} {
		r := NewResampler(hz)
		var out []float32
		for i := 0; i < 3*AudioRate; i += aBlock {
			a := make([]float32, aBlock)
			for k := range a {
				a[k] = float32(.5 * math.Sin(2*math.Pi*1000*float64(i+k)/AudioRate))
				if hz == 12000 {
					a[k] += float32(.5 * math.Sin(2*math.Pi*9000*float64(i+k)/AudioRate)) // would come out at 3 kHz
				}
			}
			out = r.Run(a, out)
		}
		if math.Abs(float64(len(out))-3*hz) > hz/50 {
			t.Errorf("%.0f: %d Werte", hz, len(out))
		}
		if f, db := strongest(out, hz); math.Abs(f-1000) > 6 || db < 55 {
			t.Errorf("%.0f: %.0f Hz, %.0f dB", hz, f, db)
		}
	}
}

func TestIQSpec(t *testing.T) {
	const n, rate = 4096, 192e3
	s := NewIQSpec(n)
	rows := 0
	for i := 0; i < rate; i += 512 {
		s.Write(carriers(rate, 512, i, [2]float64{rate / 4, .1}), 8000, func(row []float32) {
			rows++
			best := 0
			for k := range row {
				if row[k] > row[best] {
					best = k
				}
			}
			if best != n*3/4 || math.Abs(float64(row[best])+20) > .1 || row[n/4] > -100 {
				t.Fatalf("Linie %d, %.1f dB, Spiegel %.1f", best, row[best], row[n/4])
			}
		})
	}
	if rows != 23 {
		t.Errorf("%d Zeilen in der Sekunde", rows)
	}
}

// TestIQDelay: from the antenna to the listener's packet, everything in the receiver included.
func TestIQDelay(t *testing.T) {
	var cal atomic.Uint64
	at, n := 0, 0
	r := NewIQReceiver(192e3, &cal, func(a []float32) {
		for _, v := range a {
			if at == 0 && math.Abs(float64(v)) > .05 {
				at = n
			}
		}
	})
	r.SetParams(RxParams{Mode: "USB", Lo: 300, Hi: 3000, AGC: "med", AGCT: 40})
	const quiet = 192000 / 2
	for ; n < 192000 && at == 0; n += 512 {
		x := make([]complex64, 512)
		if n >= quiet {
			x = carriers(192e3, 512, n, [2]float64{1000, .01})
		}
		r.WriteIQ(x)
	}
	if ms := float64(at+512-quiet) / 192; at == 0 || ms > 50 {
		t.Errorf("%.0f ms", ms)
	} else {
		t.Logf("%.0f ms", ms)
	}
}

// One second of a listener, and of the waterfall that all share.
func BenchmarkIQListener(b *testing.B) {
	var cal atomic.Uint64
	r := NewIQReceiver(192e3, &cal, func([]float32) {})
	r.SetParams(RxParams{Freq: 30e3, Mode: "USB", Lo: 300, Hi: 3000, AGC: "med", AGCAuto: true, AGCT: 40})
	x := carriers(192e3, 512, 0, [2]float64{31e3, .01})
	for b.Loop() {
		for range 375 {
			r.WriteIQ(x)
		}
	}
}

func BenchmarkIQSpec(b *testing.B) {
	s := NewIQSpec(4096)
	x := carriers(192e3, 512, 0, [2]float64{31e3, .01})
	for b.Loop() {
		for range 375 {
			s.Write(x, 8000, func([]float32) {})
		}
	}
}
