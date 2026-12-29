package flex

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"rx888flex/dsp"
)

// What the station transmits, for those who listen along (Web-888 and OpenWebRX clients). The audio and the key on their way to
// the transmitter are turned into a signal beside a carrier, and every listener's own receiver demodulates that instead of what
// the antenna gives. It is a copy: nothing here can hold up or change a transmission. AetherSDR's slices never get it.

const (
	airRate = dsp.AudioRate
	airLag  = airRate / 10     // a listener hears it that much later: evens out the network
	airLate = airRate * 4 / 10 // further behind than that he skips
	airKeep = time.Second      // a transmission beginning again within that goes on
	airRamp = airRate / 200    // of a CW edge
	airTail = 2 * airRamp      // samples, for the last edge
)

type airing struct {
	off bool // nobody listens along; fixed before Run

	mu    sync.Mutex // the innermost lock
	by    any        // who transmits, or did
	on    bool
	hz    float64
	mode  string
	mark  float64
	gen   int // counts transmissions
	end   time.Time
	since time.Time // when it began
	fed   time.Time // of the last audio
	got   bool      // anything has come in this transmission
	live  bool      // anything has come through here: with the microphone at the radio nothing does

	buf []complex64 // ring, beside the carrier
	wr  int64

	half  dsp.Halver
	hist  []float32
	phase float64 // FM
	pre   float32

	edges []cwEdge
	next  time.Time // where the next character of a text begins
	chars []time.Time
	skew  time.Duration // the transmitter came later than the key
	down  bool
	env   int
	at    time.Time // of wr, CW only
}

// airTap is one listener's place in it, used by his receiver only.
type airTap struct {
	gen   int
	pos   int64
	wait  bool
	phase float64
}

// airTaps make the upper sideband of real audio: 0 to 11 kHz.
var airTaps = func() (h [255]complex64) {
	const w, c = 11000. / airRate, 5500. / airRate
	for i := range h {
		x := float64(i - len(h)/2)
		v := w
		if x != 0 {
			v = math.Sin(math.Pi*w*x) / (math.Pi * x)
		}
		v *= 2 * (.42 + .5*math.Cos(2*math.Pi*x/float64(len(h))) + .08*math.Cos(4*math.Pi*x/float64(len(h))))
		s, co := math.Sincos(2 * math.Pi * c * x)
		h[i] = complex(float32(v*co), float32(v*s))
	}
	return
}()

func (o *airing) cw() bool { return strings.HasPrefix(o.mode, "CW") }

// start: the transmitter of by is on the air.
func (o *airing) start(by any, hz float64, mode string, mark float64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.on {
		return // never two at once; and the same one may say it again
	}
	now := time.Now()
	if o.by != by || len(o.edges) > 0 && now.Sub(o.edges[0].at) > 2*time.Second {
		o.edges, o.chars, o.next = nil, nil, time.Time{}
	}
	if o.by != by || o.hz != hz || o.mode != mode || o.mark != mark || o.gen == 0 || now.Sub(o.end) > airKeep {
		o.gen++
		o.by, o.hz, o.mode, o.mark = by, hz, mode, mark
		o.wr, o.live, o.env, o.phase, o.pre = 0, false, 0, 0, 0
		o.half, o.hist = dsp.Halver{}, nil
		if o.buf == nil {
			o.buf = make([]complex64, 1<<15)
		}
	}
	o.on, o.down, o.skew, o.since = true, false, 0, now
	if !o.cw() {
		o.edges = nil
	}
	if o.got = len(o.edges) > 0; o.got {
		if d := now.Sub(o.edges[0].at); d > 0 { // the rhythm has waited for the transmitter
			o.skew = d
			o.next = o.next.Add(d)
			for i := range o.edges {
				o.edges[i].at = o.edges[i].at.Add(d)
			}
			for i := range o.chars {
				o.chars[i] = o.chars[i].Add(d)
			}
		}
		o.wake(now)
	}
}

