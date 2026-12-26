package dsp

import "math"

const upTaps = 16

// RealUp turns the narrow complex stream of a tuner into the real one the
// receivers work on, num/den times as fast, with the tuned frequency at a
// quarter of the new rate. Its images fall outside the band the tuner delivers,
// where nobody listens; it only has to be flat inside. The error of rounding to
// 16 bits is pushed out of that band, too, so that signals far below one step
// survive and a tuner of 24 bits needs no gain control in front.
type RealUp struct {
	num, den int
	taps     [][upTaps]float32
	i, q     []float32
	phase    int
	quad     int
	out      []int16
	err      [4]float32 // of the last roundings, the latest first
}

func NewRealUp(num, den int) *RealUp {
	u := &RealUp{num: num, den: den, taps: make([][upTaps]float32, num), i: make([]float32, upTaps-1), q: make([]float32, upTaps-1)}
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
			x := float64(k) - (upTaps/2 - 1) - float64(p)/float64(num)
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

// Run takes samples scaled to 16 bits; the result is valid until the next call.
func (u *RealUp) Run(i, q []float32) []int16 {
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
		// Noise shaping 1 + 2z^-2 + z^-4: a double zero at a quarter of the rate.
		if !(v > -1e6 && v < 1e6) { // also NaN, which would stay in the feedback for ever
			v, u.err = 0, [4]float32{}
		}
		v += 2*u.err[1] + u.err[3]
		y := float32(int32(v + copysign(.5, v)))
		u.err = [4]float32{y - v, u.err[0], u.err[1], u.err[2]}
		out = append(out, int16(min(max(y, -32768), 32767)))
		if u.phase += u.den; u.phase >= u.num {
			u.phase -= u.num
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
