package sunsdr

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
	"rx888flex/flex"
)

// Out is the rate of the real stream handed to the receiver chain. The
// radio's tuned frequency sits at a quarter of it.
const Out = 7.68e6

const (
	upNum = 3072 // Out / RXRate = 3072/125
	upDen = 125
)

// Radio is one SunSDR2 PRO: receiver, transmitter and its audio input.
type Radio struct {
	Ctrl, Stream int    // UDP ports, the same on both sides
	IP           string // "" or "auto": search the network
	Local        string // bind only this own address
	ExtRef       bool
	Antenna      int     // HF socket to listen on, 1 or 2; guarded by mu once running
	TXAntenna    int     // HF socket to transmit on, whatever is chosen for listening
	lively       bool    // it has been seen answering while transmitting; only used by Run
	PPM          float64 // error of the radio's clock, positive: too fast
	TX           bool    // transmitting is allowed
	TXLimit      time.Duration
	PowerTrim    float64       // dB, corrects the watts shown, not the power
	Ready        func()        // the radio is there
	Keyed        func(on bool) // it went to transmit or back

	mu      sync.Mutex
	state   string
	online  bool
	center  float64 // receive
	carrier float64 // transmit
	gain    int
	power   int // percent of full output
	drive   int // percent of full scale of the samples
	key     bool
	pressed bool      // PTT was accepted and Keyed has not told the end yet
	began   time.Time // of the current transmission; only used by Run
	sent    time.Time
	wake    chan struct{}

	att   atomic.Int64 // front end in effect, dB
	tx    atomic.Bool
	pkts  atomic.Int64            // packets of this transmission
	loud  atomic.Int64            // its largest sample, in 1/1000 of full scale
	rec   *recorder               // nil unless asked for
	meter atomic.Pointer[reading] // the latest report of this transmission, nil before the first
	most  atomic.Pointer[reading] // the highest power and the highest SWR of this transmission
	last  net.IP                  // only Run: where the radio was
	hot   atomic.Bool             // told to transmit and the end not confirmed yet; outlives a session
	seen  atomic.Bool             // this session has got samples: the right radio, and the data port works
	lastK atomic.Int64            // when the last sample packet arrived, unix ms
	mod   *modulator
	beats chan beat // the radio's clock while transmitting
	own   *dsp.OwnSpec
	onAir atomic.Uint64 // the frequency being transmitted on, Hz as float64 bits
}

func New(ip string) *Radio {
	if strings.EqualFold(ip, "auto") {
		ip = ""
	}
	return &Radio{IP: ip, Ctrl: CtrlPort, Stream: StreamPort, Antenna: 1, TXAntenna: 1, TXLimit: 3 * time.Minute, state: "nicht verbunden", center: 14.1e6, power: 20, drive: 100,
		wake: make(chan struct{}, 1), mod: newModulator(), rec: newRecorder(), beats: make(chan beat, 256), own: dsp.NewOwnSpec(TXRate)}
}

func (r *Radio) say(f string, a ...any) {
	m := fmt.Sprintf(f, a...)
	r.mu.Lock()
	new := m != r.state
	r.state = m
	r.mu.Unlock()
	if new {
		log.Printf("[sunsdr] %s", m)
	}
}

func (r *Radio) kick() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// ---- as a receiver ----

func (r *Radio) State() string { r.mu.Lock(); defer r.mu.Unlock(); return r.state }

// The two HF sockets for listening, chosen like antennas. Transmitting always uses TXAntenna.
func (r *Radio) Inputs() []string { return []string{"SUNSDR-1", "SUNSDR-2"} }
func (r *Radio) Input() string    { r.mu.Lock(); defer r.mu.Unlock(); return r.Inputs()[r.Antenna-1] }
func (r *Radio) SetInput(name string) {
	r.mu.Lock()
	if i := slices.Index(r.Inputs(), name); i >= 0 {
		r.Antenna = i + 1
	}
	r.mu.Unlock()
	r.kick()
}

func (r *Radio) SetCenter(hz float64) { r.mu.Lock(); r.center = hz; r.mu.Unlock(); r.kick() }

