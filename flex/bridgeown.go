package flex

import (
	"math"
	"slices"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
)

// Our own receivers on the OpenWebRX port. It shows the receiver behind the slice selected in AetherSDR, around its
// panadapter. While no AetherSDR leads, listeners may choose the band of a receiver that sees only a window (or, a
// transceiver, one frequency); the last one wins. One that sees everything follows AetherSDR only.

// spot is where a receiver of ours is to be shown.
type spot struct {
	src          *Source
	hz           float64 // the slice, or the dial
	mode         string
	center, span float64
	pan          [2]float64 // middle and width of the panadapter of AetherSDR, 0 = none
	led          bool       // by a slice: listeners must not move the receiver
	free         bool       // listeners may
	by           *listener  // he has just chosen the band
}

// bandWish is a listener's choice.
type bandWish struct {
	band *owrxBand
	by   *listener
}

// owrxBand is a band a listener can choose.
type owrxBand struct {
	id, name string
	mid      float64
}

var owrxBands = []owrxBand{{"160m", "160 m", 1.9e6}, {"80m", "80 m", 3.65e6}, {"60m", "60 m", 5.36e6}, {"40m", "40 m", 7.1e6},
	{"30m", "30 m", 10.125e6}, {"20m", "20 m", 14.175e6}, {"17m", "17 m", 18.118e6}, {"15m", "15 m", 21.225e6},
	{"12m", "12 m", 24.94e6}, {"10m", "10 m", 28.5e6}, {"6m", "6 m", 50.15e6}}

const (
	ownTick   = 50 * time.Millisecond
	ownRows   = 24              // rows of the waterfall a second
	ownWide   = 1e6             // the widest section
	ownFree   = 190e3           // that without a panadapter
	ownSettle = 2 * time.Second // until a transceiver has followed a listener
)

// tap tells a listener's receiver about the samples it gets.
type tap struct {
	cal   *atomic.Uint64 // full scale -> dBm
	pause *atomic.Bool   // the station transmits
}

// AddBridge attaches the port before Run.
func (s *Server) AddBridge(b *Bridge) { b.s, s.bridge = s, b }

// steerable: the listeners may move it, and it is ours.
func (r *Source) steerable() bool {
	return r.tuner != nil || r.direct != nil && r.trx != nil && !r.trx.remote
}

// spot finds the receiver to be shown. Only the goroutine of Run calls it.
func (b *Bridge) spot() (p spot, ok bool) {
	b.mu.Lock()
	ask := b.ask
	b.ask = nil
	b.mu.Unlock()
	s := b.s
	s.mu.Lock()
	defer s.mu.Unlock()

	// Of several AetherSDR the one whose slice was selected or tuned last.
	type place struct {
		src *Source
		hz  float64
	}
	seen := map[*slice]any{}
	for i := range 64 {
		if l := s.slices[i]; l != nil && l.active && l.src.online() {
			seen[l] = place{l.src, l.p.Freq}
			if seen[l] != b.seen[l] {
				b.lead = l
			}
		}
	}
	b.seen = seen
	if seen[b.lead] == nil {
		b.lead = nil
		for l := range seen {
			if b.lead == nil || l.id < b.lead.id {
				b.lead = l
			}
		}
	}
	if l := b.lead; l != nil {
		b.last, b.place = l.src, l.p.Freq
		p = spot{src: l.src, hz: l.p.Freq, mode: l.p.Mode, center: l.pan.center, span: l.pan.span, led: true}
		if l.src.direct != nil {
			if hz, mode, ok := l.src.trx.rig.Dial(); ok {
				p.hz, p.mode = hz, mode
			}
			p.pan = [2]float64{p.center, p.span}
			p.center = p.hz // it hears nowhere else
		}
		return p, true
	}
	for i := range 64 { // a panadapter without a slice: an AetherSDR looks at it all the same
		if a := s.pans[i]; a != nil && a.src.online() {
			b.last, b.place = a.src, a.center
			p = spot{src: a.src, hz: a.center, center: a.center, span: a.span, led: true}
			if a.src.direct != nil {
				if hz, mode, ok := a.src.trx.rig.Dial(); ok {
					p.hz, p.mode = hz, mode
				}
				p.pan = [2]float64{a.center, a.span}
				p.center = p.hz
			}
			return p, true
		}
	}

	// An AetherSDR that uses one as a Web-888.
	var g *guest
	for _, r := range s.sources {
		if x := r.follower(); r.online() && x != nil && (g == nil || x.at.After(g.at)) {
			g = x
			p = spot{src: r, hz: x.p.Freq, mode: x.p.Mode, center: x.p.Freq, span: ownFree}
			b.last, b.place = r, x.p.Freq
		}
	}
	if g != nil {
		if d := p.src; d.direct != nil {
			if hz, mode, ok := d.trx.rig.Dial(); ok {
				p.hz, p.mode, p.center = hz, mode, hz
			}
		}
		return p, true
	}

	r := b.last
	if r == nil || !r.online() || !r.steerable() {
		i := slices.IndexFunc(s.sources, func(o *Source) bool { return o.online() && o.steerable() })
		if i < 0 {
			return p, false
		}
		r = s.sources[i]
		b.place = 0
	}
	b.last = r
	asked := ask != nil && ask.band.mid <= r.maxHz()
	if asked {
		b.place, b.placed = ask.band.mid, time.Now()
	}
	p = spot{src: r, span: ownFree, free: true}
	if asked {
		p.by = ask.by
	}
	if r.direct != nil {
		hz, mode, ok := r.trx.rig.Dial()
		if !ok {
			return p, false
		}
		if b.place == 0 || math.Abs(hz-b.place) > .45*ownFree && time.Since(b.placed) > ownSettle {
			b.place = hz
		}
		p.hz, p.mode = hz, mode
	} else {
		if b.place == 0 {
			b.place = r.lo() - r.off
		}
		if asked {
			r.view(b.place, ownFree)
		} else if math.Abs(b.place-r.lo()) > r.use { // somebody else has moved it: listening alone never does
			b.place = r.lo() - r.off
		}
		p.hz = b.place
	}
	p.center = b.place
	return p, true
}

