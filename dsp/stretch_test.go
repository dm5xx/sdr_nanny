package dsp

import (
	"math"
	"math/rand"
	"testing"
)

// A distant clock that is off, lumps of uneven size and short pauses: the tone
// must come out clean, without gaps, and the store must stay near its target.
func TestStretcher(t *testing.T) {
	const tone = 1000.0
	for _, rate := range []float64{12000, 12001.1, 20250, 24000} {
		s := &Stretcher{Target: .3}
		s.SetRate(rate)
		rnd := rand.New(rand.NewSource(1))
		n, due := 0, 0.0
		var out []float32
		for tick := 0; tick < 50*60; tick++ { // one minute
			due += rate * .02 * 1.0001
			if rnd.Intn(5) == 0 { // about every 100 ms, up to some 300 ms
				var x []float32
				for ; float64(n) < due; n++ {
					x = append(x, .5*float32(math.Sin(2*math.Pi*tone*float64(n)/rate)))
				}
				s.Push(x)
			}
			b := make([]float32, 480)
			s.Pull(b)
			out = append(out, b...)
		}
		out = out[len(out)/2:]
		// What a slow sine fit does not explain is noise; the speed changes slowly.
		var worst float64
		for i := 0; i+2400 <= len(out); i += 2400 {
			worst = max(worst, residual(out[i:i+2400], tone))
		}
		if worst > .02 {
			t.Errorf("%.1f Hz: Störanteil %.4f", rate, worst)
		}
		if h := s.Held(); h < .05 || h > .8 {
			t.Errorf("%.1f Hz: %.2f s im Vorrat", rate, h)
		}
	}
}

// residual fits a sine near hz and returns what remains, relative to it.
func residual(x []float32, hz float64) float64 {
	best := math.Inf(1)
	for d := -1.5; d <= 1.5; d += .05 {
		var c, s, e float64
		for i, v := range x {
			a := 2 * math.Pi * (hz + d) * float64(i) / AudioRate
			c += float64(v) * math.Cos(a)
			s += float64(v) * math.Sin(a)
			e += float64(v) * float64(v)
		}
		n := float64(len(x))
		best = min(best, math.Sqrt(max(e/n-2*(c*c+s*s)/n/n, 0)))
	}
	return best
}

func TestStretcherCatchesUp(t *testing.T) {
	s := &Stretcher{Target: .3}
	s.Pull(make([]float32, 480)) // no rate yet
	s.Push(make([]float32, 10))
	s.SetRate(12000)
	s.Push(make([]float32, 12000*5))
	if h := s.Held(); math.Abs(h-.3) > .01 {
		t.Errorf("nach einem Schwall liegen %.2f s im Vorrat", h)
	}
}
