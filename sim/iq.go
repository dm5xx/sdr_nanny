package sim

import (
	"math"
	"math/rand"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
)

// IQ stands in for an SDRplay: complex baseband around a tunable frequency.
type IQ struct {
	Rate      float64
	Use, Show float64 // see flex.Tuner; 0: as an SDRplay
	Source
	lo atomic.Uint64
}

func (s *IQ) SetCenter(hz float64) { s.lo.Store(math.Float64bits(hz)) }
func (s *IQ) Window() (use, show, off, least float64) {
	if s.Show > 0 {
		return s.Use, s.Show, 0, s.Show
	}
	return 2.995e6, 3.84e6, 250e3, 3.2e6
}

// RunReal is Run for a tuner whose narrow stream is turned into a real one at rate out.
func (s *IQ) RunReal(out float64) func(func([]int16), func(bool), <-chan struct{}) {
	return func(sink func([]int16), on func(bool), stop <-chan struct{}) {
		up := dsp.NewRealUp(int(out/s.Rate), 1)
		var fi, fq []float32
		s.Run(func(i, q []int16) {
			fi, fq = fi[:0], fq[:0]
			for k := range i {
				fi, fq = append(fi, float32(i[k])), append(fq, float32(q[k]))
			}
			sink(up.Run(fi, fq))
		}, on, stop)
	}
}

func (s *IQ) AutoMax() int  { return 20 }
func (s *IQ) State() string { return "Simulator (kein echtes Gerät in Benutzung)" }

// Run writes samples at the real-time rate until stop closes.
func (s *IQ) Run(sink func(i, q []int16), onState func(bool), stop <-chan struct{}) {
	n, width := 32768, 3.1e6
	if s.Show > 0 {
		n, width = 8192, s.Show
	}
	amp := func(dbm float64) float64 { return 32768 * math.Pow(10, (dbm-1.4)/20) }
	noise := make([]float32, 1<<20)
	for i := range noise {
		noise[i] = float32(rand.NormFloat64() * amp(-120) * math.Sqrt(s.Rate/2800) / math.Sqrt2)
	}
	// Drawing a random number for every sample cost a third of the real time and made
	// the stream late, which was heard as gaps.
	dither := make([]float32, 1<<20)
	for i := range dither {
		dither[i] = rand.Float32()
	}
	i16, q16 := make([]int16, n), make([]int16, n)
	fi, fq := make([]float32, n), make([]float32, n)
	onState(true)
	start := time.Now()
	for pos := int64(0); ; pos += int64(n) {
		lo := math.Float64frombits(s.lo.Load())
		for k := range fi {
			fi[k], fq[k] = noise[(pos+int64(k))&(1<<20-1)], noise[(pos*7+int64(k)+12345)&(1<<20-1)]
		}
		for _, c := range Signals {
			f := c.MHz*1e6 - lo
			if math.Abs(f) > width { // the tuner's filter
				continue
			}
			// absolute phase, so that blocks join
			_, ph := math.Modf(f / s.Rate * float64(pos))
			si, co := math.Sincos(2 * math.Pi * ph)
			ds, dc := math.Sincos(2 * math.Pi * f / s.Rate)
			z, d, a := complex(co, si), complex(dc, ds), complex(amp(c.DBm), 0)
			z *= a
			for k := range fi {
				fi[k] += float32(real(z))
				fq[k] += float32(imag(z))
				z *= d
			}
		}
		g := float32(math.Pow(10, s.NetGain()/20))
		at := rand.Intn(1<<20 - 2*n)
		di, dq := dither[at:at+n], dither[at+n:at+2*n]
		for k := range fi {
			i16[k] = int16(min(max(math.Floor(float64(fi[k]*g+di[k])), -32768), 32767))
			q16[k] = int16(min(max(math.Floor(float64(fq[k]*g+dq[k])), -32768), 32767))
		}
		sink(i16, q16)
		d := time.Until(start.Add(time.Duration(float64(pos+int64(n)) / s.Rate * 1e9)))
		select {
		case <-stop:
			return
		case <-time.After(max(d, 0)):
		}
	}
}