// ears are those who listen now.
func (b *Bridge) ears() []*listener {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := make([]*listener, 0, len(b.users))
	for u := range b.users {
		l = append(l, u)
	}
	return l
}

// show tells the listeners' side what there is.
func (b *Bridge) show(p spot, center, rate float64) {
	v := bridgeView{ok: true, center: center, rate: rate, freq: p.hz, mode: p.mode, name: p.src.antenna(), dbm: true,
		dial: p.src.direct != nil, free: p.free, max: p.src.maxHz()}
	b.mu.Lock()
	b.view = v
	b.mu.Unlock()
	b.say("%s in Betrieb", v.name)
}

// play shows a receiver of ours until another one is wanted or nobody listens.
func (b *Bridge) play(p spot, stop <-chan struct{}) {
	if p.src.direct != nil {
		b.playDirect(p, stop)
	} else {
		b.playSamples(p, stop)
	}
}

// still tells whether src is to be shown further, and where.
func (b *Bridge) still(src *Source) (p spot, ok bool) {
	p, ok = b.spot()
	if !ok || p.src != src || !src.online() || b.count() == 0 {
		return p, false
	}
	if !p.led {
		if _, h := b.s.relay.client(""); h != "" { // the real FlexRadio is in use
			return p, false
		}
	}
	return p, true
}

// section chooses what of the panadapter is shown: all of it, or if that is too wide the part around the slice.
func (r *Source) section(p spot, center, rate float64) (float64, float64, int) {
	m := 256
	for dsp.Rate(r.FS, m) < 100e3 {
		m *= 2
	}
	for dsp.Rate(r.FS, m) < p.span && dsp.Rate(r.FS, 2*m) <= ownWide && (r.tuner == nil || dsp.Rate(r.FS, m) < 2*r.show) {
		m *= 2
	}
	now := dsp.Rate(r.FS, m)
	switch {
	case p.span <= now*1.02:
		center = p.center
	case now != rate || math.Abs(p.hz-center) > .4*now || math.Abs(center-p.center) > p.span/2:
		center = p.hz // and it stays there while the slice moves a little
	}
	return center, now, m
}

func (b *Bridge) playSamples(p spot, stop <-chan struct{}) {
	type part struct {
		x            []complex64
		center, rate float64
	}
	src := p.src
	in := make(chan part, 256)
	var ch *dsp.Channel
	var center, rate, at float64
	var mid *atomic.Uint64
	defer func() {
		if ch != nil {
			src.wb.Remove(ch)
		}
	}()
	tune := func(p spot) {
		c, r, m := src.section(p, center, rate)
		x := c - src.baseHz()
		if src.tuner != nil && math.Abs(c-src.lo()) > src.show+r/2 {
			x = src.FS // nothing of it is received: silence, not a mirror image
		}
		if r != rate {
			if ch != nil {
				src.wb.Remove(ch)
			}
			q := new(atomic.Uint64)
			mid = q
			ch = dsp.NewChannel(func(x []complex64) { // on the DSP goroutine: must not block
				select {
				case in <- part{slices.Clone(x), math.Float64frombits(q.Load()), r}:
				default:
				}
			})
		}
		mid.Store(math.Float64bits(c))
		if r != rate || x != at {
			ch.Tune(src.FS, x, m)
		}
		if r != rate {
			src.wb.Add(ch)
		}
		center, rate, at = c, r, x
		b.show(p, c, r)
	}
	tune(p)
	from := &tap{&src.cal, &b.s.txOn}
	spec := dsp.NewIQSpec(iqFFT)
	t := time.NewTicker(ownTick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			p, ok := b.still(src)
			if !ok {
				return
			}
			was := rate
			if tune(p); rate != was {
				spec = dsp.NewIQSpec(iqFFT)
			}
		case q := <-in:
			if q.rate != rate {
				continue
			}
			users := b.ears()
			for _, u := range users {
				u.feed(from, q.x, len(q.x), q.rate, q.center, false)
			}
			cal := float32(src.calDB())
			spec.Write(q.x, int(q.rate)/ownRows, func(row []float32) {
				for i := range row {
					row[i] += cal
				}
				m := packSpectrum(row)
				for _, u := range users {
					u.look(m)
				}
			})
		}
	}
}

