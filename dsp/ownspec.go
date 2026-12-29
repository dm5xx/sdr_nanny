package dsp

import (
	"sync"
	"time"
)

const (
	ownRing = 8192
	ownN    = 4096 // at 39 kHz: a tenth of a second, 10 Hz a bin

	ownStale = 500 * time.Millisecond // older samples are no signal any more
)

// OwnSamples is what one spectrum takes.
const OwnSamples = ownN

// OwnSpec is the spectrum of the samples handed to a transmitter.
type OwnSpec struct {
	fs   float64
	mu   sync.Mutex // held only for copying: the transmit loop writes
	ring [ownRing]complex64
	pos  int
	have int
	at   time.Time // of the last samples
	win  []float32

	draw sync.Mutex // one at a time, taken before mu
	buf  []complex64
}

func NewOwnSpec(fs float64) *OwnSpec {
	return &OwnSpec{fs: fs, win: blackmanHarris(ownN), buf: make([]complex64, ownN)}
}

// Reset forgets the last transmission.
func (o *OwnSpec) Reset() { o.mu.Lock(); o.have = 0; o.mu.Unlock() }

func (o *OwnSpec) Write(x []complex64) {
	o.mu.Lock()
	for _, v := range x {
		o.ring[o.pos] = v
		o.pos = (o.pos + 1) & (ownRing - 1)
	}
	o.have, o.at = min(o.have+len(x), ownRing), time.Now()
	o.mu.Unlock()
}

// Render writes the span centred c Hz above the carrier, in dB of full scale;
// what lies outside the samples' bandwidth is empty. False: too few samples yet, or none lately.
func (o *OwnSpec) Render(c, span float64, out []float32) bool {
	o.draw.Lock()
	defer o.draw.Unlock()
	o.mu.Lock()
	ok := o.have >= ownN && time.Since(o.at) < ownStale
	if ok {
		n := copy(o.buf, o.ring[(o.pos-ownN)&(ownRing-1):])
		copy(o.buf[n:], o.ring[:])
	}
	o.mu.Unlock()
	if !ok {
		return false
	}
	for i, w := range o.win {
		o.buf[i] = complex(real(o.buf[i])*w, imag(o.buf[i])*w)
	}
	plan(ownN).Forward(o.buf)
	bin := o.fs / ownN
	render(out, (c-span/2)/bin, span/bin/float64(len(out)), func(i int) float32 {
		if i < -ownN/2 || i >= ownN/2 {
			return 0
		}
		v := o.buf[i&(ownN-1)]
		return real(v)*real(v) + imag(v)*imag(v)
	})
	return true
}
