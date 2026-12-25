// Package dsp holds the signal processing: a SIMD FFT for the wideband stream,
// the overlap-save channelizer, demodulators and the panadapter spectra.
package dsp

import (
	"math"
	"simd"
)

// BigFFT is a forward complex FFT of size 256*n2 (n2 = 256 or 512) on split
// re/im data. It is the classic two-pass ("four-step") decomposition: both
// passes run batches of short transforms, one per SIMD lane, so the inner loops
// need no shuffles and stay inside the L1 cache. That matters on small
// machines whose cores share the L2.
type BigFFT struct {
	N, n1, n2 int
	p1, p2    *vfft
	twr, twi  []float32 // W_N^(n2*k1), laid out [k1*n2 + n2idx]
	tr, ti    []float32 // work area, not safe for concurrent use
	br, bi    []float32
	wr, wi    []float32
}

const maxLanes = 16

func NewBigFFT(n int) *BigFFT {
	n1 := 256
	n2 := n / n1
	if n1*n2 != n || (n2 != 256 && n2 != 512 && n2 != 128) {
		panic("dsp: unsupported FFT size")
	}
	f := &BigFFT{N: n, n1: n1, n2: n2, p1: newVFFT(n1), p2: newVFFT(n2),
		twr: make([]float32, n), twi: make([]float32, n),
		tr: make([]float32, n), ti: make([]float32, n)}
	m := max(n1, n2) * maxLanes
	f.br, f.bi = make([]float32, m), make([]float32, m)
	f.wr, f.wi = make([]float32, m), make([]float32, m)
	for k := 0; k < n1; k++ {
		for j := 0; j < n2; j++ {
			s, c := math.Sincos(-2 * math.Pi * float64(k*j%n) / float64(n))
			f.twr[k*n2+j], f.twi[k*n2+j] = float32(c), float32(s)
		}
	}
	return f
}

// Transform computes X = FFT(x). Input is left untouched; outputs are in
// natural order.
func (f *BigFFT) Transform(xr, xi, yr, yi []float32) {
	L := lanes()
	n1, n2 := f.n1, f.n2
	br, bi := f.br, f.bi
	// Pass 1: n2 transforms of length n1 down the columns, L at a time.
	for j := 0; j < n2; j += L {
		loadCols(xr[j:], xi[j:], br, bi, n1, n2, L)
		or, oi := f.p1.run(br, bi, f.wr, f.wi, L)
		twiddleCols(or, oi, f.twr[j:], f.twi[j:], f.tr[j:], f.ti[j:], n1, n2, L)
	}
	// Pass 2: n1 transforms of length n2 along the rows, L rows at a time.
	for k := 0; k < n1; k += L {
		for l := 0; l < L; l++ {
			gather(br[l:], f.tr[(k+l)*n2:(k+l+1)*n2], L)
			gather(bi[l:], f.ti[(k+l)*n2:(k+l+1)*n2], L)
		}
		or, oi := f.p2.run(br, bi, f.wr, f.wi, L)
		storeCols(or, oi, yr[k:], yi[k:], n2, n1, L)
	}
}

func lanes() int {
	return simd.BroadcastFloat32s(0).Len()
}

func loadCols(xr, xi, br, bi []float32, n, stride, L int) {
	for k := 0; k < n; k++ {
		simd.LoadFloat32s(xr[k*stride:]).Store(br[k*L:])
		simd.LoadFloat32s(xi[k*stride:]).Store(bi[k*L:])
	}
}

func storeCols(or, oi, yr, yi []float32, n, stride, L int) {
	for k := 0; k < n; k++ {
		simd.LoadFloat32s(or[k*L:]).Store(yr[k*stride:])
		simd.LoadFloat32s(oi[k*L:]).Store(yi[k*stride:])
	}
}

func twiddleCols(or, oi, wr, wi, tr, ti []float32, n, stride, L int) {
	for k := 0; k < n; k++ {
		o := k * stride
		a := simd.LoadFloat32s(or[k*L:])
		b := simd.LoadFloat32s(oi[k*L:])
		c := simd.LoadFloat32s(wr[o:])
		d := simd.LoadFloat32s(wi[o:])
		a.Mul(c).Sub(b.Mul(d)).Store(tr[o:])
		a.Mul(d).Add(b.Mul(c)).Store(ti[o:])
	}
}

