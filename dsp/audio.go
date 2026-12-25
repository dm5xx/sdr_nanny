package dsp

import "math"

// A transceiver that delivers its loudspeaker audio instead of samples: only the
// audio half of a Receiver works then (filter, notch, noise reduction, AGC, squelch).

// Halver turns 48 kHz audio into 24 kHz.
type Halver struct {
	hist []float32
	at   int
}

var halverFIR = func() []float32 { // flat to 10.5 kHz, gone by 13.5 kHz
	const n = 129
	h := make([]float32, n)
	var sum float64
	t := make([]float64, n)
	for i := range t {
		x := float64(i - n/2)
		v := .5
		if x != 0 {
			v = math.Sin(math.Pi*x/2) / (math.Pi * x)
		}
		t[i] = v * kaiser(float64(i)/(n-1), 7)
		sum += t[i]
	}
	for i := range h {
		h[i] = float32(t[i] / sum)
	}
	return h
}()

// Run returns the samples that x completes.
func (d *Halver) Run(x []float32) []float32 {
	d.hist = append(d.hist, x...)
	out := make([]float32, 0, len(x)/2+1)
	i := d.at
	for ; i+len(halverFIR) <= len(d.hist); i += 2 {
		var s float32
		for k, c := range halverFIR {
			s += c * d.hist[i+k]
		}
		out = append(out, s)
	}
	keep := min(i, len(d.hist))
	d.at = i - keep
	d.hist = d.hist[:copy(d.hist, d.hist[keep:])]
	return out
}

// Audio takes 24 kHz audio that is already demodulated, with the S-meter's level
// in dBm and the pitch the radio gives a CW carrier. Use it instead of a Channel,
// from one goroutine.
func (r *Receiver) Audio(a []float32, dbm, pitch float64) {
	par := r.par.Load()
	if par == nil {
		return
	}
	p, sh := heard(*par, pitch)
	r.direct, r.dbm = true, dbm
	st := 2 * math.Pi * sh / AudioRate
	for _, v := range a {
		// Real audio has both sidebands: the filter takes one, hence the 2.
		s, c := math.Sincos(r.shift)
		r.in[aFFT-aBlock+r.fill] = complex(2*v*float32(c), -2*v*float32(s))
		r.shift += st
		if r.fill++; r.fill == aBlock {
			r.fill = 0
			r.block(&p)
		}
	}
	r.shift = math.Mod(r.shift, 2*math.Pi)
}

// heard translates a slice's filter to the radio's audio. shift is the audio
// frequency that has to become 0 Hz.
func heard(p RxParams, pitch float64) (_ RxParams, shift float64) {
	switch p.Mode {
	case "USB", "DIGU":
	case "LSB", "DIGL": // its audio is upright already
		p.Lo, p.Hi = -p.Hi, -p.Lo
	case "CW":
		return p, pitch
	default: // carrier modes and RTTY: the radio's own filter has done the work
		p.Lo, p.Hi = 50, max(p.Hi, 3000)
	}
	p.Mode = "USB"
	return p, 0
}
