package dsp

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// The channelizer. The ADC stream is cut into real blocks of NR samples that
// overlap by a quarter; every block goes through one real FFT, and any number of
// receive channels (slices, zoomed pans) are then cut out of that one spectrum,
// so an extra slice costs next to nothing.
const (
	NR  = 131072     // real samples per FFT
	Hop = NR * 3 / 4 // new samples per block
	NZ  = NR / 2     // size of the complex FFT that computes the real one

	edgeBins = 20 // width of a channel's filter skirt, in FFT bins (81 dB)
)

// Channel is one receive channel: a complex baseband stream centred on the
// tuned frequency. The configuration is immutable; retuning swaps it.
type Channel struct {
	cfg   atomic.Pointer[chanCfg]
	out   func([]complex64) // called in stream order, always from one goroutine
	phase float64           // residual NCO; only touched where out is called
}

type chanCfg struct {
	k0   int     // centre bin
	m    int     // bins kept = output samples per FFT
	step float64 // residual NCO, radians per output sample
	h    []complex64
	fft  *FFT
}

// Rate is the output sample rate of an m-bin channel at ADC rate fs.
func Rate(fs float64, m int) float64 { return fs / NR * float64(m) }

// Usable is the flat, alias-free width of an m-bin channel in Hz.
func Usable(fs float64, m int) float64 { return fs / NR * float64(m-2*edgeBins) }

func NewChannel(out func([]complex64)) *Channel { return &Channel{out: out} }

// Tune sets centre frequency and channel width. Safe at any time.
func (c *Channel) Tune(fs, freq float64, m int) {
	bin := fs / NR
	k0 := int(math.Round(freq / bin))
	c.cfg.Store(&chanCfg{k0: k0, m: m, h: chanResponse(m), fft: plan(m),
		step: -2 * math.Pi * (freq - float64(k0)*bin) / Rate(fs, m)})
}

// Stop makes the channel cost nothing until it is tuned again.
func (c *Channel) Stop() { c.cfg.Store(nil) }

var (
	planMu sync.Mutex
	plans  = map[int]*FFT{}
	resp   = map[int][]complex64{}
)

func plan(n int) *FFT {
	planMu.Lock()
	defer planMu.Unlock()
	if plans[n] == nil {
		plans[n] = NewFFT(n)
	}
	return plans[n]
}

// chanResponse returns the filter on a channel's m bins (index 0 = centre). Its
// impulse response is exactly as long as the block overlap, NR/4, which is what
// makes the overlap-save blocks join without a seam.
func chanResponse(m int) []complex64 {
	planMu.Lock()
	defer planMu.Unlock()
	if r := resp[m]; r != nil {
		return r
	}
	// Spectrum of a Kaiser window NR/4 long, integrated: the step response of
	// the band edge. x is in FFT bins, so the window spans 1/4 cycle per bin.
	const beta, sub, reach = 8.0, 16, 80
	w := func(x float64) float64 {
		a := math.Pi * x / 4
		d := beta*beta - a*a
		if d >= 0 {
			d = math.Sqrt(d)
			if d < 1e-9 {
				return 1
			}
			return math.Sinh(d) / d
		}
		d = math.Sqrt(-d)
		return math.Sin(d) / d
	}
	cum := make([]float64, 2*reach*sub+1)
	for i := 1; i < len(cum); i++ {
		x := float64(i)/sub - reach
		cum[i] = cum[i-1] + (w(x-1.0/sub)+4*w(x-.5/sub)+w(x))/6
	}
	total := cum[len(cum)-1]
	edge := func(x float64) float64 { // 0 far below, 1 far above
		i := int(math.Round((x + reach) * sub))
		return cum[min(max(i, 0), len(cum)-1)] / total
	}
	fc := float64(m/2) - edgeBins/2
	r := make([]complex64, m)
	for i := range r {
		k := i
		if k >= m/2 {
			k -= m
		}
		a := edge(fc-float64(k)) + edge(fc+float64(k)) - 1
		// causal: the window is centred NR/8 samples late
		s, c := math.Sincos(-math.Pi * float64(k) / 4)
		r[i] = complex(float32(a*c), float32(a*s))
	}
	resp[m] = r
	return r
}

// spectrum of one block: the packed complex FFT of a real signal.
type block struct {
	n      int64 // block index
	in     []int16
	zr, zi []float32
	outs   []chanOut
	done   chan struct{}
}

