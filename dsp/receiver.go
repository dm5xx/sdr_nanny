package dsp

import (
	"math"
	"math/cmplx"
	"sync/atomic"
)

// AudioRate is the only audio rate a Flex client knows.
const AudioRate = 24000

const (
	rxBins   = 256 // least channel width of a slice: 120 kHz at 61.44 MS/s
	aBlock   = 256 // audio samples per processing block (10.7 ms)
	aFFT     = 1024
	aTaps    = aFFT - aBlock + 1
	maxSide  = 11000.0
	audioRef = 0.18 // AGC target level (peak envelope)
)

// RxParams is everything the operator can set on a slice. Immutable once handed
// to SetParams.
type RxParams struct {
	Freq     float64 // carrier in the stream, Hz
	RF       float64 // the same at the antenna: only tells one band from another
	Mode     string
	Lo, Hi   float64 // filter edges relative to the carrier, Hz
	Pitch    float64 // CW
	Mark     float64 // RTTY
	AGC      string  // off, slow, med, fast
	AGCT     float64 // 0..100
	AGCAuto  bool    // the threshold follows the noise; AGCT until that is known
	AGCOff   float64 // 0..100
	Squelch  bool
	SqLevel  float64 // 0..100
	NB       bool
	NBLevel  float64
	NR, ANF  bool
	NRLevel  float64
	ANFLevel float64
}

// Receiver demodulates one slice.
type Receiver struct {
	Ch     *Channel // nil: fed by WriteIQ
	fs     float64
	bins   int     // channel width
	rate   float64 // channel rate
	par    atomic.Pointer[RxParams]
	calDB  *atomic.Uint64 // dBFS -> dBm, float64 bits, shared with the front end
	out    func([]float32)
	smeter atomic.Uint64

	cur    *RxParams
	taps   []complex64 // spectrum of the passband filter
	fir    []float32   // decimator
	hist   []complex64
	dec    int
	dph    int
	fil    *FFT
	in     []complex64 // aFFT samples, newest aBlock at the end
	fill   int
	work   []complex64
	bfo    float64
	last   complex64
	dc     float64
	carr   complex128
	pll    float64
	pllw   float64
	deemph float64
	hp     float64
	env    float64 // AGC envelope (linear)
	hang   int
	gain   float64
	sq     float64
	nbAvg  float64
	nbHold int
	lms    *lms
	audio  []float32
	ahead  []float32 // the block the AGC has measured but not yet played
	noise  noise
	auto   atomic.Uint64 // the threshold in use while AGCAuto, float64 bits; 0 = not known yet
	Pause  *atomic.Bool  // while true, what comes in says nothing about the noise; may be nil

	// Own may replace a block at AudioRate beside the carrier (full scale = 1) by the station's own transmission; it leaves x alone
	// and returns false if there is none. Called by the goroutine that feeds the receiver; may be nil.
	Own   func(x []complex64, p *RxParams) bool
	owned bool
	rest  struct { // the AGC of the other one: a weak answer after the own signal is heard at once
		env, gain float64
		hang      int
	}

	direct     bool // fed by Audio
	dbm, shift float64

	nco float64 // of WriteIQ, radians
	mix []complex64
}

// NewReceiver makes a slice receiver for ADC rate fs. cal holds the current
// dBFS-to-dBm offset; out gets blocks of 24 kHz mono audio.
func NewReceiver(fs float64, cal *atomic.Uint64, out func([]float32)) *Receiver {
	m := rxBins
	for Rate(fs, m) < 100e3 {
		m *= 2
	}
	r := newReceiver(Rate(fs, m), cal, out)
	r.fs, r.bins = fs, m
	r.Ch = NewChannel(r.process)
	return r
}