// playDirect shows a transceiver that hears one frequency only. Every listener is a guest of it, as on its Web-888 side;
// who has not tuned lately hears what the radio hears, and his dial goes along (listener.write).
func (b *Bridge) playDirect(p spot, stop <-chan struct{}) {
	src, s := p.src, b.s
	guests := map[*listener]*guest{}
	defer func() {
		s.mu.Lock()
		for _, g := range guests {
			delete(src.guests, g)
		}
		s.mu.Unlock()
	}()
	row, wide := make([]float32, iqFFT), make([]float32, iqFFT)
	t := time.NewTicker(ownTick)
	defer t.Stop()
	for {
		rate := ownFree
		if p.led {
			rate = math.Round(min(max(p.span, 20e3), ownWide))
		}
		b.show(p, p.center, rate)
		users := b.ears()
		type want struct {
			p     dsp.RxParams
			mode  string
			moved bool
		}
		wants := map[*listener]want{}
		for _, u := range users {
			q, mode, moved := u.radio(p)
			wants[u] = want{q, mode, moved}
		}
		s.mu.Lock()
		for u, g := range guests {
			if _, ok := wants[u]; !ok {
				delete(guests, u)
				delete(src.guests, g)
			}
		}
		for u, w := range wants {
			g := guests[u]
			if g == nil {
				g = &guest{port: true}
				g.rx = dsp.NewReceiver(src.FS, &src.cal, u.heard(g))
				g.rx.Own = s.air.listen(&airTap{})
				guests[u], src.guests[g] = g, true
			}
			if g.p != w.p {
				g.p = w.p
				g.tune(src)
			}
			if t := src.trx; w.moved && t.up && t.led == nil && s.txT == nil && !s.txOn.Load() {
				t.rig.Follow(w.p.Freq, w.mode)
			}
		}
		s.mu.Unlock()
		if p.pan[1] > 0 { // only what AetherSDR asks for, too: a wider wish would coarsen its picture
			src.direct.Spectrum(p.pan[0], p.pan[1], wide)
			for i := range row {
				hz := p.center + ((float64(i)+.5)/iqFFT-.5)*rate
				row[i] = -200
				if k := math.Floor(((hz-p.pan[0])/p.pan[1] + .5) * iqFFT); k >= 0 && k < iqFFT {
					row[i] = wide[int(k)]
				}
			}
		} else {
			src.direct.Spectrum(p.center, rate, row)
		}
		if known(row) {
			m := packSpectrum(row)
			for _, u := range users {
				u.look(m)
			}
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
		var ok bool
		if p, ok = b.still(src); !ok {
			return
		}
	}
}

// known fills the parts of a row nothing is known about with its median, from which clients make their colours.
func known(row []float32) bool {
	k := make([]float32, 0, len(row))
	for _, v := range row {
		if v > -199 {
			k = append(k, v)
		}
	}
	if len(k) == 0 {
		return false
	}
	if len(k) < len(row) {
		slices.Sort(k)
		for i, v := range row {
			if v <= -199 {
				row[i] = k[len(k)/2]
			}
		}
	}
	return true
}

// radio is what the listener wants from a transceiver, or if he has not tuned it lately what that receives anyway. moved is
// true once after he has tuned; mode is the one for the radio then.
func (l *listener) radio(v spot) (p dsp.RxParams, mode string, moved bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if v.by == l { // the radio goes where he listens in the new band
		l.moved, l.movedAt = true, time.Now()
	}
	at, o := startAt(bridgeView{center: v.center, rate: 2 * ownWide, freq: v.hz, mode: v.mode})
	p = l.p
	moved, l.moved = l.moved && v.free, false
	if v.free && time.Since(l.movedAt) < ownSettle {
		p.Freq = v.center + l.off
		p = directTune(p, l.mod)
		if mode = p.Mode; l.mod == at { // the same to him, perhaps not to the radio: USB and DIGU
			mode = v.mode
		}
		return p, mode, moved && (l.mod != at || math.Abs(p.Freq-v.hz) >= 1)
	}
	if at != l.mod || at == "cw" && p.Lo+p.Hi <= 0 {
		w := owrxModeOf(at)
		p.Mode, p.Lo, p.Hi = w.rx, w.lo, w.hi
	}
	p.Freq = v.center + float64(o)
	if at == "cw" { // the carrier is in the middle of his filter
		p.Freq += 800 - (p.Lo+p.Hi)/2
	}
	return directTune(p, at), v.mode, false
}

// heard takes the audio of a transceiver.
func (l *listener) heard(g *guest) func([]float32) {
	return func(a []float32) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.on {
			l.audio(a)
			l.level.Store(math.Float64bits(g.rx.SMeter()))
		}
	}
}