// Window: usable to 125 kHz on either side, shown to 150 kHz, no blemish in the middle.
func (r *Radio) Window() (use, show, off, least float64) { return 125e3, 150e3, 0, 150e3 }

// The gain slider works the radio's attenuator and preamplifier. The radio's 24 bits
// go into our 16 without any gain control: steps of it were heard as clicks
// (2026-12-26); dsp.RealUp keeps what is below one step.
func (r *Radio) GainRange() (int, int) { return -20, 10 }
func (r *Radio) AutoMax() int          { return 0 }

// FullScaleDBm is the reference ArtemisSDR uses for the DX; not calibrated here.
func (r *Radio) FullScaleDBm() float64 { return 19 }
func (r *Radio) NetGain() float64      { return float64(r.att.Load()) }

func (r *Radio) SetGain(db float64) error {
	r.mu.Lock()
	r.gain = int(math.Round(db))
	r.mu.Unlock()
	r.kick()
	return nil
}

// front is the front end's step for a gain, in dB and as the radio's code.
func front(gain int) (int, uint32) {
	switch {
	case gain < -15:
		return -20, 0x80
	case gain < -5:
		return -10, 0x81
	case gain < 5:
		return 0, 0x82
	}
	return 10, 0x83
}

// ---- as a transmitter ----

func (r *Radio) Follow(hz float64, mode string) {
	r.mu.Lock()
	r.carrier = hz // taken over at the next key-down, never during a transmission
	r.mu.Unlock()
	r.mod.setMode(mode)
}

func (r *Radio) PTT(on bool) bool {
	r.mu.Lock()
	ok := !on || r.online && r.TX && r.carrier > 0 && r.seen.Load() && (r.tx.Load() || !r.hot.Load())
	if ok {
		r.key = on
		r.pressed = r.pressed || on
	}
	r.mu.Unlock()
	r.kick()
	return ok
}

func (r *Radio) Key(down bool) bool {
	if !r.TX {
		return false
	}
	if down && !r.tx.Load() {
		return true
	}
	r.mod.key(down)
	return true
}

func (r *Radio) Online() bool                  { r.mu.Lock(); defer r.mu.Unlock(); return r.online }
func (r *Radio) Dial() (float64, string, bool) { return 0, "", false } // it has no knobs
func (r *Radio) Power() int                    { r.mu.Lock(); defer r.mu.Unlock(); return r.power }
func (r *Radio) SetPower(p int)                { r.mu.Lock(); r.power = min(max(p, 1), 100); r.mu.Unlock(); r.kick() }

// Drive is the level of the samples in percent. Power is the radio's own setting on top of it.
func (r *Radio) Drive() int { r.mu.Lock(); defer r.mu.Unlock(); return r.drive }
func (r *Radio) SetDrive(p int) {
	r.mu.Lock()
	r.drive = min(max(p, 0), 100)
	r.mod.setDrive(float32(r.drive) / 100)
	r.mu.Unlock()
}

// Controls are those of AetherSDR that the modulator offers: the radio itself has none.
func (r *Radio) Controls() map[string]int {
	m := r.mod
	m.mu.Lock()
	defer m.mu.Unlock()
	step := int(math.Round(20*math.Log10(float64(m.proc))/procStep)) - 1
	if step >= 0 {
		m.step = step
	}
	return map[string]int{flex.Proc: min(step+1, 1), flex.ProcLevel: m.step, flex.FilterLow: int(m.lo), flex.FilterHigh: int(m.hi)}
}

func (r *Radio) SetControl(name string, v int) {
	m := r.mod
	c := r.Controls()
	m.mu.Lock()
	defer m.mu.Unlock()
	on := c[flex.Proc] == 1
	switch name {
	case flex.Proc:
		on = v != 0
	case flex.ProcLevel:
		m.step = min(max(v, 0), 2)
	case flex.FilterLow:
		m.lo = min(max(float64(v), 100), m.hi-500)
	case flex.FilterHigh:
		m.hi = max(min(float64(v), 5000), m.lo+500)
	}
	if m.proc = 1; on {
		m.proc = float32(math.Pow(10, procStep*float64(m.step+1)/20))
	}
}