// newReceiver is everything behind the channel; rate has to be a multiple of 24 kHz.
func newReceiver(rate float64, cal *atomic.Uint64, out func([]float32)) *Receiver {
	r := &Receiver{rate: rate, calDB: cal, out: out, gain: 1, sq: 1,
		fil: plan(aFFT), in: make([]complex64, aFFT), work: make([]complex64, aFFT),
		audio: make([]float32, aBlock), taps: make([]complex64, aFFT), lms: newLMS()}
	r.dec = int(math.Round(r.rate / AudioRate))
	// Decimating low-pass: flat to 11 kHz, gone by 13 kHz (what folds onto the
	// passband).
	n := 8*r.dec*4 + 1
	r.fir = make([]float32, n)
	var sum float64
	h := make([]float64, n)
	fc := 12000 / r.rate
	for i := range h {
		x := float64(i) - float64(n-1)/2
		v := 2 * fc
		if x != 0 {
			v = math.Sin(2*math.Pi*fc*x) / (math.Pi * x)
		}
		h[i] = v * kaiser(float64(i)/float64(n-1), 7)
		sum += h[i]
	}
	for i := range h {
		r.fir[i] = float32(h[i] / sum)
	}
	r.hist = make([]complex64, n-1, n-1+4096)
	r.smeter.Store(math.Float64bits(-140))
	return r
}

// SetParams takes effect at the next audio block.
func (r *Receiver) SetParams(p RxParams) {
	old := r.par.Load()
	r.par.Store(&p)
	if r.Ch != nil && (old == nil || old.Freq != p.Freq) {
		r.Ch.Tune(r.fs, p.Freq, r.bins)
	}
}

// SMeter is the power in the passband, dBm.
func (r *Receiver) SMeter() float64 { return math.Float64frombits(r.smeter.Load()) }

func (r *Receiver) process(x []complex64) {
	p := r.par.Load()
	if p == nil {
		return
	}
	if p.NB {
		r.blank(x, p.NBLevel)
	}
	r.hist = append(r.hist, x...)
	n := len(r.fir)
	i := r.dph
	for ; i+n <= len(r.hist); i += r.dec {
		var re, im float32
		s := r.hist[i : i+n]
		// The filter is symmetric: half the multiplications.
		for a, b := 0, n-1; a < b; a, b = a+1, b-1 {
			c := r.fir[a]
			re += c * (real(s[a]) + real(s[b]))
			im += c * (imag(s[a]) + imag(s[b]))
		}
		c := r.fir[n/2]
		re += c * real(s[n/2])
		im += c * imag(s[n/2])
		r.in[aFFT-aBlock+r.fill] = complex(re, im)
		if r.fill++; r.fill == aBlock {
			r.fill = 0
			r.block(p)
		}
	}
	keep := min(i, len(r.hist))
	r.dph = i - keep
	r.hist = r.hist[:copy(r.hist, r.hist[keep:])]
}

// blank is an impulse blanker on the 120 kHz stream, where clicks are still
// short. Level 0..100 lowers the threshold from 20x to 4x the mean magnitude.
func (r *Receiver) blank(x []complex64, level float64) {
	th := 20 - .16*level
	for i, v := range x {
		m := float64(max(abs32(real(v)), abs32(imag(v))))
		if m > th*r.nbAvg && r.nbAvg > 0 {
			r.nbHold = 6
			m = th * r.nbAvg
		}
		r.nbAvg += (m - r.nbAvg) * .0005
		if r.nbHold > 0 {
			r.nbHold--
			x[i] = 0
		}
	}
}

func (r *Receiver) setFilter(p *RxParams) {
	lo, hi := max(p.Lo, -maxSide), min(p.Hi, maxSide)
	if hi-lo < 20 {
		hi = lo + 20
	}
	h := make([]complex64, aFFT)
	c, w := (lo+hi)/2/AudioRate, (hi-lo)/AudioRate
	var sum float64
	t := make([]float64, aTaps)
	for i := range t {
		x := float64(i) - (aTaps-1)/2
		v := w
		if x != 0 {
			v = math.Sin(math.Pi*w*x) / (math.Pi * x)
		}
		t[i] = v * kaiser(float64(i)/(aTaps-1), 7)
		sum += t[i]
	}
	for i := range t {
		s, co := math.Sincos(2 * math.Pi * c * (float64(i) - (aTaps-1)/2))
		h[i] = complex(float32(t[i]/sum*co/aFFT), float32(t[i]/sum*s/aFFT))
	}
	r.fil.Forward(h)
	r.taps = h
}

// ownLevel is what the own transmission counts as at full scale: strong, but not too loud with a fixed gain.
const ownLevel = -60 // dBm