// move: the transmitter was tuned.
func (o *airing) move(by any, hz float64) {
	o.mu.Lock()
	if o.on && o.by == by {
		o.hz = hz
	}
	o.mu.Unlock()
}

// stop: it receives again. What has not been heard yet still is.
func (o *airing) stop(by any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.by != by {
		return
	}
	o.skew = 0
	if !o.on {
		return
	}
	now := time.Now()
	o.extend(now)
	// The rest of a text stays: with a short break-in delay the radio receives between the words. start drops it when it is old.
	for len(o.edges) > 0 && !o.edges[0].down {
		o.edges = o.edges[1:]
	}
	if o.down = false; len(o.edges) == 0 {
		o.chars, o.next = nil, time.Time{}
	}
	if o.live && o.cw() {
		rest := o.edges
		o.edges = nil // not yet, although the tail may reach into them
		o.fill(airTail)
		o.edges = rest
		o.at = o.at.Add(airTail * time.Second / airRate)
	}
	o.on, o.end = false, now
}

// audio takes 48 kHz of what by transmits, full scale = 1.
func (o *airing) audio(by any, x []float32) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.on || o.by != by || o.cw() {
		return
	}
	o.live, o.got, o.fed = true, true, time.Now()
	a := o.half.Run(x)
	switch o.mode {
	case "AM", "SAM":
		for _, v := range a {
			o.put(complex(.5+.45*min(max(v, -1), 1), 0))
		}
		return
	case "FM", "NFM", "DFM":
		for _, v := range a {
			if o.mode != "DFM" { // the receiver takes the highs down again
				v, o.pre = (v-.922*o.pre)*2.5, v
			}
			o.phase = math.Mod(o.phase+2*math.Pi*2500/airRate*float64(min(max(v, -1), 1)), 2*math.Pi)
			s, c := math.Sincos(o.phase)
			o.put(complex(float32(c), float32(s)))
		}
		return
	}
	lower := o.mode == "LSB" || o.mode == "DIGL" || o.mode == "RTTY"
	o.hist = append(o.hist, a...)
	i := 0
	for ; i+len(airTaps) <= len(o.hist); i++ {
		var re, im float32
		for k, v := range o.hist[i : i+len(airTaps)] {
			t := airTaps[len(airTaps)-1-k]
			re += v * real(t)
			im += v * imag(t)
		}
		if lower {
			im = -im
		}
		o.put(complex(re, im))
	}
	o.hist = o.hist[:copy(o.hist, o.hist[i:])]
}

func (o *airing) put(v complex64) { o.buf[o.wr&int64(len(o.buf)-1)] = v; o.wr++ }

// key takes an edge of by's key. It may lie ahead, and come before the transmitter is on.
func (o *airing) key(by any, down bool, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.on && (o.by != by || !o.cw()) || !o.on && !down && len(o.edges) == 0 {
		return
	}
	o.claim(by)
	o.edge(at.Add(o.skew), down)
}

// claim prepares for edges of by before it transmits.
func (o *airing) claim(by any) {
	if !o.on && (o.by != by || len(o.edges) > 0 && time.Since(o.edges[0].at) > 2*time.Second) {
		if o.by != by {
			o.by, o.end = by, time.Time{} // nothing to go on with
		}
		o.edges, o.chars, o.next = nil, nil, time.Time{}
	}
}

func (o *airing) edge(at time.Time, down bool) {
	if len(o.edges) > 10000 { // nobody types that far ahead
		return
	}
	if n := len(o.edges); n > 0 && at.Before(o.edges[n-1].at) {
		at = o.edges[n-1].at
	}
	o.edges = append(o.edges, cwEdge{at, down})
	if o.on {
		o.got = true
		now := time.Now()
		o.wake(now)
		o.extend(now)
	}
}

func (o *airing) wake(now time.Time) {
	if !o.live {
		o.live, o.at = true, now
		if e := o.edges[0].at; e.Before(now) {
			o.at = e
		}
	}
}

