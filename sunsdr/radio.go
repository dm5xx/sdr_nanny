package sunsdr

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Radio is one SunSDR2 PRO: receiver, transmitter and its audio input.
type Radio struct {
	IP      string // "" or "auto": search the network
	Local   string // bind only this own address
	ExtRef  bool
	TX      bool // transmitting is allowed
	TXLimit time.Duration
	Ready   func()        // the radio is there
	Keyed   func(on bool) // it went to transmit or back

	mu      sync.Mutex
	state   string
	online  bool
	center  float64 // receive
	carrier float64 // transmit
	gain    int
	power   int // percent of full output
	key     bool
	sent    time.Time
	wake    chan struct{}

	att   atomic.Int64 // front end in effect, dB
	shift atomic.Int64 // leveller in effect
	tx    atomic.Bool
	lastK atomic.Int64 // when the last sample packet arrived, unix ms
	mod   *modulator
}

func New(ip string) *Radio {
	if strings.EqualFold(ip, "auto") {
		ip = ""
	}
	return &Radio{IP: ip, TXLimit: 3 * time.Minute, state: "nicht verbunden", center: 14.1e6, power: 20,
		wake: make(chan struct{}, 1), mod: newModulator()}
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

func (r *Radio) SetCenter(hz float64) { r.mu.Lock(); r.center = hz; r.mu.Unlock(); r.kick() }

// Window: usable to 125 kHz on either side, shown to 150 kHz, no blemish in the middle.
func (r *Radio) Window() (use, show, off, least float64) { return 125e3, 150e3, 0, 150e3 }

// The gain slider works the radio's attenuator and preamplifier. The step from
// the radio's 24 bits to our 16 is levelled separately, see leveller.
func (r *Radio) GainRange() (int, int) { return -20, 10 }
func (r *Radio) AutoMax() int          { return 0 }

// FullScaleDBm is the reference ArtemisSDR uses for the DX; not calibrated here.
func (r *Radio) FullScaleDBm() float64 { return 19 }
func (r *Radio) NetGain() float64 {
	return float64(r.att.Load()) + float64(r.shift.Load())*20*math.Log10(2)
}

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

// leveller fits the 24-bit samples into 16 bits in steps of 6 dB: down at once,
// up after three seconds of room to spare.
type leveller struct {
	shift int // 0..12: samples are multiplied by 2^shift/256
	quiet int
	top   float32
}

func (l *leveller) see(peak float32) {
	for l.shift > 0 && peak*float32(int(1)<<l.shift)/256 > 23000 {
		l.shift--
		l.quiet, l.top = 0, 0
	}
	l.top = max(l.top, peak)
	if l.quiet++; l.quiet < 3*312500/pktSamples {
		return
	}
	if l.shift < 12 && l.top*float32(int(1)<<l.shift)/256 < 8000 {
		l.shift++
	}
	l.quiet, l.top = 0, 0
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
	ok := !on || r.online && r.TX && r.carrier > 0
	if ok {
		r.key = on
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
func (r *Radio) Hints() []string               { return nil }

// drive is the radio's setting for a share of full output, which goes with its square.
func drive(percent int) uint32 { return uint32(math.Round(255 * math.Sqrt(float64(percent)/100))) }

// Write, Reset: the transmit audio.
func (r *Radio) Write(x []float32) { r.mod.write(x) }
func (r *Radio) Reset()            { r.mod.reset() }

// Delay is how long audio takes from Write to the antenna, about.
const Delay = 110 * time.Millisecond

// ---- the connection ----

// Run delivers real samples at Out until stop closes, and leaves the radio unkeyed.
func (r *Radio) Run(sink func([]int16), onState func(bool), stop <-chan struct{}) {
	for {
		err := r.session(sink, onState, stop)
		r.mu.Lock()
		was := r.tx.Swap(false)
		r.online, r.key = false, false
		r.mu.Unlock()
		if was && r.Keyed != nil {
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

// find searches for the radio and wakes it.
func (r *Radio) find(stop <-chan struct{}) (net.IP, error) {
	c, err := listen(r.Local, 0)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var to []net.IP
	if r.IP != "" {
		ip := net.ParseIP(r.IP).To4()
		if ip == nil {
			return nil, fmt.Errorf("sunsdr = %s ist keine IP-Adresse", r.IP)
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
			c.WriteToUDP(probe(magicPRO), &net.UDPAddr{IP: ip, Port: ctrlPort})
			c.WriteToUDP(probe(magicDX), &net.UDPAddr{IP: ip, Port: ctrlPort})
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
				return from.IP.To4(), nil
			}
			dx = dx || b[0] == magicDX
		}
		select {
		case <-stop:
			return nil, errors.New("beendet")
		default:
		}
	}
	if dx {
		return nil, errors.New("nur einen SunSDR2 DX gefunden; unterstützt wird der SunSDR2 PRO")
	}
	return nil, errors.New("SunSDR2 PRO nicht gefunden (eingeschaltet? im selben Netz? ExpertSDR geschlossen?)")
}

type link struct {
	ctrl, data *net.UDPConn
	to, dto    *net.UDPAddr
	odd        bool // an answer to another command has been reported
}

// do sends a command and waits for the radio to answer.
func (l *link) do(p []byte) bool { return l.ask(p, false) }

// confirm is do for keying: only an answer with the command's own code counts.
func (l *link) confirm(p []byte) bool { return l.ask(p, true) }

func (l *link) ask(p []byte, strict bool) bool {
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
		if !strict || b[2] == p[2] {
			return true
		}
		if !l.odd {
			l.odd = true
			log.Printf("[sunsdr] unerwartete Antwort auf Befehl %02x: % x", p[2], b[:min(n, 32)])
		}
	}
}

func (l *link) tune(hz float64) bool {
	a := l.do(freq(opFreq, hz))
	return l.do(freq(opCompanion, hz)) || a
}

func (r *Radio) session(sink func([]int16), onState func(bool), stop <-chan struct{}) error {
	ip, err := r.find(stop)
	if err != nil {
		return err
	}
	l := &link{to: &net.UDPAddr{IP: ip, Port: ctrlPort}, dto: &net.UDPAddr{IP: ip, Port: streamPort}}
	if l.ctrl, err = listen(r.Local, ctrlPort); err != nil {
		return fmt.Errorf("Port %d ist belegt – ExpertSDR oder ein anderes SunSDR-Programm schließen (%v)", ctrlPort, err)
	}
	defer l.ctrl.Close()
	if l.data, err = listen(r.Local, streamPort); err != nil {
		return fmt.Errorf("Port %d ist belegt – ExpertSDR oder ein anderes SunSDR-Programm schließen (%v)", streamPort, err)
	}
	defer l.data.Close()
	l.data.SetReadBuffer(4 << 20)
	miss := 0
	for _, p := range initSequence(r.ExtRef) {
		if !l.do(p) {
			if miss++; miss > 1 {
				return errors.New("SunSDR antwortet nicht auf die Einschaltfolge")
			}
		}
	}
	// Whatever happens: receive, then off.
	defer func() {
		if r.tx.Load() {
			r.unkey(l)
		}
		l.do(command(opOff, nil))
	}()

	fail := make(chan error, 1)
	quit := make(chan struct{})
	var wg sync.WaitGroup
	var smu sync.Mutex // the sink takes one writer at a time
	up := newUpsampler()
	feed := func(i, q []float32) { smu.Lock(); sink(up.run(i, q)); smu.Unlock() }
	r.lastK.Store(time.Now().UnixMilli())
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
	var keyedAt time.Time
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
		wc, wf, wg, wp, key := r.center, r.carrier, r.gain, r.power, r.key
		r.mu.Unlock()
		on := r.tx.Load()
		if on && time.Since(keyedAt) > r.TXLimit {
			log.Printf("[sunsdr] Sendezeit von %v überschritten – zurück auf Empfang", r.TXLimit)
			r.mu.Lock()
			r.key = false
			r.mu.Unlock()
			key = false
		}
		d := drive(wp)
		switch {
		case key && !on:
			// Order as ExpertSDR does it: frequency, signal path, drive, transmit.
			if !l.tune(wf) || !l.do(config(true)) || !l.do(u32(opDrive, d)) {
				l.do(config(false))
				r.mu.Lock()
				r.key = false
				r.mu.Unlock()
				return errors.New("SunSDR hat den Sendebefehl nicht bestätigt")
			}
			drv, center = d, 0
			r.tx.Store(true) // from here on the radio may be transmitting
			r.mod.start()
			txQuit, txDone = make(chan struct{}), make(chan struct{})
			go func(q, done chan struct{}) { r.transmit(l, feed, q); close(done) }(txQuit, txDone)
			ok := l.confirm(u32(opMOX, 1))
			keyedAt = time.Now()
			if !ok {
				endTX()
				r.unkey(l)
				return errors.New("SunSDR hat den Sendebefehl nicht bestätigt")
			}
			if r.Keyed != nil {
				r.Keyed(true)
			}
			continue
		case !key && on:
			if !r.unkey(l) {
				endTX()
				return errors.New("SunSDR bestätigt das Ende der Sendung nicht – bitte am Gerät prüfen!")
			}
			endTX()
			r.lastK.Store(time.Now().UnixMilli())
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
			l.do(command(opAlive, make([]byte, 4)))
		}
	}
}

// unkey repeats "receive" until the radio has confirmed it twice: the first
// answer may be a late one to the command that keyed it.
func (r *Radio) unkey(l *link) bool {
	n := 0
	for i := 0; i < 8 && n < 2; i++ {
		if l.confirm(u32(opMOX, 0)) {
			n++
		}
	}
	l.do(config(false))
	return n == 2
}

// receive takes the radio's packets and answers each with silence, without
// which the radio stops sending.
func (r *Radio) receive(l *link, feed func(i, q []float32), quit chan struct{}, fail chan error) {
	b := make([]byte, 2048)
	hush := make([]byte, pktSize)
	i, q := make([]float32, pktSamples), make([]float32, pktSamples)
	seq := uint16(0)
	var last uint16
	first := true
	lv := leveller{shift: 5}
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
		if b[2] == 0 && b[3] == 0x1F { // supply voltage, current, temperature
			v, a := float64(binary.LittleEndian.Uint16(b[16:]))/10, float64(binary.LittleEndian.Uint16(b[14:]))/100
			c := math.Float32frombits(binary.LittleEndian.Uint32(b[18:]))
			s := fmt.Sprintf("SunSDR2 PRO verbunden (%s), %.1f V, %.1f A, %.0f °C", l.dto.IP, v, a, c)
			r.mu.Lock()
			if r.online {
				r.state = s
			}
			r.mu.Unlock()
			continue
		}
		if n != pktSize || b[2] != iqRX || b[9] != 0 {
			continue
		}
		r.lastK.Store(time.Now().UnixMilli())
		if r.tx.Load() {
			continue // the transmit loop keeps the time now
		}
		iqHeader(hush, iqRX, seq)
		seq++
		l.data.WriteToUDP(hush, l.dto)
		// A few lost packets are replaced by silence to keep the time.
		s := binary.LittleEndian.Uint16(b[6:])
		if gap := s - last - 1; !first && gap > 0 && gap < 200 {
			clear(i)
			clear(q)
			for range gap {
				feed(i, q)
			}
		}
		last, first = s, false
		var pk float32
		for x := range i {
			p := b[pktHeader+6*x:]
			q[x], i[x] = i24(p), i24(p[3:])
			pk = max(pk, q[x], -q[x], i[x], -i[x])
		}
		lv.see(pk)
		r.shift.Store(int64(lv.shift))
		k := float32(int(1)<<lv.shift) / 256
		for x := range i {
			q[x] *= k
			i[x] *= k
		}
		feed(i, q)
	}
}

// transmit sends a packet of samples exactly every 5.12 ms. The radio sends
// nothing meanwhile, so the receive chain gets silence to keep its time.
func (r *Radio) transmit(l *link, feed func(i, q []float32), quit chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const period = 5120 * time.Microsecond
	var iq [pktSamples]complex64
	b := make([]byte, pktSize)
	zero := make([]float32, int(RXRate/TXRate)*pktSamples)
	next := time.Now()
	for seq := uint16(0); ; seq++ {
		r.mod.packet(&iq, next)
		iqHeader(b, iqTX, seq)
		for i, v := range iq {
			putI24(b[pktHeader+6*i:], imag(v))
			putI24(b[pktHeader+6*i+3:], real(v))
		}
		if d := time.Until(next); d > 1500*time.Microsecond {
			time.Sleep(d - 1200*time.Microsecond)
		}
		for time.Now().Before(next) { // timers are not exact enough for the last bit
			runtime.Gosched()
		}
		select {
		case <-quit:
			return
		default:
		}
		l.data.WriteToUDP(b, l.dto)
		feed(zero, zero)
		if next = next.Add(period); time.Since(next) > 50*time.Millisecond {
			next = time.Now()
		}
	}
}