const procStep = 3.0 // dB of the speech processor for NOR, twice for DX, three times for DX+

func (r *Radio) Effect(name string) string {
	return map[string]string{
		flex.Proc:      "Sprachprozessor in SDR-Nanny: 3, 6 oder 9 dB mehr vor dem Begrenzer (NOR, DX, DX+); bei Digimodes aus",
		flex.FilterLow: "Sendefilter in SDR-Nanny für USB und LSB, 100 bis 5000 Hz; Digimodes immer 80 bis 3500 Hz",
	}[name]
}

// Digital tells before a transmission whether its audio comes from a program.
func (r *Radio) Digital(on bool) { r.mod.setLevel(on) }

func (r *Radio) Hints() []string { return nil }

// Output is what the radio measures itself while transmitting.
func (r *Radio) Output() (watts, swr float64, at time.Time, ok bool) {
	if m := r.meter.Load(); m != nil {
		at = m.at
	}
	watts, swr, ok = r.output(time.Now())
	return
}

const (
	statusSize = 34              // of a status packet with power and SWR
	stale      = 3 * time.Second // the radio reports every 21 ms; a VPN may stall
	swrFloor   = .1              // W, below it the ratio is noise
	swrMax     = 99.0
)

type reading struct {
	watts, swr float64 // swr 0: too little power to measure
	at         time.Time
}

// parseMeter reads the transmit part of a status packet (ExpertSDR3 recorded on a PRO
// at 20 W, 2026-12-25): forward and reflected voltage as raw numbers at 6 and 8, SWR at 26
// and forward watts at 30 as floats. The SWR equals (6+8)/(6-8). The watts at 22 lag behind.
func parseMeter(b []byte, at time.Time) *reading {
	if len(b) < statusSize {
		return nil
	}
	f := func(i int) float64 { return float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))) }
	m := &reading{watts: f(30), swr: f(26), at: at}
	if !(m.watts >= 0 && m.watts < 1000) { // also NaN
		return nil
	}
	fwd, back := binary.LittleEndian.Uint16(b[6:]), binary.LittleEndian.Uint16(b[8:])
	switch {
	case m.watts < swrFloor:
		m.swr = 0
	case back >= fwd || !(m.swr >= 1 && m.swr < swrMax): // everything comes back; never show that as a good match
		m.swr = swrMax
	}
	return m
}

func (r *Radio) report(m *reading) {
	r.meter.Store(m)
	top := *m
	if o := r.most.Load(); o != nil {
		top.watts, top.swr = max(top.watts, o.watts), max(top.swr, o.swr)
	}
	r.most.Store(&top)
}

func (r *Radio) output(at time.Time) (watts, swr float64, ok bool) {
	m := r.meter.Load()
	if !r.tx.Load() || m == nil {
		return 0, 0, false
	}
	if at.Sub(m.at) > stale {
		return 0, 0, true // the stream has broken off: do not go on showing power
	}
	return m.watts, m.swr, true
}

// Transmitted is the spectrum of what is handed to the output stage, not of what
// leaves the antenna: the radio delivers no samples while it transmits.
func (r *Radio) Transmitted(c, span float64, db []float32) bool {
	return r.tx.Load() && r.own.Render(c-math.Float64frombits(r.onAir.Load()), span, db)
}

// driveByte is the radio's setting for a share of full output, which goes with its square.
func driveByte(percent int) uint32 { return uint32(math.Round(255 * math.Sqrt(float64(percent)/100))) }

// Write, Reset: the transmit audio.
func (r *Radio) Write(x []float32) { r.rec.in(x); r.mod.write(x) }
func (r *Radio) Reset()            { r.mod.reset(); r.rec.start() }

// Delay is how long audio takes from Write to the antenna, about.
const Delay = 200 * time.Millisecond // with the way to a radio behind a VPN

// ---- the connection ----

