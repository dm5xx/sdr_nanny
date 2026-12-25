package sdrplay

import "math"

// Real turns a complex baseband stream at rate R into a real one at 2R whose
// frequency f stands for f-R/2 of the baseband. That is the form the RX888's
// signal chain works on, so an SDRplay runs through the very same code.
type Real struct {
	i, q []float32
	odd  bool
	out  []int16
}

const pairs = 20 // half-band interpolator: 4*pairs-1 taps

var hb = func() (h [pairs]float32) {
	// ideal half-band interpolator times a Kaiser window, normalised to unit DC gain
	i0 := func(x float64) float64 {
		s, t := 1.0, 1.0
		for k := 1; k < 40; k++ {
			t *= x / 2 / float64(k)
			s += t * t
		}
		return s
	}
	var sum float64
	var d [pairs]float64
	for k := range d {
		x := float64(k) + .5
		w := x / float64(pairs)
		d[k] = math.Sin(math.Pi*x) / (math.Pi * x) * i0(8*math.Sqrt(1-w*w)) / i0(8)
		sum += 2 * d[k]
	}
	for k := range d {
		h[k] = float32(d[k] / sum)
	}
	return
}()

// Convert returns 2*len(i) samples, valid until the next call.
func (r *Real) Convert(i, q []int16) []int16 {
	const h = 2*pairs - 1 // history
	if r.i == nil {
		r.i, r.q = make([]float32, h, h+16384), make([]float32, h, h+16384)
	}
	for k := range i {
		r.i, r.q = append(r.i, float32(i[k])), append(r.q, float32(q[k]))
	}
	if cap(r.out) < 2*len(i) {
		r.out = make([]int16, 2*len(i))
	}
	out := r.out[:2*len(i)]
	clip := func(v float32) int16 {
		if v >= 0 {
			return int16(min(v+.5, 32767))
		}
		return int16(max(v-.5, -32768))
	}
	for n := range i {
		w := r.q[n : n+2*pairs]
		var s float32
		for k, c := range hb {
			s += c * (w[pairs-1-k] + w[pairs+k])
		}
		re := r.i[n+pairs-1]
		if r.odd {
			re, s = -re, -s
		}
		out[2*n], out[2*n+1] = clip(re), clip(-s)
		r.odd = !r.odd
	}
	n := len(i)
	r.i = r.i[:copy(r.i, r.i[n:])]
	r.q = r.q[:copy(r.q, r.q[n:])]
	return out
}