func gather(dst, src []float32, L int) {
	i := 0
	for _, v := range src {
		dst[i] = v
		i += L
	}
}

// vfft runs L independent transforms of length n, sample-interleaved, as a
// Stockham radix-4 (with one radix-2 stage for odd powers of two).
type vfft struct {
	n      int
	stages []vstage
}

type vstage struct {
	radix, m, s int
	tw          []float32 // 6 floats per p (radix 4) or 2 (radix 2)
}

func newVFFT(n int) *vfft {
	v := &vfft{n: n}
	s := 1
	for m := n; m > 1; {
		if m%4 == 0 {
			st := vstage{radix: 4, m: m / 4, s: s}
			for p := 0; p < m/4; p++ {
				for q := 1; q <= 3; q++ {
					si, c := math.Sincos(-2 * math.Pi * float64(p*q) / float64(m))
					st.tw = append(st.tw, float32(c), float32(si))
				}
			}
			v.stages = append(v.stages, st)
			m /= 4
			s *= 4
		} else {
			st := vstage{radix: 2, m: m / 2, s: s}
			for p := 0; p < m/2; p++ {
				si, c := math.Sincos(-2 * math.Pi * float64(p) / float64(m))
				st.tw = append(st.tw, float32(c), float32(si))
			}
			v.stages = append(v.stages, st)
			m /= 2
			s *= 2
		}
	}
	return v
}

func (v *vfft) run(ar, ai, br, bi []float32, L int) ([]float32, []float32) {
	for i := range v.stages {
		st := &v.stages[i]
		if st.radix == 4 {
			radix4(ar, ai, br, bi, st.tw, st.m, st.s*L, L)
		} else {
			radix2(ar, ai, br, bi, st.tw, st.m, st.s*L, L)
		}
		ar, ai, br, bi = br, bi, ar, ai
	}
	return ar, ai
}

func radix4(ar, ai, br, bi, tw []float32, m, s, L int) {
	for p := 0; p < m; p++ {
		t := tw[p*6 : p*6+6]
		w1r, w1i := simd.BroadcastFloat32s(t[0]), simd.BroadcastFloat32s(t[1])
		w2r, w2i := simd.BroadcastFloat32s(t[2]), simd.BroadcastFloat32s(t[3])
		w3r, w3i := simd.BroadcastFloat32s(t[4]), simd.BroadcastFloat32s(t[5])
		a0r, a1r, a2r, a3r := ar[p*s:][:s], ar[(p+m)*s:][:s], ar[(p+2*m)*s:][:s], ar[(p+3*m)*s:][:s]
		a0i, a1i, a2i, a3i := ai[p*s:][:s], ai[(p+m)*s:][:s], ai[(p+2*m)*s:][:s], ai[(p+3*m)*s:][:s]
		b0r, b1r, b2r, b3r := br[4*p*s:][:s], br[(4*p+1)*s:][:s], br[(4*p+2)*s:][:s], br[(4*p+3)*s:][:s]
		b0i, b1i, b2i, b3i := bi[4*p*s:][:s], bi[(4*p+1)*s:][:s], bi[(4*p+2)*s:][:s], bi[(4*p+3)*s:][:s]
		for q := 0; q <= s-L; q += L {
			x0r, x1r := simd.LoadFloat32s(a0r[q:]), simd.LoadFloat32s(a1r[q:])
			x2r, x3r := simd.LoadFloat32s(a2r[q:]), simd.LoadFloat32s(a3r[q:])
			x0i, x1i := simd.LoadFloat32s(a0i[q:]), simd.LoadFloat32s(a1i[q:])
			x2i, x3i := simd.LoadFloat32s(a2i[q:]), simd.LoadFloat32s(a3i[q:])
			sr, si := x0r.Add(x2r), x0i.Add(x2i)
			dr, di := x0r.Sub(x2r), x0i.Sub(x2i)
			tr, ti := x1r.Add(x3r), x1i.Add(x3i)
			er, ei := x1r.Sub(x3r), x1i.Sub(x3i) // times -j below
			sr.Add(tr).Store(b0r[q:])
			si.Add(ti).Store(b0i[q:])
			ur, ui := dr.Add(ei), di.Sub(er)
			ur.Mul(w1r).Sub(ui.Mul(w1i)).Store(b1r[q:])
			ur.Mul(w1i).Add(ui.Mul(w1r)).Store(b1i[q:])
			ur, ui = sr.Sub(tr), si.Sub(ti)
			ur.Mul(w2r).Sub(ui.Mul(w2i)).Store(b2r[q:])
			ur.Mul(w2i).Add(ui.Mul(w2r)).Store(b2i[q:])
			ur, ui = dr.Sub(ei), di.Add(er)
			ur.Mul(w3r).Sub(ui.Mul(w3i)).Store(b3r[q:])
			ur.Mul(w3i).Add(ui.Mul(w3r)).Store(b3i[q:])
		}
	}
}

