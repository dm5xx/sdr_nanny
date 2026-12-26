package sunsdr

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
	"time"

	"rx888flex/dsp"
)

func TestInit(t *testing.T) {
	seq := initSequence(false, 1)
	if len(seq) != 15 {
		t.Fatal(len(seq))
	}
	for _, p := range seq {
		if int(p[4])|int(p[5])<<8 != len(p)-18 || p[0] != 1 || p[1] != 0xFF {
			t.Errorf("Länge oder Kopf falsch: % x", p)
		}
	}
	s := seq[5]
	if s[2] != 1 || s[54] != 1 || s[56] != 3 || s[58] != 3 || s[18] != 0x14 || s[46] != 0x14 {
		t.Errorf("% x", s)
	}
	if b := probe(magicPRO); b[22] != 0xFD || b[23] != 0xE6 {
		t.Errorf("Prüfsumme des Suchpakets: % x", b)
	}
}

func level(x []complex128, f float64) float64 {
	var s complex128
	var w float64
	for n, v := range x {
		p := 2 * math.Pi * float64(n) / float64(len(x))
		h := .35875 - .48829*math.Cos(p) + .14128*math.Cos(2*p) - .01168*math.Cos(3*p)
		s += v * complex(h, 0) * cmplx.Exp(complex(0, -2*math.Pi*f*float64(n)))
		w += h
	}
	return 20 * math.Log10(cmplx.Abs(s)/w+1e-12)
}

func TestUpsampler(t *testing.T) {
	for _, f := range []float64{-125e3, -40e3, 0, 1234, 90e3, 125e3} {
		u := dsp.NewRealUp(upNum, upDen)
		var out []complex128
		n := 0
		for range 20 {
			i, q := make([]float32, 200), make([]float32, 200)
			for k := range i {
				s, c := math.Sincos(2 * math.Pi * f / RXRate * float64(n))
				i[k], q[k] = float32(16384*c), float32(16384*s)
				n++
			}
			for _, v := range u.Run(i, q) {
				out = append(out, complex(float64(v)/32768, 0))
			}
		}
		if want := 4000 * Out / RXRate; math.Abs(float64(len(out))-want) > 500 {
			t.Errorf("%d Werte statt %.0f", len(out), want)
		}
		out = out[1000:]
		if l := level(out, .25+f/Out) + 6.02; math.Abs(l+6.02) > .3 {
			t.Errorf("%.0f Hz: %.2f dB statt -6.02", f, l)
		}
		if l := level(out, .25-f/Out) + 6.02; f != 0 && l > -75 {
			t.Errorf("%.0f Hz: Spiegel %.1f dB", f, l)
		}
	}
}

// A signal far below one step of the 16 bits comes through beside noise, and the
// noise of the rounding stays below that of a quiet band: -140 dBFS in 2.8 kHz.
func TestUpsamplerKeepsWeakSignals(t *testing.T) {
	const f, amp = 20e3, .02 // of a step: -124 dBFS
	u, rng := dsp.NewRealUp(upNum, upDen), rand.New(rand.NewPCG(1, 2))
	var out []complex128
	n := 0
	for range 800 {
		i, q := make([]float32, 200), make([]float32, 200)
		for k := range i {
			s, c := math.Sincos(2 * math.Pi * f / RXRate * float64(n))
			i[k], q[k] = float32(amp*c+.05*rng.NormFloat64()), float32(amp*s+.05*rng.NormFloat64())
			n++
		}
		for _, v := range u.Run(i, q) {
			out = append(out, complex(float64(v)/32768, 0))
		}
	}
	want := 20 * math.Log10(amp/32768)
	if l := level(out, .25+f/Out) + 6.02; math.Abs(l-want) > 1.5 {
		t.Errorf("%.1f dBFS statt %.1f", l, want)
	}
	for _, d := range []float64{-120e3, -60e3, 40e3, 120e3} {
		if l := level(out, .25+d/Out) + 6.02; l > want-12 {
			t.Errorf("Rauschen bei %.0f Hz: %.1f dBFS", d, l)
		}
	}
}

