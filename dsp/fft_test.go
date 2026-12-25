package dsp

import (
	"math"
	"math/cmplx"
	"math/rand"
	"testing"
)

func TestBigFFT(t *testing.T) {
	for _, n := range []int{32768, 65536, 131072} {
		f := NewBigFFT(n)
		xr, xi := make([]float32, n), make([]float32, n)
		c := make([]complex64, n)
		for i := range xr {
			xr[i], xi[i] = rand.Float32()-.5, rand.Float32()-.5
			c[i] = complex(xr[i], xi[i])
		}
		yr, yi := make([]float32, n), make([]float32, n)
		f.Transform(xr, xi, yr, yi)
		NewFFT(n).Forward(c)
		var e, p float64
		for i := range c {
			d := complex128(c[i]) - complex(float64(yr[i]), float64(yi[i]))
			e += real(d)*real(d) + imag(d)*imag(d)
			p += cmplx.Abs(complex128(c[i])) * cmplx.Abs(complex128(c[i]))
		}
		if db := 10 * math.Log10(e/p); db > -115 {
			t.Errorf("n=%d: error %.1f dB", n, db)
		}
	}
}

func BenchmarkSplit(b *testing.B) {
	x, r, i := make([]int16, NRt), make([]float32, NRt/2), make([]float32, NRt/2)
	for b.Loop() {
		split(x, r, i)
	}
}

const NRt = 131072

func TestSplit(t *testing.T) {
	x := []int16{1, -2, 3, -32768, 32767, 6, -7, 8, 9, -10}
	r, i := make([]float32, 5), make([]float32, 5)
	split(x, r, i)
	for k := range r {
		if r[k] != float32(x[2*k]) || i[k] != float32(x[2*k+1]) {
			t.Fatal(r, i)
		}
	}
}

func BenchmarkBig64k(b *testing.B) {
	n := 65536
	f := NewBigFFT(n)
	xr, xi, yr, yi := make([]float32, n), make([]float32, n), make([]float32, n), make([]float32, n)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Transform(xr, xi, yr, yi)
	}
}
