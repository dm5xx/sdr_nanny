package flex

import (
	"log"
	"math"
	"runtime"
	"slices"
	"sync/atomic"

	"rx888flex/dsp"
)

// Source is one receiver behind the server. Clients see it as an antenna:
// every slice and every panadapter listens on one of them.
type Source struct {
	Name string // antenna name
	FS   float64
	Trim float64

	s        *Server
	fe       FrontEnd
	direct   Direct        // nil if the front end delivers samples
	trx      *TRX          // the transceiver whose receiver this is, only with direct
	inputs   Inputs        // nil if it has only one antenna socket
	tuner    Tuner         // nil if the front end sees everything at once
	base     atomic.Uint64 // radio frequency at 0 Hz of the sample stream
	wb       *dsp.Wideband
	cal      atomic.Uint64 // dBFS -> dBm
	up       atomic.Bool
	peak     atomic.Uint64
	wide     *wideHub
	gain     float64 // guarded by Server.mu
	autoGain bool    // guarded by Server.mu
	quiet    int     // housekeeping only
	autoMax  float64

	use, show, off, least float64 // see Tuner.Window

	kiwi    kiwiState
	guests  map[*guest]bool // listeners of the Web-888 side, guarded by Server.mu
	webPort atomic.Int32    // where that is, 0 = nowhere
}

// Inputs is a front end with several antenna sockets, of which one is in use.
// Each is offered as an antenna of its own; all slices of the receiver share it.
type Inputs interface {
	Inputs() []string
	Input() string
	SetInput(name string)
}

// antenna is the name clients see.
func (r *Source) antenna() string {
	if r.inputs != nil {
		return r.inputs.Input()
	}
	return r.Name
}

func (r *Source) names() []string {
	if r.inputs != nil {
		return r.inputs.Inputs()
	}
	return []string{r.Name}
}

// connect switches to the socket called name and says whether that changed anything. Never while transmitting or about to.
func (r *Source) connect(name string) bool {
	if r.inputs == nil || name == r.inputs.Input() || !slices.Contains(r.inputs.Inputs(), name) || r.s.txOn.Load() || r.s.txT != nil {
		return false
	}
	r.inputs.SetInput(name)
	return true
}

// AddSource attaches a receiver before Run; fs is its true sample rate.
func (s *Server) AddSource(name string, fs, trim float64, fe FrontEnd, workers int) *Source {
	if workers <= 0 {
		workers = min(max(runtime.NumCPU()-1, 1), 4)
	}
	r := &Source{Name: name, FS: fs, Trim: trim, s: s, fe: fe, autoMax: 20, wb: dsp.NewWideband(workers), guests: map[*guest]bool{}}
	r.wide = &wideHub{r: r}
	r.wb.Tick = func(n int64) { s.audioTick(r, float64(n)*dsp.Hop/r.FS*dsp.AudioRate) }
	r.inputs, _ = fe.(Inputs)
	if r.tuner, _ = fe.(Tuner); r.tuner != nil {
		r.use, r.show, r.off, r.least = r.tuner.Window()
		r.autoMax = float64(r.tuner.AutoMax())
		r.base.Store(math.Float64bits(-1e12))
		r.follow(14.1e6)
		s.slack = 6 // a slower sample stream brings its blocks in larger lumps
	}
	r.updateCal()
	s.sources = append(s.sources, r)
	return r
}

func (r *Source) online() bool { return r.up.Load() }

// Sink takes raw samples.
func (r *Source) Sink(x []int16) { r.wb.Write(x) }

// SetOnline tells clients whether the receiver is there. Slices of a receiver
// that goes away move to another one, and back when it returns.
func (r *Source) SetOnline(on bool) {
	if r.up.Swap(on) == on {
		return
	}
	s := r.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.firstOnline() == nil { // as a radio that has been switched off
		for x := range s.sessions {
			x.conn.Close()
		}
		return
	}
	for _, p := range s.pans {
		p.src = s.pickFor(p.center, p.want, p.src)
		p.setSpan(p.span)
	}
	for _, l := range s.slices {
		l.use(s.pickFor(l.p.Freq, l.want, l.src))
	}
	s.tellAntennas()
}