// text is Morse code the radio makes itself.
func (o *airing) text(by any, s string, dit time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.on && (o.by != by || !o.cw()) {
		return
	}
	o.claim(by)
	at := time.Now()
	if o.next.After(at) {
		at = o.next
	}
	for _, c := range strings.ToUpper(s) {
		o.chars = append(o.chars, at)
		code := morseCode[c]
		if code == "" {
			at = at.Add(4 * dit)
			continue
		}
		for _, e := range code {
			o.edge(at, true)
			n := time.Duration(1)
			if e == '-' {
				n = 3
			}
			at = at.Add(n * dit)
			o.edge(at, false)
			at = at.Add(dit)
		}
		at = at.Add(2 * dit)
	}
	o.next = at
}

// erase takes back the last n characters of a text, as far as they are not on the air yet; n < 0: everything.
func (o *airing) erase(by any, n int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.by != by {
		return
	}
	now := time.Now()
	from := now
	if n >= 0 {
		i := max(len(o.chars)-n, 0)
		for i < len(o.chars) && o.chars[i].Before(now) {
			i++
		}
		if i == len(o.chars) {
			return
		}
		from = o.chars[i]
		o.chars = o.chars[:i]
	} else {
		o.chars = nil
	}
	o.next = from
	if o.on {
		o.extend(now)
	}
	for i, e := range o.edges {
		if !e.at.Before(from) {
			o.edges = o.edges[:i]
			break
		}
	}
	if n < 0 {
		o.down = false
		if !o.on {
			o.edges = nil
		}
	}
}

// extend writes the keyed carrier up to now.
func (o *airing) extend(now time.Time) {
	if !o.on || !o.live || !o.cw() {
		return
	}
	d := now.Sub(o.at)
	if d > 10*time.Second { // nobody has listened: only what counts
		o.at = now.Add(-time.Second)
		d = time.Second
	}
	if n := int(d * airRate / time.Second); n > 0 {
		o.fill(n)
		o.at = o.at.Add(time.Duration(n) * time.Second / airRate)
	}
}

func (o *airing) fill(n int) {
	used := 0
	for i := range n {
		for used < len(o.edges) && o.edges[used].at.Sub(o.at) <= time.Duration(i)*time.Second/airRate {
			o.down = o.edges[used].down
			used++
		}
		if o.down {
			o.env = min(o.env+1, airRamp)
		} else {
			o.env = max(o.env-1, 0)
		}
		var v float64
		if o.env > 0 {
			v = math.Sin(math.Pi / 2 * float64(o.env) / airRamp)
		}
		o.put(complex(float32(.7*v*v), 0))
	}
	o.edges = slices.Delete(o.edges, 0, used)
}

// band is where the signal lies beside the carrier.
func (o *airing) band() (lo, hi float64) {
	switch o.mode {
	case "CW", "CWU", "CWL":
		return 0, 0
	case "LSB", "DIGL":
		return -3000, -100
	case "RTTY":
		return o.mark - 3000, o.mark - 100
	case "AM", "SAM", "FM", "NFM", "DFM":
		return -3000, 3000
	}
	return 100, 3000
}

