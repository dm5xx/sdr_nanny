package sunsdr

import "math"

// Out is the rate of the real stream handed to the receiver chain. The
// radio's tuned frequency sits at a quarter of it.
const Out = 7.68e6

const (
	upNum  = 3072 // Out / RXRate = 3072/125
	upDen  = 125
	upTaps = 16
)

// upsampler turns the radio's complex stream into that real one. Its images
// fall outside the band the radio delivers, where nobody listens; it only has
// to be flat inside.
type upsampler struct {
	taps  [][upTaps]float32
	i, q  []float32
	phase int
	quad  int
	out   []int16
}

func newUpsampler() *upsampler {
	u := &upsampler{taps: make([][upTaps]float32, upNum), i: make([]float32, upTaps-1), q: make([]float32, upTaps-1)}
	i0 := func(x float64) float64 {
		s, t := 1.0, 1.0
		for k := 1; k < 30; k++ {
			t *= x / 2 / float64(k)
			s += t * t
		}
		return s
	}
	const beta = 5.0
	for p := range u.taps {
		var sum float64
		var h [upTaps]float64
		for k := range h {
			x := float64(k) - (upTaps/2 - 1) - float64(p)/upNum
			w := 1 - x*x/(upTaps/2)/(upTaps/2)
			h[k] = i0(beta*math.Sqrt(max(w, 0))) / i0(beta)
			if x != 0 {
				h[k] *= math.Sin(math.Pi*x) / (math.Pi * x)
			}
			sum += h[k]
		}
		for k := range h {
			u.taps[p][k] = float32(h[k] / sum)
		}
	}
	return u
}

// run takes samples scaled to 16 bits; the result is valid until the next call.
func (u *upsampler) run(i, q []float32) []int16 {
	u.i, u.q = append(u.i, i...), append(u.q, q...)
	out := u.out[:0]
	n := 0
	for n+upTaps <= len(u.i) {
		h := &u.taps[u.phase]
		// The shift by a quarter of the rate picks I, -Q, -I, Q in turn.
		src := u.i
		if u.quad&1 == 1 {
			src = u.q
		}
		x := (*[upTaps]float32)(src[n:])
		var a, b float32
		for k := 0; k < upTaps; k += 2 {
			a += x[k] * h[k]
			b += x[k+1] * h[k+1]
		}
		v := a + b
		if u.quad == 1 || u.quad == 2 {
			v = -v
		}
		u.quad = (u.quad + 1) & 3
		out = append(out, int16(min(max(v+copysign(.5, v), -32768), 32767)))
		if u.phase += upDen; u.phase >= upNum {
			u.phase -= upNum
			n++
		}
	}
	u.i = u.i[:copy(u.i, u.i[n:])]
	u.q = u.q[:copy(u.q, u.q[n:])]
	u.out = out
	return out
}

func copysign(a, s float32) float32 {
	if s < 0 {
		return -a
	}
	return a
}