func (s *Server) tellAntennas() {
	for _, p := range s.pans {
		p.report()
	}
	for _, l := range s.slices {
		l.report("rxant", "ant_list", "txant", "tx_ant_list", "RF_frequency", "xit_on")
	}
}

// firstOnline prefers a receiver with samples: a transceiver hears one frequency only.
func (s *Server) firstOnline() (d *Source) {
	for _, r := range s.sources {
		if r.online() {
			if r.direct == nil {
				return r
			}
			if d == nil {
				d = r
			}
		}
	}
	return d
}

func (s *Server) source(name string) *Source {
	for _, r := range s.sources {
		if r.Name == name || slices.Contains(r.names(), name) {
			return r
		}
	}
	return nil
}

// pick is the wanted receiver if it is there, else the current one, else any.
func (s *Server) pick(want string, cur *Source) *Source {
	if r := s.source(want); r != nil && r.online() {
		return r
	}
	if cur != nil && cur.online() {
		return cur
	}
	if r := s.firstOnline(); r != nil {
		return r
	}
	return s.sources[0]
}

// pickFor is pick for a change nobody asked for: it must not change the
// frequency, and with it a transmitter, as long as some receiver reaches hz.
func (s *Server) pickFor(hz float64, want string, cur *Source) *Source {
	r := s.pick(want, cur)
	if hz <= r.maxHz() {
		return r
	}
	if cur != nil && cur.online() {
		return cur
	}
	for _, o := range s.sources {
		if o.online() && hz <= o.maxHz() {
			return o
		}
	}
	return r
}

// antennas lists what can be chosen; a chosen one that is away stays in the list.
func (s *Server) antennas(cur string) string {
	l, seen := "", false
	for _, r := range s.sources {
		for _, n := range r.names() {
			if r.online() || n == cur {
				l += "," + n
				seen = seen || n == cur
			}
		}
	}
	if !seen {
		l += "," + cur
	}
	return l[1:]
}

func (r *Source) maxHz() float64 {
	if r.direct != nil {
		return r.direct.MaxHz()
	}
	if t, ok := r.fe.(interface{ MaxHz() float64 }); ok {
		return t.MaxHz()
	}
	if r.tuner != nil {
		return 60e6
	}
	return r.FS/2 - 5000
}

func (r *Source) baseHz() float64 { return math.Float64frombits(r.base.Load()) }

// lo is the tuned frequency, the middle of the window.
func (r *Source) lo() float64 { return r.baseHz() + r.FS/4 }

// rel turns a radio frequency into one of the sample stream. What the receiver
// does not see goes beyond the end of the stream's spectrum, where it is silent.
func (r *Source) rel(hz float64) float64 {
	if r.tuner == nil {
		return hz
	}
	if math.Abs(hz-r.lo()) < r.show {
		return hz - r.baseHz()
	}
	return r.FS
}

// span is the widest panadapter that makes sense.
func (r *Source) span() float64 {
	if d, ok := r.direct.(interface{ Span() float64 }); ok {
		return d.Span()
	}
	if r.direct != nil {
		return directSpan
	}
	if r.tuner != nil {
		return 2 * r.show
	}
	return min(maxPan, r.FS/2)
}

// follow moves the window if hz is not well inside it; the caller holds mu.
func (r *Source) follow(hz float64) {
	if r.tuner == nil || math.Abs(hz-r.lo()) < r.use {
		return
	}
	r.window(math.Round(hz/10e3)*10e3 + r.off)
}

func (r *Source) window(lo float64) {
	b := max(lo, r.least) - r.FS/4
	if b == r.baseHz() {
		return
	}
	r.tuner.SetCenter(b + r.FS/4)
	r.base.Store(math.Float64bits(b))
	for _, l := range r.s.slices {
		if l.src == r {
			l.tuneRx()
		}
	}
	for g := range r.guests {
		g.tune(r)
	}
}