// own puts the station's own transmission in place of what was received.
func (r *Receiver) own() bool {
	if r.Own == nil {
		return false
	}
	x := r.in[aFFT-aBlock:]
	on := r.Own(x, r.par.Load())
	if on != r.owned { // nothing of the one may be heard with the gain of the other
		r.owned = on
		clear(r.in[:aFFT-aBlock])
		clear(r.ahead)
		r.env, r.rest.env = r.rest.env, r.env
		r.gain, r.rest.gain = r.rest.gain, r.gain
		r.hang, r.rest.hang = r.rest.hang, r.hang
	}
	if on {
		a := complex(float32(math.Pow(10, (ownLevel-math.Float64frombits(r.calDB.Load()))/20)), 0)
		for i := range x {
			x[i] *= a
		}
	}
	return on
}

func (r *Receiver) block(p *RxParams) {
	own := r.own()
	if own {
		p = r.par.Load() // Audio has changed it for the radio's sound
	}
	if c := r.cur; c == nil || c.Lo != p.Lo || c.Hi != p.Hi {
		r.setFilter(p)
	}
	if r.cur == nil || r.cur.Mode != p.Mode {
		r.last, r.dc, r.pll, r.pllw, r.deemph, r.hp = 0, 0, 0, 0, 0, 0
	}
	r.cur = p
	copy(r.work, r.in)
	copy(r.in, r.in[aBlock:])
	r.fil.Forward(r.work)
	for i, t := range r.taps {
		r.work[i] *= t
	}
	r.fil.Inverse(r.work)
	x := r.work[aFFT-aBlock:]

	var pw float64
	for _, v := range x {
		pw += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	dbm := 10*math.Log10(pw/aBlock+1e-20) + math.Float64frombits(r.calDB.Load())
	if r.direct && !own {
		dbm = r.dbm
	}
	sm := r.SMeter()
	a := .5
	if dbm < sm {
		a = .12
	}
	r.smeter.Store(math.Float64bits(sm + (dbm-sm)*a))

	fm := r.demod(p, x)
	if p.ANF && !fm {
		r.lms.run(r.audio, false, p.ANFLevel)
	} else if p.NR && !fm {
		r.lms.run(r.audio, true, p.NRLevel)
	}
	if !fm {
		r.agc(p)
	}
	r.squelch(p, fm, r.SMeter())
	r.out(r.audio)
}

// demod fills r.audio; it reports whether the level is already constant (FM).
func (r *Receiver) demod(p *RxParams, x []complex64) bool {
	switch p.Mode {
	case "AM":
		for i, v := range x {
			m := math.Hypot(float64(real(v)), float64(imag(v)))
			r.dc += (m - r.dc) * .0015
			r.audio[i] = float32(m - r.dc)
		}
	case "SAM":
		// Costas-style PLL on the carrier, about 30 Hz wide.
		const kp, ki = .012, .00007
		for i, v := range x {
			s, c := math.Sincos(-r.pll)
			z := complex128(v) * complex(c, s)
			e := cmplx.Phase(z)
			r.pllw = max(-.15, min(.15, r.pllw+ki*e))
			r.pll = math.Mod(r.pll+r.pllw+kp*e, 2*math.Pi)
			r.dc += (real(z) - r.dc) * .0015
			r.audio[i] = float32(real(z) - r.dc)
		}
	case "FM", "NFM", "DFM":
		dev := max(1500, min(8000, (p.Hi-p.Lo)/2-2500)) // rough peak deviation of the channel
		k := AudioRate / (2 * math.Pi * dev) * .4
		for i, v := range x {
			d := v * complex(real(r.last), -imag(r.last))
			r.last = v
			f := math.Atan2(float64(imag(d)), float64(real(d))) * k
			if p.Mode == "DFM" {
				r.audio[i] = float32(f)
				continue
			}
			r.hp += (f - r.hp) * .04 // removes CTCSS and carrier offset
			f -= r.hp
			r.deemph += (f - r.deemph) * .078 // 6 dB/octave from 300 Hz
			r.audio[i] = float32(r.deemph * 4)
		}
		return true
	default:
		// SSB, CW, digital: the filter already chose the sideband, so the real
		// part is the audio. CW and RTTY only move the tone.
		var sh float64
		flip := false
		switch p.Mode {
		case "CW", "CWU":
			sh = p.Pitch
		case "CWL":
			sh, flip = p.Pitch, true
		case "RTTY": // dial = mark; heard as on lower sideband
			sh, flip = p.Mark, true
		}
		if sh == 0 {
			for i, v := range x {
				r.audio[i] = real(v)
			}
			break
		}
		st := 2 * math.Pi * sh / AudioRate
		for i, v := range x {
			if flip {
				v = complex(real(v), -imag(v))
			}
			s, c := math.Sincos(r.bfo)
			r.audio[i] = real(v)*float32(c) - imag(v)*float32(s)
			r.bfo += st
		}
		r.bfo = math.Mod(r.bfo, 2*math.Pi)
	}
	return false
}

// noise finds the level between the signals: the lowest of the last 10 to 20 seconds.
type noise struct {
	rf, cal   float64
	mode      string
	skip, n   int
	smooth    float64
	wait      [noiseWait]float64 // the newest levels: they count once no gap has followed
	waiting   int
	now, last float64
	knee      float64 // follows slowly, 0 = not known yet
}

const (
	noiseSkip  = 20                      // blocks until filters and smoothing have settled
	noiseWait  = 48                      // blocks; before a gap shows as silence, filters and the AM detector run out for up to 0.45 s
	noiseSpan  = 10 * AudioRate / aBlock // blocks
	noiseAbove = 2.5                     // the threshold is 8 dB above the noise, which is thus heard that much softer
	noiseNone  = 1e-8                    // less is a gap; RealUp makes some 1e-9 of nothing
)

func (n *noise) restart() { n.skip, n.smooth, n.waiting = noiseSkip, 0, 0 }

func (n *noise) add(p *RxParams, cal, pk float64) float64 {
	if n.mode != p.Mode || math.Abs(n.rf-p.RF) > 50e3 { // another band has another noise
		*n = noise{rf: p.RF, cal: cal, mode: p.Mode, now: math.Inf(1), last: math.Inf(1)}
		n.restart()
	}
	if cal != n.cal { // the gain was changed: the same noise has another level here
		n.knee *= math.Pow(10, (n.cal-cal)/20)
		n.cal, n.n, n.now, n.last = cal, 0, math.Inf(1), math.Inf(1)
		n.restart()
	}
	if pk < noiseNone {
		n.restart()
		return n.knee
	}
	if n.smooth == 0 {
		n.smooth = pk
	}
	n.smooth += (pk - n.smooth) * .25 // settles in a pause between words
	if n.skip > 0 {
		n.skip--
		return n.knee
	}
	i := n.waiting % noiseWait
	old := n.wait[i]
	n.wait[i] = n.smooth
	if n.waiting++; n.waiting <= noiseWait {
		return n.knee
	}
	n.now = min(n.now, old)
	want := noiseAbove * min(n.now, n.last)
	if n.n++; n.n >= noiseSpan {
		n.n, n.last, n.now = 0, n.now, old
	}
	switch {
	case n.knee == 0:
		n.knee = want
	case want < n.knee: // a steady signal has ended, a weak answer may follow
		n.knee += (want - n.knee) * .1
	default:
		n.knee += (want - n.knee) * .02
	}
	return n.knee
}

// AutoAGCT is the threshold that AGCAuto has found, in the scale of AGCT; 0 = none yet.
func (r *Receiver) AutoAGCT() float64 { return math.Float64frombits(r.auto.Load()) }

func (r *Receiver) agc(p *RxParams) {
	cal := math.Float64frombits(r.calDB.Load())
	if p.AGC == "off" {
		// Fixed gain: level 50 puts S9 (-73 dBm) at the AGC's output level.
		g := audioRef * math.Pow(10, (73+cal+(p.AGCOff-50))/20)
		for i, v := range r.audio {
			r.gain += (g - r.gain) * .002
			r.audio[i] = limit(v * float32(r.gain))
		}
		return
	}
	hang, dec := 6000, 12.0 // samples, dB/s
	switch p.AGC {
	case "fast":
		hang, dec = 1200, 80
	case "med":
		hang, dec = 4800, 25
	case "slow":
		hang, dec = 16000, 8
	}
	fall := math.Pow(10, -dec/20/AudioRate)
	// AGC-T: signals weaker than this are no longer brought up to full level.
	knee := math.Pow(10, (-60-p.AGCT-cal)/20)
	// Look-ahead: the gain is measured on the new block but applied to the one
	// before it, ramping across that whole block. A sudden strong signal thus
	// finds the gain already down when it is played, 10.7 ms later.
	var pk float64
	for _, v := range r.audio {
		pk = max(pk, float64(abs32(v)))
	}
	if r.owned || r.Pause != nil && r.Pause.Load() {
		r.noise.restart()
	} else if k := r.noise.add(p, cal, pk); k > 0 && p.AGCAuto {
		t := min(max(-60-cal-20*math.Log10(k), 1), 100)
		r.auto.Store(math.Float64bits(t))
	}
	if t := r.AutoAGCT(); p.AGCAuto && t > 0 {
		knee = math.Pow(10, (-60-t-cal)/20)
	}
	if r.ahead == nil {
		r.ahead = make([]float32, aBlock)
	}
	r.audio, r.ahead = r.ahead, r.audio
	from := r.gain
	if pk >= r.env {
		r.env, r.hang = pk, hang
	} else if r.hang > 0 {
		r.hang -= aBlock
	} else {
		r.env = max(pk, r.env*math.Pow(fall, aBlock))
	}
	to := audioRef / max(r.env, knee)
	for i := range r.audio {
		g := from + (to-from)*float64(i+1)/aBlock
		r.audio[i] = limit(r.audio[i] * float32(g))
	}
	r.gain = to
}

// limit is a soft clip above 0.7.
func limit(v float32) float32 {
	a := abs32(v)
	if a <= .7 {
		return v
	}
	o := .7 + .3*float32(math.Tanh(float64(a-.7)/.3))
	if v < 0 {
		return -o
	}
	return o
}

func (r *Receiver) squelch(p *RxParams, fm bool, dbm float64) {
	open := true
	if p.Squelch { // by carrier level in every mode
		open = dbm > -140+p.SqLevel
	}
	t := 0.0
	if open {
		t = 1
	}
	for i := range r.audio {
		r.sq += (t - r.sq) * .01
		r.audio[i] *= float32(r.sq)
	}
}

// lms is a normalised LMS line enhancer. Its prediction is whatever is
// correlated (speech, CW); its error is what is not. NR keeps the first, the
// automatic notch keeps the second, with a longer delay so only steady tones are
// predictable.
type lms struct {
	w, d []float32
	pos  int
}

const lmsLen, lmsBuf = 64, 512

func newLMS() *lms { return &lms{w: make([]float32, lmsLen), d: make([]float32, lmsBuf*2)} }

func (l *lms) run(x []float32, nr bool, level float64) {
	delay, mu, leak := 16, float32(.002+.0004*level), float32(.9999)
	if !nr {
		delay, mu, leak = 200, float32(.0005+.0001*level), .99999
	}
	mix := float32(.4 + .006*level)
	for i, v := range x {
		l.pos = (l.pos + 1) & (lmsBuf - 1)
		l.d[l.pos], l.d[l.pos+lmsBuf] = v, v
		s := l.d[(l.pos-delay-lmsLen+lmsBuf*2)&(lmsBuf-1):][:lmsLen]
		var y, e float32
		for j, w := range l.w {
			y += w * s[j]
			e += s[j] * s[j]
		}
		err := v - y
		g := mu * err / (e + 1e-12)
		for j := range l.w {
			l.w[j] = l.w[j]*leak + g*s[j]
		}
		if nr {
			x[i] = mix*y + (1-mix)*v
		} else {
			x[i] = err
		}
	}
}

func abs32(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

// kaiser is the Kaiser window at position t (0..1).
func kaiser(t, beta float64) float64 {
	x := 2*t - 1
	return bessel(beta*math.Sqrt(max(0, 1-x*x))) / bessel(beta)
}

func bessel(x float64) float64 {
	s, t := 1.0, 1.0
	for k := 1; k < 50; k++ {
		t *= (x / 2) / float64(k)
		s += t * t
	}
	return s
}