func TestUpsamplerRecovers(t *testing.T) {
	u := dsp.NewRealUp(upNum, upDen)
	i, q := make([]float32, 200), make([]float32, 200)
	i[50], i[90], q[130] = float32(math.NaN()), float32(math.Inf(1)), 1e12
	u.Run(i, q)
	clear(i)
	clear(q)
	u.Run(i, q)
	for _, v := range u.Run(i, q) {
		if v < -4 || v > 4 {
			t.Fatalf("%d nach einem ungültigen Wert", v)
		}
	}
}

// run sends seconds of audio through the modulator.
func run(m *modulator, mode string, sec float64, audio func(t float64) float64) []complex128 {
	m.setMode(mode)
	m.start()
	x := make([]float32, int(sec*micRate))
	for i := range x {
		x[i] = float32(audio(float64(i) / micRate))
	}
	var out []complex128
	var p [pktSamples]complex64
	for len(x) > 0 {
		n := min(len(x), 2400)
		m.write(x[:n])
		x = x[n:]
		for range int(float64(n)/micRate/.00512 + .5) {
			m.packet(&p, time.Time{})
			for _, v := range p {
				out = append(out, complex128(v))
			}
		}
	}
	return out
}

func TestModulator(t *testing.T) {
	tone := func(f, a float64) func(float64) float64 {
		return func(t float64) float64 { return a * math.Sin(2*math.Pi*f*t) }
	}
	for _, c := range []struct {
		mode string
		f    float64 // where the tone has to be; the radio turns the sidebands round
	}{{"USB", -1000}, {"LSB", 1000}, {"DIGU", -1000}} {
		o := run(newModulator(), c.mode, 1, tone(1000, .5))
		o = o[len(o)/2:]
		if l := level(o, c.f/TXRate); math.Abs(l+6.02) > .15 {
			t.Errorf("%s: %.2f dB statt -6.02", c.mode, l)
		}
		for f := -15000.0; f <= 15000; f += 500 {
			if l := level(o, f/TXRate); math.Abs(f-c.f) > 100 && l > -76 {
				t.Errorf("%s: Nebenaussendung %.1f dB bei %.0f Hz", c.mode, l, f)
			}
		}
	}
	// Overdriven two-tone: the limiter must hold the level without splatter.
	o := run(newModulator(), "USB", 2, func(t float64) float64 {
		return 1.5*math.Sin(2*math.Pi*700*t) + 1.5*math.Sin(2*math.Pi*1900*t)
	})
	var pk float64
	for _, v := range o {
		pk = max(pk, cmplx.Abs(v))
	}
	o = o[len(o)/2:]
	if pk > 1.0001 {
		t.Errorf("Spitze %.3f", pk)
	}
	out := -200.0
	for f := -15000.0; f < 15000; f += 100 {
		if f < -3600 || f > 500 {
			out = max(out, level(o, f/TXRate))
		}
	}
	t.Logf("übersteuerter Zweiton: Töne %.1f dB, außerhalb höchstens %.1f dB, Spitze %.3f", level(o, -700/TXRate), out, pk)
	if out > -55 || level(o, -700/TXRate) < -8 {
		t.Error("Begrenzer verzerrt oder regelt zu weit")
	}
	o = run(newModulator(), "AM", 1, tone(1000, .5))
	o = o[len(o)/2:]
	if c, s := level(o, 0), level(o, 1000/TXRate); math.Abs(c+6.11) > .2 || math.Abs(s-c+12.04) > .3 {
		t.Errorf("AM: Träger %.1f, Seitenband %.1f dB", c, s)
	}
	o = run(newModulator(), "FM", 1, tone(1000, .5))
	o = o[len(o)/2:]
	var dev float64
	for i := 1; i < len(o); i++ {
		dev = max(dev, math.Abs(cmplx.Phase(o[i]*cmplx.Conj(o[i-1])))/2/math.Pi*TXRate)
	}
	if math.Abs(dev-1250) > 40 {
		t.Errorf("FM: Hub %.0f Hz statt 1250", dev)
	}
	// Silence in, silence out.
	for _, v := range run(newModulator(), "USB", .3, tone(1000, 0)) {
		if v != 0 {
			t.Fatal("Rauschen ohne Audio")
		}
	}
}