// Run delivers real samples at Out until stop closes, and leaves the radio unkeyed.
func (r *Radio) Run(sink func([]int16), onState func(bool), stop <-chan struct{}) {
	var err error
	defer func() {
		if err != nil && r.hot.Load() { // the link broke while transmitting; without an error the session has tried it already
			r.lastWord()
		}
	}()
	for {
		err = r.session(sink, onState, stop)
		r.mu.Lock()
		was := r.tx.Swap(false)
		pressed := r.pressed
		r.online, r.key, r.pressed = false, false, false
		r.mu.Unlock()
		if was {
			r.sum(time.Since(r.began))
		}
		if (was || pressed) && r.Keyed != nil {
			r.Keyed(false)
		}
		onState(false)
		select {
		case <-stop:
			return
		default:
		}
		r.say("%v", err)
		select {
		case <-stop:
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// lastWord tells the radio where it was last seen to receive, before the program ends.
func (r *Radio) lastWord() {
	c, err := listen(r.Local, r.Ctrl)
	if err != nil || r.last == nil {
		return
	}
	defer c.Close()
	r.settle(&link{ctrl: c, to: &net.UDPAddr{IP: r.last, Port: r.Ctrl}})
}

// find searches for the radio and wakes it. A given address is returned even if
// nothing answers the search, with answered = false: through a VPN no broadcast
// passes, but commands may.
func (r *Radio) find(stop <-chan struct{}) (ip net.IP, answered bool, err error) {
	c, err := listen(r.Local, 0)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	var to []net.IP
	if r.IP != "" {
		ip := net.ParseIP(r.IP).To4()
		if ip == nil {
			return nil, false, fmt.Errorf("sunsdr = %s ist keine IP-Adresse", r.IP)
		}
		to = append(to, ip)
	}
	to = append(to, net.IPv4bcast.To4())
	ifs, _ := net.InterfaceAddrs()
	for _, a := range ifs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			b := make(net.IP, 4)
			for i := range b {
				b[i] = n.IP.To4()[i] | ^n.Mask[len(n.Mask)-4+i]
			}
			to = append(to, b)
		}
	}
	b := make([]byte, 1500)
	dx := false
	for range 3 {
		for _, ip := range to {
			c.WriteToUDP(wakeUp(), &net.UDPAddr{IP: ip, Port: 9})
			c.WriteToUDP(probe(magicPRO), &net.UDPAddr{IP: ip, Port: r.Ctrl})
			c.WriteToUDP(probe(magicDX), &net.UDPAddr{IP: ip, Port: r.Ctrl})
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		for {
			n, from, err := c.ReadFromUDP(b)
			if err != nil {
				break
			}
			if n < 24 || b[1] != 0xFF || b[2] != 1 || b[3] != 0x1A || r.IP != "" && from.IP.String() != r.IP {
				continue
			}
			if b[0] == magicPRO {
				return from.IP.To4(), true, nil
			}
			dx = dx || b[0] == magicDX
		}
		select {
		case <-stop:
			return nil, false, errors.New("beendet")
		default:
		}
	}
	if dx {
		return nil, false, errors.New("nur einen SunSDR2 DX gefunden; unterstützt wird der SunSDR2 PRO")
	}
	if r.IP != "" {
		return to[0], false, nil
	}
	return nil, false, errors.New("SunSDR2 PRO nicht gefunden (eingeschaltet? im selben Netz? ExpertSDR geschlossen?)")
}

type link struct {
	ctrl, data *net.UDPConn
	to, dto    *net.UDPAddr
	ppm        float64
	odd        bool // an answer to another command has been reported
}

// do sends a command and waits for the radio to answer. Only an answer with the
// command's own code counts: a late one must not confirm another command.
func (l *link) do(p []byte) bool {
	var b [1500]byte
	l.ctrl.SetReadDeadline(time.Now().Add(-time.Second)) // forget late answers
	for {
		if _, _, err := l.ctrl.ReadFromUDP(b[:]); err != nil {
			break
		}
	}
	l.ctrl.WriteToUDP(p, l.to)
	l.ctrl.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	for {
		n, from, err := l.ctrl.ReadFromUDP(b[:])
		if err != nil {
			return false
		}
		if n < 4 || !from.IP.Equal(l.to.IP) {
			continue
		}
		if b[2] == p[2] {
			return true
		}
		if !l.odd {
			l.odd = true
			log.Printf("[sunsdr] unerwartete Antwort auf Befehl %02x: % x", p[2], b[:min(n, 32)])
		}
	}
}

func (l *link) tune(hz float64) bool {
	hz /= 1 + l.ppm/1e6
	a := l.do(freq(opFreq, hz))
	return l.do(freq(opCompanion, hz)) || a
}

func (r *Radio) session(sink func([]int16), onState func(bool), stop <-chan struct{}) error {
	ip, answered, err := r.find(stop)
	if err != nil {
		return err
	}
	r.last = ip
	l := &link{to: &net.UDPAddr{IP: ip, Port: r.Ctrl}, dto: &net.UDPAddr{IP: ip, Port: r.Stream}, ppm: r.PPM}
	if l.ctrl, err = listen(r.Local, r.Ctrl); err != nil {
		return fmt.Errorf("Port %d ist belegt – ExpertSDR oder ein anderes SunSDR-Programm schließen (%v)", r.Ctrl, err)
	}
	defer l.ctrl.Close()
	if l.data, err = listen(r.Local, r.Stream); err != nil {
		return fmt.Errorf("Port %d ist belegt – ExpertSDR oder ein anderes SunSDR-Programm schließen (%v)", r.Stream, err)
	}
	defer l.data.Close()
	l.data.SetReadBuffer(4 << 20)
	miss := 0
	r.mu.Lock()
	ant := r.Antenna
	if r.hot.Load() {
		ant = r.TXAntenna // it may still be transmitting: leave the relay alone
	}
	r.mu.Unlock()
	for _, p := range initSequence(r.ExtRef, ant) {
		if !l.do(p) {
			if miss++; miss > 1 {
				if !answered {
					return fmt.Errorf("SunSDR2 PRO unter %s antwortet weder auf die Suche noch auf Befehle (UDP-Ports %d und %d richtig? eingeschaltet? VPN verbunden? benutzt ihn ein anderes Programm oder ein anderer Rechner?)", ip, r.Ctrl, r.Stream)
				}
				return errors.New("SunSDR antwortet nicht auf die Einschaltfolge")
			}
		}
	}
	// The link may have broken while transmitting, or this program been killed: first of all receive.
	if r.hot.Load() {
		log.Print("[sunsdr] Verbindung beim Senden abgerissen – schalte das Gerät auf Empfang")
		r.settle(l)
	} else {
		r.hot.Store(r.TX) // until it says otherwise
		if !r.unkey(l) && r.TX {
			log.Print("[sunsdr] SunSDR bestätigt den Empfang nicht – bitte am Gerät prüfen, ob es noch sendet!")
		}
	}
	settled := time.Now()
	// Whatever happens: receive, then off.
	defer func() {
		if r.tx.Load() || r.hot.Load() {
			r.unkey(l)
		}
		l.do(command(opOff, nil))
	}()

	fail := make(chan error, 1)
	quit := make(chan struct{})
	var wg sync.WaitGroup
	var smu sync.Mutex // the sink takes one writer at a time
	up := dsp.NewRealUp(upNum, upDen)
	feed := func(i, q []float32) { smu.Lock(); sink(up.Run(i, q)); smu.Unlock() }
	r.lastK.Store(time.Now().UnixMilli())
	r.seen.Store(false)
	wg.Add(1)
	go func() { defer wg.Done(); r.receive(l, feed, quit, fail) }()
	defer func() { close(quit); l.data.SetReadDeadline(time.Now()); wg.Wait() }()

	r.mu.Lock()
	r.online, r.key = true, false
	r.mu.Unlock()
	r.say("SunSDR2 PRO verbunden (%s)", ip)
	onState(true)
	if r.Ready != nil {
		r.Ready()
	}
	var center float64
	att, drv := uint32(0x82), uint32(0)
	r.att.Store(0)
	var keyedAt, heard time.Time // heard: last sign of life while transmitting, zero before the first
	var txQuit chan struct{}
	var txDone chan struct{}
	endTX := func() {
		if txQuit != nil {
			close(txQuit)
			<-txDone
			txQuit = nil
		}
	}
	defer endTX()
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		r.mu.Lock()
		wc, wf, wg, wp, wa, key := r.center, r.carrier, r.gain, r.power, r.Antenna, r.key
		on := r.tx.Load()
		tapped := r.pressed && !key && !on // released before it was keyed
		if tapped {
			r.pressed = false
		}
		r.mu.Unlock()
		if tapped && r.Keyed != nil {
			r.Keyed(false)
		}
		if on && time.Since(keyedAt) > r.TXLimit {
			log.Printf("[sunsdr] Sendezeit von %v überschritten – zurück auf Empfang", r.TXLimit)
			r.mu.Lock()
			r.key = false
			r.mu.Unlock()
			key = false
		}
		if key || r.hot.Load() {
			wa = r.TXAntenna // back to the other one once it is known to receive
		}
		for n := 0; n < 3 && !on && wa != ant; n++ {
			if l.do(u32(opAntenna, uint32(wa))) {
				ant = wa
			}
		}
		d := driveByte(wp)
		switch {
		case key && !on:
			// Order as ExpertSDR does it: frequency, signal path, drive, transmit.
			if wa != ant || !l.tune(wf) || !l.do(config(true)) || !l.do(u32(opDrive, d)) {
				l.do(config(false))
				r.mu.Lock()
				r.key = false
				r.mu.Unlock()
				return errors.New("SunSDR hat den Sendebefehl nicht bestätigt")
			}
			drv, center = d, 0
			r.began = time.Now()
			r.onAir.Store(math.Float64bits(wf))
			r.own.Reset()
			r.meter.Store(nil) // before tx, else receive could mix in the last transmission
			r.most.Store(nil)
			r.tx.Store(true) // from here on the radio may be transmitting
			r.mod.start()
			r.pkts.Store(0)
			r.loud.Store(0)
			for len(r.beats) > 0 { // left from the last transmission
				<-r.beats
			}
			txQuit, txDone = make(chan struct{}), make(chan struct{})
			go func(q, done chan struct{}) { r.transmit(l, feed, q); close(done) }(txQuit, txDone)
			r.hot.Store(true)
			heard = time.Time{}
			ok := l.do(u32(opMOX, 1))
			keyedAt = time.Now()
			if !ok {
				endTX()
				r.unkey(l)
				return errors.New("SunSDR hat den Sendebefehl nicht bestätigt")
			}
			if r.Keyed != nil {
				r.Keyed(true)
			}
			if r.lively {
				heard = keyedAt
			}
			continue
		case !key && on:
			if !r.unkey(l) {
				endTX()
				return errors.New("SunSDR bestätigt das Ende der Sendung nicht – bitte am Gerät prüfen!")
			}
			endTX()
			r.sum(time.Since(keyedAt))
			r.lastK.Store(time.Now().UnixMilli())
			r.mu.Lock()
			r.pressed = r.key
			r.mu.Unlock()
			r.tx.Store(false)
			if r.Keyed != nil {
				r.Keyed(false)
			}
			continue
		case on:
			if d != drv && l.do(u32(opDrive, d)) {
				drv = d
			}
		default:
			if r.hot.Load() && time.Since(settled) > 3*time.Second {
				r.settle(l)
				settled = time.Now()
			}
			if wc != center && l.tune(wc) {
				center = wc
			}
			if db, a := front(wg); a != att && l.do(u32(opPreamp, a)) {
				att = a
				r.att.Store(int64(db))
			}
			switch idle := time.Now().UnixMilli() - r.lastK.Load(); {
			case idle > 8000:
				return errors.New("SunSDR liefert keine Daten mehr")
			case idle > 2500:
				center = 0 // tuning again restarts a stalled stream
			}
		}
		select {
		case <-stop:
			return nil
		case err := <-fail:
			return err
		case <-r.wake:
		case <-t.C:
			alive := l.do(command(opAlive, make([]byte, 4)))
			switch {
			case !r.tx.Load():
			case alive:
				heard, r.lively = time.Now(), true
			case !heard.IsZero() && time.Since(heard) > 2*time.Second: // only if it answers at all while transmitting
				return errors.New("SunSDR antwortet beim Senden nicht mehr – Sendung abgebrochen, bitte am Gerät prüfen!")
			}
		}
	}
}

// unkey repeats "receive" until the radio has confirmed it twice: the first
// answer may be a late one to the command that keyed it.
func (r *Radio) unkey(l *link) bool {
	n := 0
	for i := 0; i < 8 && n < 2; i++ {
		if l.do(u32(opMOX, 0)) {
			n++
		}
	}
	l.do(config(false))
	if n == 2 {
		r.hot.Store(false)
	}
	return n == 2
}

// Owed tells, once Run has ended, that the radio may still be transmitting for us.
func (r *Radio) Owed() bool { return r.hot.Load() }

// sum tells what went to the radio: its own reading shows whether it made any power.
func (r *Radio) sum(d time.Duration) {
	out := "keine Leistungsmessung vom Gerät"
	if m := r.most.Load(); m != nil {
		out = fmt.Sprintf("gemessen höchstens %.1f W, SWR höchstens %.2f", m.watts, m.swr)
		if m.swr == 0 {
			out = "Leistung unter der Messgrenze des Geräts" // its own watts stay 0 up to about 1 W
		}
	}
	r.mu.Lock()
	power, level, socket := r.power, r.drive, r.TXAntenna
	r.mu.Unlock()
	r.mod.mu.Lock()
	gaps, over := r.mod.gaps, r.mod.over
	r.mod.mu.Unlock()
	log.Printf("[sunsdr] Sendung %.1f s an Buchse %d: %d Pakete, Aussteuerung %d %%, Leistung %d %%, Drive %d %%, %s, Ton %d-mal ausgegangen, %d ms verworfen",
		d.Seconds(), socket, r.pkts.Load(), r.loud.Load()/10, power, level, out, gaps, over*1000/micRate)
	r.rec.save()
}

// settle ends a transmission of an earlier session. Until the radio confirms
// it, PTT is refused and it is tried again.
func (r *Radio) settle(l *link) {
	if r.unkey(l) {
		log.Print("[sunsdr] Gerät ist auf Empfang")
	} else {
		log.Print("[sunsdr] SunSDR bestätigt den Empfang nicht – bitte am Gerät prüfen, ob es noch sendet!")
	}
}

// receive takes the radio's packets and answers each with silence, without
// which the radio stops sending.
func (r *Radio) receive(l *link, feed func(i, q []float32), quit chan struct{}, fail chan error) {
	b := make([]byte, 2048)
	hush := make([]byte, pktSize)
	i, q := make([]float32, pktSamples), make([]float32, pktSamples)
	seq := uint16(0)
	hand := func(p []byte) {
		if p == nil { // a lost packet is replaced by silence to keep the time
			clear(i)
			clear(q)
			feed(i, q)
			return
		}
		p = p[pktHeader:]
		for x := range i {
			i[x], q[x] = i24(p[6*x:])/256, i24(p[6*x+3:])/256 // measured on a PRO: the other way round the spectrum is mirrored
		}
		feed(i, q)
	}
	var order reorder
	told, toldAt := 0, time.Now()
	for {
		l.data.SetReadDeadline(time.Now().Add(time.Second))
		n, from, err := l.data.ReadFromUDP(b)
		select {
		case <-quit:
			return
		default:
		}
		if err != nil {
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				time.Sleep(5 * time.Millisecond) // e.g. ICMP unreachable on Windows
			}
			continue
		}
		if !from.IP.Equal(l.dto.IP) || n < 22 || b[0] != magicPRO || b[1] != 0xFF {
			continue
		}
		if b[2] == 0 && b[3] == 0x1F { // supply voltage, current, temperature, output, SWR
			v, a := float64(binary.LittleEndian.Uint16(b[16:]))/10, max(0, float64(int16(binary.LittleEndian.Uint16(b[14:])))/100) // -0.01 A seen while receiving
			if r.tx.Load() {
				if m := parseMeter(b[:n], time.Now()); m != nil {
					m.watts *= math.Pow(10, r.PowerTrim/10)
					r.report(m)
				}
			}
			c := math.Float32frombits(binary.LittleEndian.Uint32(b[18:]))
			s := fmt.Sprintf("SunSDR2 PRO verbunden (%s), %.1f V, %.1f A, %.0f °C", l.dto.IP, v, a, c)
			r.mu.Lock()
			if r.online {
				r.state = s
			}
			r.mu.Unlock()
			continue
		}
		if n == pktSize && b[2] == iqTX && r.tx.Load() {
			select {
			case r.beats <- beat{binary.LittleEndian.Uint16(b[6:]), time.Now()}:
			default: // transmit makes up for it
			}
			continue
		}
		if n != pktSize || b[2] != iqRX || b[9] != 0 {
			continue
		}
		r.lastK.Store(time.Now().UnixMilli())
		r.seen.Store(true)
		if r.tx.Load() {
			order.drop()
			continue // the transmit loop keeps the time now
		}
		iqHeader(hush, iqRX, seq)
		seq++
		l.data.WriteToUDP(hush, l.dto)
		order.put(binary.LittleEndian.Uint16(b[6:]), b[:n], hand)
		if d := time.Since(toldAt); d > time.Minute {
			if l := order.lost - told; l > 0 {
				log.Printf("[sunsdr] %d Pakete in %.0f s verloren – Netzwerk prüfen (WLAN, VPN)", l, d.Seconds())
			}
			told, toldAt = order.lost, time.Now()
		}
	}
}