type chanOut struct {
	c    *Channel
	cfg  *chanCfg
	buf  []complex64
	data []complex64 // the valid part of buf
}

var rtab = sync.OnceValue(func() []complex64 { // exp(-2*pi*j*k/NR), k = 0..NZ
	t := make([]complex64, NZ+1)
	for k := range t {
		s, c := math.Sincos(-2 * math.Pi * float64(k) / NR)
		t[k] = complex(float32(c), float32(s))
	}
	return t
})

// realBin computes bin k (0..NZ) of the real signal's spectrum from the packed
// complex transform. Only the bins some channel needs are ever unpacked.
func realBin(zr, zi []float32, tw []complex64, k int) complex64 {
	a, b := k&(NZ-1), (NZ-k)&(NZ-1)
	ar, ai, br, bi := zr[a], zi[a], zr[b], -zi[b]
	er, ei := .5*(ar+br), .5*(ai+bi)
	or, oi := .5*(ai-bi), -.5*(ar-br)
	w := tw[k]
	return complex(er+or*real(w)-oi*imag(w), ei+or*imag(w)+oi*real(w))
}

// extract cuts one channel out of a block's spectrum.
func (o *chanOut) extract(b *block, tw []complex64) {
	c := o.cfg
	m := c.m
	if cap(o.buf) < m {
		o.buf = make([]complex64, m)
	}
	x := o.buf[:m]
	for i := range x {
		k := i
		if k >= m/2 {
			k -= m
		}
		k += c.k0
		switch {
		case k >= 0 && k <= NZ:
			x[i] = realBin(b.zr, b.zi, tw, k) * c.h[i]
		case k < 0 && k >= -NZ: // below 0 Hz: the mirror image, as on any DDC
			v := realBin(b.zr, b.zi, tw, -k)
			x[i] = complex(real(v), -imag(v)) * c.h[i]
		default:
			x[i] = 0
		}
	}
	c.fft.Inverse(x)
	// Undo the phase the block offset puts on the centre bin: k0*Hop/NR turns
	// per block, which is a multiple of a quarter turn.
	q := (int64(c.k0&3) * 3 * (b.n & 3)) & 3
	// Scale so that a full-scale real sine comes out with amplitude 1.
	s := float32(2.0 / NR / 32768)
	rot := [4]complex64{complex(s, 0), complex(0, -s), complex(-s, 0), complex(0, s)}[q]
	x = x[m/4:]
	for i := range x {
		x[i] *= rot
	}
	o.data = x
}

// Wideband turns the ADC stream into channel streams and raw snapshots, spread
// over several worker goroutines but delivered in order.
type Wideband struct {
	mu    sync.Mutex
	chans []*Channel
	list  atomic.Pointer[[]*Channel]

	free, work chan *block
	order      chan *block
	cur        *block
	fill       int
	n          int64
	tail       []int16

	snapMu  sync.Mutex
	snapReq *snapshot

	Blocks, Lost atomic.Int64
	Peak         atomic.Int32 // largest |sample| since last read
	Clips        atomic.Int64

	// Tick, if set before the first Write, runs after each block's channels have
	// been delivered, with the number of blocks that passed. It is the clock for
	// everything that has to keep pace with the ADC.
	Tick func(blocks int64)
}

type snapshot struct {
	buf  []int16
	n    int
	done chan struct{}
}

func NewWideband(workers int) *Wideband {
	n := workers + 6
	w := &Wideband{free: make(chan *block, n), work: make(chan *block, n), order: make(chan *block, n),
		tail: make([]int16, NR-Hop)}
	w.list.Store(&[]*Channel{})
	for range n {
		w.free <- &block{in: make([]int16, NR), zr: make([]float32, NZ), zi: make([]float32, NZ),
			done: make(chan struct{}, 1)}
	}
	for range workers {
		go w.worker()
	}
	go w.deliver()
	return w
}

func (w *Wideband) Add(c *Channel) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.chans = append(w.chans, c)
	l := append([]*Channel(nil), w.chans...)
	w.list.Store(&l)
}

func (w *Wideband) Remove(c *Channel) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := make([]*Channel, 0, len(w.chans))
	for _, x := range w.chans {
		if x != c {
			l = append(l, x)
		}
	}
	w.chans = l
	w.list.Store(&l)
}