// listen is dsp.Receiver.Own for one listener: it replaces x if the station transmits where he listens.
func (o *airing) listen(r *airTap) func(x []complex64, p *dsp.RxParams) bool {
	return func(x []complex64, p *dsp.RxParams) bool {
		if o.off {
			return false
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		if !o.live {
			return false
		}
		o.extend(time.Now())
		if r.gen != o.gen {
			*r = airTap{gen: o.gen, wait: true}
			if !o.on { // came too late
				r.pos = o.wr
			}
		}
		if !o.on && r.pos >= o.wr {
			r.wait = true
			return false
		}
		off := o.hz - p.RF
		lo, hi := o.band()
		a, b := max(lo+off, p.Lo), min(hi+off, p.Hi)
		if b < a || b-a < min(300, hi-lo, p.Hi-p.Lo) {
			r.pos, r.wait = o.wr, true // should he come here, then not to what is over
			return false
		}
		if o.wr-r.pos > airLate {
			r.pos = o.wr - airLag
		}
		have := o.wr - r.pos
		if r.wait && o.on && have < airLag {
			clear(x)
			return true
		}
		n := int(min(have, int64(len(x))))
		r.wait = n < len(x)
		if o.mode == "RTTY" {
			off += o.mark
		}
		st := 2 * math.Pi * off / airRate
		for i := range n {
			s, c := math.Sincos(r.phase)
			x[i] = o.buf[(r.pos+int64(i))&int64(len(o.buf)-1)] * complex(float32(c), float32(s))
			r.phase += st
		}
		r.phase = math.Mod(r.phase, 2*math.Pi)
		r.pos += int64(n)
		clear(x[n:])
		return true
	}
}

// key moves the transceiver's CW key, and lets the listeners hear it.
func (t *TRX) key(down bool) bool {
	ok := t.rig.Key(down)
	if ok {
		t.s.air.key(t, down, time.Now())
	}
	return ok
}

// heardMic passes on the tone of a TUNE.
type heardMic struct {
	Mic
	t *TRX
}

func (m heardMic) Write(x []float32) { m.t.s.air.audio(m.t, x); m.Mic.Write(x) }

// relayAir finds out what a client transmits with the real FlexRadio, from the words and packets that pass by.
type relayAir struct {
	mu     sync.Mutex
	slices map[string]*airSlice
	dec    txDecoder
	clock  cwClock
	wpm    int
	dax    bool
	tune   bool // a carrier, whatever the microphone hears
	mic    string
	on     bool
}

type airSlice struct {
	handle, mode string
	hz, xit      float64
	mark         float64
	tx, xitOn    bool
}

func (x *relaySession) airSlice() *airSlice {
	x.mu.Lock()
	h := x.handle
	x.mu.Unlock()
	for _, l := range x.on.slices {
		if l.tx && l.hz > 0 && (l.handle == "" || sameHandle(l.handle, h)) {
			return l
		}
	}
	return nil
}

func (l *airSlice) freq() float64 {
	if l.xitOn {
		return l.hz + l.xit
	}
	return l.hz
}

// airStatus reads a status line of the radio, the text after "S…|".
func (x *relaySession) airStatus(s string) {
	air := &x.r.s.air
	a := &x.on
	w := strings.Fields(s)
	if air.off || len(w) < 2 {
		return
	}
	switch w[0] {
	case "slice", "transmit", "cwx", "interlock":
	default:
		return
	}
	m := kv(w[1:])
	val := func(k string, to *float64, by float64) {
		if v, err := strconv.ParseFloat(m[k], 64); err == nil && math.Abs(v) < 1e6 {
			*to = math.Round(v * by)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch w[0] {
	case "slice":
		if m["in_use"] == "0" || slices.Contains(w, "removed") {
			delete(a.slices, w[1])
			return
		}
		l := a.slices[w[1]]
		if l == nil {
			if len(a.slices) > 32 {
				return
			}
			if a.slices == nil {
				a.slices = map[string]*airSlice{}
			}
			l = &airSlice{mark: 2125}
			a.slices[w[1]] = l
		}
		if v := m["client_handle"]; v != "" {
			l.handle = v
		}
		if v := m["mode"]; v != "" {
			l.mode = v
		}
		if v := m["tx"]; v != "" {
			l.tx = v == "1"
		}
		if v := m["xit_on"]; v != "" {
			l.xitOn = v == "1"
		}
		val("rf_frequency", &l.hz, 1e6)
		val("xit_freq", &l.xit, 1)
		val("rtty_mark", &l.mark, 1)
		if a.on {
			if l := x.airSlice(); l != nil {
				air.start(x, l.freq(), l.mode, l.mark) // in case the transmitter was reported first
				air.move(x, l.freq())
			}
		}
	case "transmit", "cwx":
		for _, k := range []string{"wpm", "speed"} {
			if v, err := strconv.Atoi(m[k]); err == nil && v >= 5 && v <= 100 {
				a.wpm = v
			}
		}
		if v := m["dax"]; v != "" {
			a.dax = v == "1"
		}
		if v := m["tune"]; v != "" {
			a.tune = v == "1"
		}
		if v := m["mic_selection"]; v != "" {
			a.mic = v
		}
	case "interlock":
		on, _ := x.transmitting()
		if on == a.on {
			return
		}
		if a.on = on; !on {
			air.stop(x)
		} else if l := x.airSlice(); l != nil {
			a.dec = txDecoder{}
			air.start(x, l.freq(), l.mode, l.mark)
		}
	}
}

// airCommand reads what the client says about CW: "cw key 1 time=… index=…", which comes over UDP, too, and "cwx …".
func (x *relaySession) airCommand(s string) {
	air := &x.r.s.air
	if air.off || !strings.HasPrefix(s, "cw") {
		return
	}
	a := &x.on
	f := strings.Fields(s)
	if len(f) < 2 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch f[0] + " " + f[1] {
	case "cw key":
		f = f[2:]
		if len(f) > 0 && f[0] == "immediate" {
			f = f[1:]
		}
		if len(f) == 0 {
			return
		}
		if at, ok := a.clock.at(time.Now(), kv(f[1:]), true); ok {
			air.key(x, f[0] == "1", at)
		}
	case "cwx send":
		_, t, _ := strings.Cut(s, "send")
		t = strings.TrimSpace(t)
		if strings.HasPrefix(t, "\"") {
			t, _, _ = strings.Cut(t[1:], "\"")
		} else {
			t, _, _ = strings.Cut(t, " ")
		}
		if len(t) > 1000 {
			return
		}
		w := a.wpm
		if w == 0 {
			w = 20
		}
		air.text(x, strings.NewReplacer("\x7f", " ", "\x1e", "\"").Replace(t), time.Duration(float64(1200*time.Millisecond)/float64(w)))
	case "cwx wpm", "cw wpm":
		if len(f) > 2 {
			if v, err := strconv.Atoi(f[2]); err == nil && v >= 5 && v <= 100 {
				a.wpm = v
			}
		}
	case "cwx clear":
		air.erase(x, -1)
	case "cwx erase":
		if len(f) > 2 {
			if v, err := strconv.Atoi(f[2]); err == nil && v > 0 {
				air.erase(x, v)
			}
		}
	}
}

// airHand: the client keys the radio, or ends it. Status lines may come later than the first sound.
func (x *relaySession) airHand(what, v string) {
	on := v == "1" || v == "on"
	if what == "xmit" {
		if !on { // broken off, and with it what was left of a text
			x.r.s.air.erase(x, -1)
		}
		return
	}
	x.on.mu.Lock()
	x.on.tune = on
	x.on.mu.Unlock()
}

// airPacket reads what the client sends to the radio's stream port: microphone, DAX, or edges of the key.
func (x *relaySession) airPacket(b []byte) {
	air := &x.r.s.air
	if air.off || len(b) <= vitaHeader {
		return
	}
	pcc := uint16(b[14])<<8 | uint16(b[15])
	p := b[vitaHeader:]
	if pcc == pccAudio && strings.HasPrefix(string(p[:min(len(p), 7)]), "cw key ") {
		x.airCommand(strings.TrimRight(string(p), "\x00"))
		return
	}
	a := &x.on
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.on || a.tune || pcc == pccOpus && (a.dax || a.mic != "" && a.mic != "PC") || pcc != pccOpus && !a.dax {
		return
	}
	if y, err := a.dec.pcm(pcc, p); err == nil {
		sane(y)
		air.audio(x, y)
	}
}