func radix2(ar, ai, br, bi, tw []float32, m, s, L int) {
	for p := 0; p < m; p++ {
		w1r, w1i := simd.BroadcastFloat32s(tw[p*2]), simd.BroadcastFloat32s(tw[p*2+1])
		a0r, a1r := ar[p*s:][:s], ar[(p+m)*s:][:s]
		a0i, a1i := ai[p*s:][:s], ai[(p+m)*s:][:s]
		b0r, b1r := br[2*p*s:][:s], br[(2*p+1)*s:][:s]
		b0i, b1i := bi[2*p*s:][:s], bi[(2*p+1)*s:][:s]
		for q := 0; q <= s-L; q += L {
			x0r, x1r := simd.LoadFloat32s(a0r[q:]), simd.LoadFloat32s(a1r[q:])
			x0i, x1i := simd.LoadFloat32s(a0i[q:]), simd.LoadFloat32s(a1i[q:])
			x0r.Add(x1r).Store(b0r[q:])
			x0i.Add(x1i).Store(b0i[q:])
			ur, ui := x0r.Sub(x1r), x0i.Sub(x1i)
			ur.Mul(w1r).Sub(ui.Mul(w1i)).Store(b1r[q:])
			ur.Mul(w1i).Add(ui.Mul(w1r)).Store(b1i[q:])
		}
	}
}

// FFT is a plain complex64 radix-2 transform for the small jobs (channel
// extraction, audio filters, zoomed panadapters).
type FFT struct {
	n   int
	tw  []complex64
	rev []int32
}

func NewFFT(n int) *FFT {
	if n < 2 || n&(n-1) != 0 {
		panic("dsp: FFT size must be a power of two")
	}
	f := &FFT{n: n, tw: make([]complex64, n/2), rev: make([]int32, n)}
	for i := range f.tw {
		s, c := math.Sincos(-2 * math.Pi * float64(i) / float64(n))
		f.tw[i] = complex(float32(c), float32(s))
	}
	bits := 0
	for 1<<bits < n {
		bits++
	}
	for i := range f.rev {
		r := 0
		for b := 0; b < bits; b++ {
			r |= (i >> b & 1) << (bits - 1 - b)
		}
		f.rev[i] = int32(r)
	}
	return f
}

// Forward transforms x in place.
func (f *FFT) Forward(x []complex64) {
	x = x[:f.n]
	for i, r := range f.rev {
		if int(r) > i {
			x[i], x[r] = x[r], x[i]
		}
	}
	for i := 0; i+1 < len(x); i += 2 {
		a, b := x[i], x[i+1]
		x[i], x[i+1] = a+b, a-b
	}
	for h := 2; h < f.n; h *= 2 {
		step := f.n / (2 * h)
		for i := 0; i < f.n; i += 2 * h {
			lo, hi := x[i:i+h], x[i+h:i+2*h]
			hi = hi[:len(lo)]
			for j := range lo {
				w, b := f.tw[j*step], hi[j]
				tr := real(b)*real(w) - imag(b)*imag(w)
				ti := real(b)*imag(w) + imag(b)*real(w)
				a := lo[j]
				lo[j] = complex(real(a)+tr, imag(a)+ti)
				hi[j] = complex(real(a)-tr, imag(a)-ti)
			}
		}
	}
}

// Inverse transforms x in place, without the 1/n scaling.
func (f *FFT) Inverse(x []complex64) {
	x = x[:f.n]
	for i, v := range x {
		x[i] = complex(imag(v), real(v))
	}
	f.Forward(x)
	for i, v := range x {
		x[i] = complex(imag(v), real(v))
	}
}