// Write feeds ADC samples. It never blocks: when the machine cannot keep up,
// whole blocks are dropped (and counted), because stalling the USB reader would
// corrupt far more.
func (w *Wideband) Write(x []int16) {
	w.feedSnapshot(x)
	var pk int16
	for i := 0; i < len(x); i += 7 { // a sparse look is plenty for the level meter
		v := x[i]
		if v < 0 {
			v = -(v + 1)
		}
		if v > pk {
			pk = v
		}
		if v >= 32700 {
			w.Clips.Add(1)
		}
	}
	if int32(pk) > w.Peak.Load() {
		w.Peak.Store(int32(pk))
	}
	for len(x) > 0 {
		if w.fill == 0 { // a block is taken whole or not at all
			select {
			case w.cur = <-w.free:
				copy(w.cur.in, w.tail)
			default:
			}
		}
		k := min(len(x), Hop-w.fill)
		if w.cur != nil {
			copy(w.cur.in[NR-Hop+w.fill:], x[:k])
		} else { // no block free: keep only what the next one needs as overlap
			if o := w.fill + k - (Hop - len(w.tail)); o > 0 {
				s := x[max(0, k-o):k]
				copy(w.tail[len(w.tail)-(Hop-w.fill-k)-len(s):], s)
			}
		}
		w.fill += k
		x = x[k:]
		if w.fill < Hop {
			continue
		}
		w.fill = 0
		if w.cur != nil {
			copy(w.tail, w.cur.in[Hop:])
			w.cur.n = w.n
			w.order <- w.cur
			w.work <- w.cur
			w.cur = nil
		} else {
			w.Lost.Add(1)
		}
		w.n++
		w.Blocks.Add(1)
	}
}

func (w *Wideband) worker() {
	fft := NewBigFFT(NZ)
	xr, xi := make([]float32, NZ), make([]float32, NZ)
	tw := rtab()
	for b := range w.work {
		split(b.in, xr, xi)
		fft.Transform(xr, xi, b.zr, b.zi)
		l := *w.list.Load()
		outs := b.outs[:0]
		for _, c := range l {
			cfg := c.cfg.Load()
			if cfg == nil {
				continue
			}
			var buf []complex64
			if len(outs) < cap(outs) { // reuse the previous block's buffer
				buf = outs[:len(outs)+1][len(outs)].buf
			}
			o := chanOut{c: c, cfg: cfg, buf: buf}
			o.extract(b, tw)
			outs = append(outs, o)
		}
		b.outs = outs
		b.done <- struct{}{}
	}
}

func (w *Wideband) deliver() {
	next := int64(0)
	for b := range w.order {
		<-b.done
		missing := b.n - next
		next = b.n + 1
		for i := range b.outs {
			o := &b.outs[i]
			if missing > 0 && missing < 1000 { // keep channel time running
				z := make([]complex64, len(o.data))
				for range missing {
					o.c.out(z)
				}
			}
			ph, st := o.c.phase, o.cfg.step
			if st != 0 {
				s, c := math.Sincos(ph)
				r := complex(c, s)
				ds, dc := math.Sincos(st)
				d := complex(dc, ds)
				for j, v := range o.data {
					o.data[j] = v * complex64(r)
					r *= d
				}
			}
			o.c.phase = math.Mod(ph+st*float64(len(o.data)), 2*math.Pi)
			o.c.out(o.data)
		}
		w.free <- b
		if w.Tick != nil {
			w.Tick(missing + 1)
		}
	}
}

func (w *Wideband) feedSnapshot(x []int16) {
	w.snapMu.Lock()
	s := w.snapReq
	if s != nil {
		s.n += copy(s.buf[s.n:], x)
		if s.n == len(s.buf) {
			close(s.done)
			w.snapReq = nil
		}
	}
	w.snapMu.Unlock()
}

// Snapshot fills buf with consecutive raw samples taken from now on. It reports
// false if the stream stalls or stop closes.
func (w *Wideband) Snapshot(buf []int16, stop <-chan struct{}) bool {
	s := &snapshot{buf: buf, done: make(chan struct{})}
	w.snapMu.Lock()
	w.snapReq = s
	w.snapMu.Unlock()
	t := time.NewTimer(500 * time.Millisecond)
	defer t.Stop()
	select {
	case <-s.done:
		return true
	case <-t.C:
	case <-stop:
	}
	w.snapMu.Lock()
	if w.snapReq == s {
		w.snapReq = nil
	}
	w.snapMu.Unlock()
	return false
}

// Shutdown ends the workers. Nothing may be written afterwards.
func (w *Wideband) Shutdown() {
	close(w.work)
	close(w.order)
}