// beat is one of the empty packets the radio sends while transmitting.
type beat struct {
	seq uint16
	at  time.Time
}

// transmit answers every packet of the radio with one of samples that has the
// same number, as ExpertSDR does (recorded 2026-12-25): the radio sets the
// time. The receive chain gets silence meanwhile to keep its own.
func (r *Radio) transmit(l *link, feed func(i, q []float32), quit chan struct{}) {
	const period = 5120 * time.Microsecond
	const most = 64 // lost packets made up for, a third of a second
	var iq [pktSamples]complex64
	b := make([]byte, pktSize)
	zero := make([]float32, int(RXRate/TXRate)*pktSamples)
	var next time.Time // the packets' own even time, for the edges of CW
	var last uint16
	first := true
	for {
		var t beat
		select {
		case <-quit:
			return
		case t = <-r.beats:
		}
		n := int(int16(t.seq - last))
		switch {
		case first || n > most || n < -most: // a new count
			if first {
				r.mod.trim()
			}
			n, first = 1, false
		case n <= 0: // late or twice
			continue
		}
		last = t.seq
		for k := n - 1; k >= 0; k-- {
			// Packets held up come all at once later, so their time just goes on.
			// It must not run ahead of the key: then it steps back once.
			if d := time.Since(next); d > most*period {
				next = time.Now()
			} else if d < -20*time.Millisecond {
				next = time.Now().Add(-100 * time.Millisecond)
			}
			r.mod.packet(&iq, next)
			next = next.Add(period)
			r.rec.out(&iq)
			var pk float32
			for _, v := range iq {
				pk = max(pk, real(v)*real(v)+imag(v)*imag(v))
			}
			r.loud.Store(max(r.loud.Load(), int64(1000*math.Sqrt(float64(pk)))))
			iqHeader(b, iqTX, t.seq-uint16(k))
			for i, v := range iq {
				putI24(b[pktHeader+6*i:], imag(v))
				putI24(b[pktHeader+6*i+3:], real(v))
				iq[i] = complex(real(v), -imag(v)) // the radio's mixer turns the sidebands round
			}
			l.data.WriteToUDP(b, l.dto)
			r.rec.sent(time.Since(t.at))
			r.own.Write(iq[:])
			r.pkts.Add(1)
			feed(zero, zero)
		}
	}
}