// Digital modes go out at full scale whatever level they come with, drive alone counts.
func TestDrive(t *testing.T) {
	ft8 := func(a float64) func(float64) float64 { // a steady tone with soft ends, silence around it
		return func(t float64) float64 {
			return a * min(max(min(t-.3, 1.7-t)/.02, 0), 1) * math.Sin(2*math.Pi*1500*t)
		}
	}
	for _, c := range []struct {
		in, drive, want float64
		level           bool
	}{{.5, 1, .98, true}, {.05, 1, .98, true}, {1.5, 1, .98, true}, {.5, .5, .49, true}, {.5, 0, 0, true}, {.5, 1, .5, false}, {.5, .5, .25, false}} {
		m := newModulator()
		m.setLevel(c.level)
		m.setDrive(float32(c.drive))
		o := run(m, "DIGU", 2, ft8(c.in))
		var top float64
		for _, v := range o {
			top = max(top, cmplx.Abs(v))
		}
		low := 9.0
		for _, v := range o[len(o)/4 : len(o)*8/10] {
			low = min(low, cmplx.Abs(v))
		}
		if math.Abs(low-c.want) > .02 || top > c.want+.03 {
			t.Errorf("Ton %.2f, Drive %.0f %%: %.3f bis %.3f statt %.2f", c.in, 100*c.drive, low, top, c.want)
		}
		if c.drive == 0 {
			continue
		}
		s := o[len(o)*3/10 : len(o)*75/100]
		for f := -15000.0; f <= 15000; f += 500 {
			if l := level(s, f/TXRate) - level(s, -1500/TXRate); math.Abs(f+1500) > 100 && l > -70 {
				t.Errorf("Ton %.2f: Nebenaussendung %.1f dB bei %.0f Hz", c.in, l, f)
			}
		}
	}
}

func TestCW(t *testing.T) {
	m := newModulator()
	m.setMode("CW")
	m.start()
	t0 := time.Now()
	m.keys = []edge{{t0, true}, {t0.Add(50 * time.Millisecond), false}, {t0.Add(103 * time.Millisecond), true}, {t0.Add(253 * time.Millisecond), false}}
	var p [pktSamples]complex64
	var env []float64
	for k := range 70 {
		m.packet(&p, t0.Add(time.Duration(k)*5120*time.Microsecond))
		for _, v := range p {
			if imag(v) != 0 {
				t.Fatal("Phase")
			}
			env = append(env, float64(real(v)))
		}
	}
	var at []float64
	for i := 1; i < len(env); i++ {
		if (env[i] > .45) != (env[i-1] > .45) {
			at = append(at, float64(i)/TXRate*1000)
		}
		if math.Abs(env[i]-env[i-1]) > .02 {
			t.Fatal("harte Flanke")
		}
	}
	want := []float64{27.5, 77.5, 130.5, 280.5}
	for i, w := range want {
		if len(at) != 4 || math.Abs(at[i]-w) > .2 {
			t.Fatalf("Flanken %v statt %v ms", at, want)
		}
	}
}

func BenchmarkUpsampler(b *testing.B) {
	u, i, q := dsp.NewRealUp(upNum, upDen), make([]float32, 200), make([]float32, 200)
	for b.Loop() {
		u.Run(i, q)
	}
}

func BenchmarkSSB(b *testing.B) {
	m := newModulator()
	m.setMode("USB")
	m.start()
	var p [pktSamples]complex64
	for b.Loop() {
		m.packet(&p, time.Time{})
	}
}