// view moves the window for a panadapter centred on hz, as far as that leaves
// no slice of this receiver behind.
func (r *Source) view(hz, span float64) {
	d := math.Abs(hz - r.lo())
	if r.tuner == nil || r.s.txOn.Load() || d+span/2 < r.show {
		return
	}
	lo := math.Round(hz/10e3)*10e3 + r.off
	for _, l := range r.s.slices {
		if l.src == r && math.Abs(l.p.Freq-r.lo()) < r.show && math.Abs(l.p.Freq-lo) > r.use {
			if d < r.show {
				return
			}
			break // the view has left the window altogether: it wins
		}
	}
	for g := range r.guests {
		if d < r.show && math.Abs(g.p.Freq-r.lo()) < r.show && math.Abs(g.p.Freq-lo) > r.use {
			return
		}
	}
	r.window(lo)
}

// SetGain changes the front-end gain for everyone; there is only one ADC.
func (r *Source) SetGain(db float64) {
	lo, hi := r.fe.GainRange()
	db = math.Round(min(max(db, float64(lo)), float64(hi)))
	if err := r.fe.SetGain(db); err != nil {
		log.Printf("[%s] Verstärkung: %v", r.Name, err)
	}
	r.updateCal()
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.gain == db {
		return
	}
	r.gain = db
	for _, p := range r.s.pans {
		if p.src == r {
			p.sess.status("display pan 0x%08X client_handle=0x%08X rfgain=%.0f", p.id, p.sess.handle, db)
		}
	}
}

func (r *Source) updateCal() {
	r.cal.Store(math.Float64bits(r.fe.FullScaleDBm() - r.fe.NetGain() + r.Trim))
}

func (r *Source) calDB() float64 { return math.Float64frombits(r.cal.Load()) }

// EnableAutoGain keeps the ADC between -26 and -6 dBFS peak until the operator
// moves the RF gain slider.
func (r *Source) EnableAutoGain() { r.s.mu.Lock(); r.autoGain = true; r.s.mu.Unlock() }

// StartGain is where the automatic begins.
func (r *Source) StartGain() float64 { return min(max(10, r.autoMax/2), r.autoMax) }

// UserGain is the web page's gain control; nil switches the automatic on.
func (r *Source) UserGain(db *float64) {
	r.s.mu.Lock()
	r.autoGain = db == nil
	r.s.mu.Unlock()
	if db != nil {
		r.SetGain(*db)
	}
}

// tick runs every 200 ms.
func (r *Source) tick() {
	if !r.online() || r.direct != nil {
		return
	}
	if r.tuner != nil { // the hardware reports its true gain a little later
		r.updateCal()
	}
	pk := 20 * math.Log10(float64(r.wb.Peak.Swap(0)+1)/32768)
	r.peak.Store(math.Float64bits(pk))
	r.s.mu.Lock()
	on, g := r.autoGain, r.gain
	r.s.mu.Unlock()
	lo, hi := r.fe.GainRange()
	switch {
	case !on, r.s.txOn.Load(): // the own transmission says nothing about the band
	case pk > -4 && g > float64(lo):
		r.SetGain(g - 3)
		r.quiet = 0
	case pk < -14 && g < min(r.autoMax, float64(hi)):
		if r.quiet++; r.quiet >= 25 { // five quiet seconds
			r.SetGain(g + 1)
			r.quiet = 20
		}
	default:
		r.quiet = 0
	}
}

// Load is what the log's load watch needs.
func (r *Source) Load() (online bool, blocks, lost int64) {
	return r.online(), r.wb.Blocks.Load(), r.wb.Lost.Load()
}

// hasNB: the blanker works on samples.
func (r *Source) hasNB() bool { return r.direct == nil }

// hasRIT: a transceiver's own receiver stays on its dial.
func (r *Source) hasRIT() bool { return r.direct == nil || r.trx != nil && r.trx.remote }
