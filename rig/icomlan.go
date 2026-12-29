package rig

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The network server built into some Icoms, as Icom's RS-BA1 uses it: three UDP streams
// for login, CI-V and audio. Icom does not publish it; the facts are in ~/knowledge
// proto/icom-rsba1-lan.md. Never tried on a radio.

const (
	lanPort   = 50001 // control; CI-V and audio are the next two
	lanRate   = 48000
	lanFrame  = lanRate / 50 // samples in 20 ms
	lanFirst  = 1364         // bytes in the first packet of a frame, the rest goes into a second one
	lanBuffer = 150          // ms the radio collects before it transmits audio
	lanFill   = 2 * lanFrame // what is collected here
	lanLimit  = lanRate / 4  // more than this and the oldest is dropped

	// LANDelay is about the time audio takes from Write to the transmitter.
	LANDelay = (40 + lanBuffer + 40) * time.Millisecond

	lanData  = 0 // also "still here", without contents
	lanAgain = 1
	lanHello = 3
	lanHere  = 4
	lanBye   = 5
	lanReady = 6
	lanPing  = 7

	lanDead = 5 * time.Second // a stream that says nothing for so long has ended; pings alone come twice a second
)

// The kinds of requests on the control stream.
const (
	lanLogin   = 0
	lanLogout  = 1
	lanFirstID = 2
	lanStreams = 3
	lanRelease = 4
	lanRenew   = 5
)

// lanItems are the menu items (command 1A 05) that matter over the network, see IcomModel.
type lanItems struct {
	modOff, modData int
	mod             byte // the network as modulation input; 0 = the radio has no network server
	timeOut         int
	af              int // what the network gets: 0 audio, 1 IF
	rxRate, txRate  int // highest sample rate allowed, 4 = 48 kHz
	txOn            int // audio from the network is accepted
	stereo          bool
}

// HasLAN tells whether the radio has a network server that we know.
func (m IcomModel) HasLAN() bool { return m.lan.mod != 0 }

// checkLAN is check for a radio in the network.
func (r *Icom) checkLAN(item func(int) int) (h []string) {
	m := r.Model.lan
	if item(m.af) == 1 {
		h = append(h, "Der Ausgang AF/IF zum LAN steht auf IF – für den Empfangston auf AF stellen")
	}
	if v := item(m.rxRate); v >= 0 && v != 4 {
		h = append(h, "Die höchste Abtastrate für den Empfangston im Netzwerk ist nicht 48 kHz – ohne das fehlt der Ton oder er ist gestört")
	}
	if !r.TX {
		return h
	}
	if v := item(m.modOff); v >= 0 && v != int(m.mod) {
		h = append(h, "Der MOD-Eingang für DATA OFF steht nicht auf LAN – ohne das kein PC-Mikrofon in SSB, AM und FM")
	}
	if v := item(m.modData); v >= 0 && v != int(m.mod) {
		h = append(h, "Der MOD-Eingang für DATA1 steht nicht auf LAN – ohne das keine Digimodes")
	}
	if item(m.txOn) == 0 {
		h = append(h, "Das Gerät nimmt aus dem Netzwerk kein Sende-Audio an – im Menü einschalten")
	}
	if v := item(m.txRate); v >= 0 && v != 4 {
		h = append(h, "Die höchste Abtastrate für das Sende-Audio aus dem Netzwerk ist nicht 48 kHz – ohne das kein sauberes Sende-Audio")
	}
	if item(m.timeOut) == 0 {
		h = append(h, "Der Time-Out Timer ist aus – bitte einschalten, er beendet das Senden, wenn das Netzwerk ausfällt oder der PC abstürzt")
	}
	return h
}

// IcomLAN is an Icom in the network. It is the CAT port and the sound card of the radio in one.
type IcomLAN struct {
	Addr           string // host, or host:port of the control stream
	User, Password string
	TX             bool // audio to the radio, too
	Stereo         bool // ask for both receivers and take the main one

	mu    sync.Mutex
	sink  func([]float32)
	q     []float32 // to be transmitted
	going bool
	fed   time.Time // the last Write
	state string
}

// Write queues transmit audio, 48 kHz in -1..1.
func (l *IcomLAN) Write(x []float32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.q, l.fed = append(l.q, x...), time.Now()
	if n := len(l.q) - lanLimit; n > 0 {
		l.q = l.q[:copy(l.q, l.q[n:])]
	}
}

func (l *IcomLAN) Reset()        { l.mu.Lock(); l.q, l.going = l.q[:0], false; l.mu.Unlock() }
func (l *IcomLAN) State() string { l.mu.Lock(); defer l.mu.Unlock(); return l.state }

// resting tells whether nothing is being transmitted.
func (l *IcomLAN) resting() bool { l.mu.Lock(); defer l.mu.Unlock(); return !l.going }

func (l *IcomLAN) say(s string) {
	l.mu.Lock()
	news := l.state != s
	l.state = s
	l.mu.Unlock()
	if news {
		log.Printf("[audio] %s", s)
	}
}

// Record hands the receive audio to sink until stop closes. The block is only valid during the call.
func (l *IcomLAN) Record(sink func([]float32), stop <-chan struct{}) {
	l.mu.Lock()
	l.sink = sink
	l.mu.Unlock()
	<-stop
	l.mu.Lock()
	l.sink = nil
	l.mu.Unlock()
}

// frame takes 20 ms of 16-bit audio from the queue; nil = nothing to send.
func (l *IcomLAN) frame() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	// While audio keeps coming, only whole frames: the radio's buffer covers what is late.
	if need := lanFill; time.Since(l.fed) < 60*time.Millisecond {
		if l.going {
			need = lanFrame
		}
		if len(l.q) < need {
			return nil
		}
	}
	if len(l.q) == 0 {
		l.going = false
		return nil
	}
	l.going = true
	b := make([]byte, 2*lanFrame)
	n := min(lanFrame, len(l.q))
	for i, v := range l.q[:n] {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(min(max(v, -1), 1)*32767)))
	}
	l.q = l.q[:copy(l.q, l.q[n:])]
	return b
}

// heard passes on one packet of receive audio.
func (l *IcomLAN) heard(b []byte) {
	step := 2
	if l.Stereo {
		step = 4 // left is the main receiver
	}
	x := make([]float32, len(b)/step)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(b[i*step:]))) / 32768
	}
	l.mu.Lock()
	sink := l.sink
	l.mu.Unlock()
	if sink != nil {
		sink(x)
	}
}

// lanCode hides user name and password the way the radio expects it: a table over character plus place.
func lanCode(s string) []byte {
	const table = "G]LBf #FNWE=gv`Ab9Y-h~|e}I)rsx!nZ^J>q,*T<:cOCu'y[5pHkVo42l0am{/Kd8+.P@?U37%w$&tj(SMi\"\\D16X;zQ_R"
	out := make([]byte, 16)
	for i := 0; i < len(s) && i < len(out); i++ {
		p := int(s[i]) + i
		if p > 126 {
			p = 32 + p%127
		}
		if p >= 32 && p-32 < len(table) {
			out[i] = table[p-32]
		}
	}
	return out
}

// sentLAN is a packet kept in case the radio asks for it again.
type sentLAN struct {
	seq  uint16
	b    []byte
	keys bool // switches the transmitter
	void bool // overtaken by a newer one that does
}

// lanStream is one of the three streams. Its loop is the only reader; anybody may send.
type lanStream struct {
	name string
	c    *net.UDPConn
	own  uint32
	idle bool // say something every 100 ms

	begun, up atomic.Bool
	take      func(b []byte)      // a data packet, in order; called by the loop
	tick      func(now time.Time) // called by the loop about every 10 ms once the stream is up
	fail      func(error)

	mu     sync.Mutex
	remote uint32
	seq    uint16
	kept   [256]sentLAN
	spoke  time.Time

	// Only the loop.
	knock, pinged time.Time
	heard         time.Time // the last valid packet
	pings         uint16
	started       bool
	last          uint16 // the last packet in order
	held          map[uint16][]byte
	gap           time.Time            // since when one is missing
	asked         map[uint16]time.Time // when it was asked for
	stray         uint16               // the last one that was far too old
	strays        int
}

func dialLAN(name, host string, port int) (*lanStream, error) {
	a, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	c, err := net.DialUDP("udp4", nil, a)
	if err != nil {
		return nil, err
	}
	c.SetReadBuffer(256 << 10)
	s := &lanStream{name: name, c: c, seq: 1, held: map[uint16][]byte{}, asked: map[uint16]time.Time{}}
	s.own = rand.Uint32()<<16 | uint32(s.port())
	return s, nil
}

func (s *lanStream) port() int { return s.c.LocalAddr().(*net.UDPAddr).Port }

// pack makes a packet of n bytes with the header filled in. The caller holds mu.
func (s *lanStream) pack(n, kind int, seq uint16) []byte {
	b := make([]byte, n)
	binary.LittleEndian.PutUint32(b, uint32(n))
	binary.LittleEndian.PutUint16(b[4:], uint16(kind))
	binary.LittleEndian.PutUint16(b[6:], seq)
	binary.BigEndian.PutUint32(b[8:], s.own)
	binary.BigEndian.PutUint32(b[12:], s.remote)
	return b
}

func (s *lanStream) plain(kind int, seq uint16, times int) {
	s.mu.Lock()
	b := s.pack(16, kind, seq)
	s.mu.Unlock()
	for range times {
		s.c.Write(b)
	}
}

// send numbers a packet, body following the header, and keeps it. An error of the socket is
// not the end: the packet counts as lost and the radio asks for it.
func (s *lanStream) send(body []byte, keys bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.pack(16+len(body), lanData, s.seq)
	copy(b[16:], body)
	if keys {
		for i := range s.kept {
			s.kept[i].void = s.kept[i].void || s.kept[i].keys
		}
	}
	s.kept[s.seq%256] = sentLAN{seq: s.seq, b: b, keys: keys}
	s.seq++
	s.spoke = time.Now()
	s.c.Write(b)
}

// again repeats a packet. A transmission that has been ended since must not begin once more.
func (s *lanStream) again(seq uint16) {
	s.mu.Lock()
	defer s.mu.Unlock() // while writing, too: a newer "receive" must not slip in between
	k := s.kept[seq%256]
	if k.b == nil || k.seq != seq || k.void {
		k.b = s.pack(16, lanData, seq)
	}
	s.c.Write(k.b)
}

func (s *lanStream) loop(stop <-chan struct{}) {
	b := make([]byte, 4096)
	for {
		select {
		case <-stop:
			return
		default:
		}
		s.c.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
		n, err := s.c.Read(b)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		var ne net.Error
		if err != nil && !(errors.As(err, &ne) && ne.Timeout()) {
			time.Sleep(10 * time.Millisecond) // nobody listens there: the radio may be starting
		}
		if err == nil && n >= 16 && int(binary.LittleEndian.Uint32(b)) == n || err == nil && n == 21 {
			s.packet(append([]byte(nil), b[:n]...))
		}
		s.house(time.Now())
	}
}

// house does what is due without anything having come in.
func (s *lanStream) house(now time.Time) {
	if !s.begun.Load() {
		return
	}
	if !s.up.Load() {
		if now.Sub(s.knock) >= time.Second {
			s.knock = now
			s.mu.Lock()
			known := s.remote != 0
			s.mu.Unlock()
			if known {
				s.plain(lanReady, 1, 2)
			} else {
				s.plain(lanHello, 0, 2)
			}
		}
		return
	}
	if now.Sub(s.heard) > lanDead {
		s.fail(fmt.Errorf("%s: seit %v keine Antwort über das Netzwerk", s.name, lanDead))
		return
	}
	s.mu.Lock()
	quiet := s.idle && now.Sub(s.spoke) >= 100*time.Millisecond
	s.mu.Unlock()
	if quiet {
		s.send(nil, false)
	}
	if now.Sub(s.pinged) >= 500*time.Millisecond {
		s.pinged = now
		s.mu.Lock()
		p := s.pack(21, lanPing, s.pings)
		s.mu.Unlock()
		binary.LittleEndian.PutUint32(p[17:], uint32(now.UnixMilli()))
		s.pings++
		s.c.Write(p)
	}
	s.expire(now)
	if s.tick != nil {
		s.tick(now)
	}
}

func (s *lanStream) packet(b []byte) {
	kind, seq := int(binary.LittleEndian.Uint16(b[4:])), binary.LittleEndian.Uint16(b[6:])
	from, to := binary.BigEndian.Uint32(b[8:]), binary.BigEndian.Uint32(b[12:])
	s.mu.Lock()
	remote := s.remote
	s.mu.Unlock()
	if to != s.own || remote != 0 && from != remote { // an earlier session's
		return
	}
	s.heard = time.Now()
	switch {
	case kind == lanPing && len(b) == 21:
		if b[16] == 0 {
			s.mu.Lock()
			p := s.pack(21, lanPing, seq)
			s.mu.Unlock()
			p[16] = 1
			copy(p[17:], b[17:])
			s.c.Write(p)
		}
	case kind == lanHere && remote == 0:
		s.mu.Lock()
		s.remote = from
		s.mu.Unlock()
		s.knock = time.Now()
		s.plain(lanReady, 1, 2)
	case kind == lanReady && remote != 0:
		s.up.Store(true)
	case kind == lanBye && s.up.Load():
		s.fail(errors.New("das Gerät hat die Verbindung beendet"))
	case kind == lanAgain && len(b) == 16:
		s.again(seq)
	case kind == lanAgain:
		n := 0
		for at := 16; at+4 <= len(b); at += 4 {
			first, last := binary.LittleEndian.Uint16(b[at:]), binary.LittleEndian.Uint16(b[at+2:])
			if first == 0 && last == 0 {
				continue
			}
			for q := first; n < 64; q++ {
				s.again(q)
				if n++; q == last {
					break
				}
			}
		}
	case kind == lanData && s.up.Load():
		s.order(seq, b, time.Now())
	}
}

// order puts the packets into their order and asks for missing ones.
func (s *lanStream) order(seq uint16, b []byte, now time.Time) {
	if !s.started {
		s.started, s.last = true, seq-1
	}
	if d := int16(seq - s.last); d <= 0 {
		// Twice, or too late. A radio that counts from the start again is followed.
		if d > -256 {
			return
		}
		if s.strays++; s.strays > 1 && seq != s.stray+1 {
			s.strays = 1
		}
		if s.stray = seq; s.strays < 3 {
			return
		}
		s.last = seq - 1
		clear(s.held)
		clear(s.asked)
	}
	s.strays = 0
	s.held[seq] = b
	s.drain()
	if len(s.held) == 0 {
		s.gap = time.Time{}
		return
	}
	if s.gap.IsZero() {
		s.gap = now
	}
	s.expire(now)
}

func (s *lanStream) drain() {
	for {
		b, ok := s.held[s.last+1]
		if !ok {
			return
		}
		s.last++
		delete(s.held, s.last)
		delete(s.asked, s.last)
		if len(b) > 16 && s.take != nil {
			s.take(b)
		}
	}
}

// expire asks for what is missing, and goes on without it when it does not come.
func (s *lanStream) expire(now time.Time) {
	if len(s.held) == 0 {
		return
	}
	if now.Sub(s.gap) > 200*time.Millisecond || len(s.held) > 64 {
		next := uint16(0xFFFF)
		for q := range s.held {
			next = min(next, q-s.last) // distance, the numbers wrap
		}
		s.last += next - 1
		clear(s.asked)
		s.drain()
		if s.gap = now; len(s.held) == 0 {
			s.gap = time.Time{}
		}
		return
	}
	n := 0
	for q := s.last + 1; n < 10; q, n = q+1, n+1 {
		if _, ok := s.held[q]; ok {
			break
		}
		if at, ok := s.asked[q]; !ok || now.Sub(at) > 70*time.Millisecond {
			s.asked[q] = now
			s.plain(lanAgain, q, 1)
		}
	}
}

// lanConn is one login at the radio; it satisfies civPort.
type lanConn struct {
	l                   *IcomLAN
	control, civ, audio *lanStream
	stop                chan struct{}
	wg                  sync.WaitGroup
	in                  chan []byte
	rest                []byte
	dead                chan struct{} // closed when the session has failed
	once                sync.Once
	err                 error
	opened              time.Time // the last request to open the CI-V stream
	opens               int
	count               uint16 // of the CI-V packets
	cmu                 sync.Mutex
	talks               atomic.Bool // the radio has answered over CI-V
	frames              int64       // audio since began
	began               time.Time
	sounds              uint16 // counts the audio packets
	inner               uint16
	id                  [6]byte
	radio               [16]byte
	name                [32]byte
	hasID, hasRadio     bool
	had                 atomic.Bool // the streams were asked for
	keyed               []byte      // the last command that made the radio transmit; guarded by cmu
	granted             atomic.Bool
	logged              atomic.Bool
	renewed, acked      time.Time
}

func (c *lanConn) fail(err error) {
	c.once.Do(func() { c.err = err; close(c.dead) })
}

// open logs in and waits until CI-V and audio are there, limit at most.
func (l *IcomLAN) open(stop <-chan struct{}, limit time.Duration) (civPort, error) {
	host, port := l.Addr, lanPort
	if h, p, err := net.SplitHostPort(l.Addr); err == nil {
		if port, err = strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("%s: kein Port", l.Addr)
		}
		host = h
	}
	c := &lanConn{l: l, stop: make(chan struct{}), dead: make(chan struct{}), in: make(chan []byte, 256)}
	for i, s := range []**lanStream{&c.control, &c.civ, &c.audio} {
		var err error
		if *s, err = dialLAN([]string{"Anmeldung", "CI-V", "Ton"}[i], host, port+i); err != nil {
			c.Close()
			return nil, err
		}
		(*s).fail = c.fail
	}
	c.control.idle, c.civ.idle = true, true
	c.control.take, c.control.tick = c.reply, c.tend
	c.civ.take, c.civ.tick = c.said, c.openCIV
	c.audio.take, c.audio.tick = c.sound, c.play
	c.control.begun.Store(true)
	for _, s := range []*lanStream{c.control, c.civ, c.audio} {
		c.wg.Go(func() { s.loop(c.stop) })
	}
	end := time.Now().Add(limit)
	for t := time.NewTicker(5 * time.Millisecond); ; <-t.C {
		select {
		case <-c.dead:
			t.Stop()
			c.Close()
			return nil, c.err
		case <-stop:
			t.Stop()
			c.Close()
			return nil, errors.New("beendet")
		default:
		}
		if c.civ.up.Load() && c.audio.up.Load() {
			t.Stop()
			l.say("Ton über das Netzwerk: " + strings.TrimRight(string(c.name[:]), "\x00 "))
			return c, nil
		}
		if time.Now().After(end) {
			t.Stop()
			err := c.missing(host, port)
			c.Close()
			return nil, err
		}
	}
}

// missing says how far the connection came.
func (c *lanConn) missing(host string, port int) error {
	switch {
	case !c.control.up.Load():
		return fmt.Errorf("%s antwortet nicht auf UDP-Port %d (Gerät an? Network Control auf ON und das Gerät danach neu gestartet? IP-Adresse?)", host, port)
	case !c.granted.Load():
		return fmt.Errorf("%s gibt CI-V und Ton nicht frei (am IC-7800 müssen die Abtastraten für Empfang und Modulation auf 48 kHz stehen; oder ein anderes Programm ist verbunden)", host)
	}
	s, n := c.civ, 1
	if s.up.Load() {
		s, n = c.audio, 2
	}
	return fmt.Errorf("%s antwortet nicht auf UDP-Port %d (%s)", host, port+n, s.name)
}

// ask sends a request on the control stream; more is filled in from byte 0x20 of the packet on.
func (c *lanConn) ask(size int, kind byte, more func(b []byte)) {
	b := make([]byte, size-16)
	binary.BigEndian.PutUint32(b, uint32(size-16))
	b[4], b[5] = 1, kind
	c.cmu.Lock()
	binary.BigEndian.PutUint16(b[6:], c.inner)
	c.inner++
	copy(b[10:], c.id[:])
	c.cmu.Unlock()
	if more != nil {
		more(b)
	}
	c.control.send(b, false)
}

// tend runs on the control stream: login at first, later the renewal of its token.
func (c *lanConn) tend(now time.Time) {
	if !c.logged.Load() {
		c.logged.Store(true)
		c.ask(0x80, lanLogin, func(b []byte) {
			binary.LittleEndian.PutUint16(b[10:], uint16(rand.IntN(65535)+1))
			copy(b[0x30:], lanCode(c.l.User))
			copy(b[0x40:], lanCode(c.l.Password))
			copy(b[0x50:], "sdr-nanny")
		})
		return
	}
	if !c.acked.IsZero() && now.Sub(c.acked) >= 30*time.Second && now.Sub(c.renewed) >= 3*time.Second {
		c.renewed = now
		c.ask(0x40, lanRenew, nil)
	}
}

// reply takes what the radio says on the control stream.
func (c *lanConn) reply(b []byte) {
	if len(b) < 0x34 {
		return
	}
	status := binary.BigEndian.Uint32(b[0x30:])
	switch {
	case len(b) == 0x60 || b[0x14] == 2 && b[0x15] == lanLogin:
		switch {
		case status == 0xFFFFFFFE:
			c.fail(errors.New("Benutzername oder Kennwort vom Gerät abgelehnt"))
		case status == 0xFFFFFFFD:
			c.fail(errors.New("das Gerät ist schon mit einem anderen Programm verbunden"))
		case status != 0:
			c.fail(fmt.Errorf("Anmeldung vom Gerät abgelehnt (%08X)", status))
		case len(b) == 0x60 && c.acked.IsZero() && c.renewed.IsZero():
			c.setID(b)
			c.ask(0x40, lanFirstID, nil)
			c.renewed = time.Now()
			c.ask(0x40, lanRenew, nil)
		}
	case len(b) == 0x40 && b[0x14] == 2 && b[0x15] == lanRenew:
		if status != 0 && c.hasID {
			c.fail(fmt.Errorf("das Gerät verlängert die Anmeldung nicht (%08X)", status))
			return
		}
		if status != 0 { // the first time it may hand out another one
			c.setID(b)
		}
		c.hasID, c.acked = true, time.Now()
		c.request()
	case len(b) == 0xA8:
		copy(c.radio[:], b[0x42:])
		copy(c.name[:], b[0x52:0x72])
		c.hasRadio = true
		c.request()
	case len(b) == 0x50 && !c.granted.Load() && status>>8 == 0xFFFFFF:
		if status == 0xFFFFFFFD {
			c.fail(errors.New("das Gerät ist schon mit einem anderen Programm verbunden"))
			return
		}
		c.fail(fmt.Errorf("das Gerät lehnt die Verbindung ab (%08X) – Benutzer und Kennwort prüfen, am IC-7800 auch die Abtastraten (48 kHz)", status))
	case len(b) == 0x50 && status == 0 && b[0x40] == 1:
		c.fail(errors.New("das Gerät hat die Verbindung getrennt"))
	case len(b) == 0x90 && c.had.Load() && !c.granted.Load() && b[0x60] == 1:
		c.setID(b)
		c.granted.Store(true)
		c.civ.begun.Store(true)
		c.audio.begun.Store(true)
	}
}

func (c *lanConn) setID(b []byte) { c.cmu.Lock(); copy(c.id[:], b[0x1A:]); c.cmu.Unlock() }

// request asks for the CI-V and the audio stream as soon as everything for it is known.
func (c *lanConn) request() {
	if c.had.Load() || !c.hasID || !c.hasRadio {
		return
	}
	c.had.Store(true)
	c.ask(0x90, lanStreams, func(b []byte) {
		copy(b[0x10:], c.radio[:])
		copy(b[0x30:], c.name[:])
		copy(b[0x50:], lanCode(c.l.User))
		b[0x60], b[0x62] = 1, 4 // receive, 16 bit
		if c.l.Stereo {
			b[0x62] = 16
		}
		if c.l.TX {
			b[0x61], b[0x63] = 1, 4
		}
		for at, v := range map[int]int{0x64: lanRate, 0x68: lanRate, 0x6C: c.civ.port(), 0x70: c.audio.port(), 0x74: lanBuffer} {
			binary.BigEndian.PutUint32(b[at:], uint32(v))
		}
		b[0x78] = 1
	})
}

// openCIV asks for the CI-V data until something comes.
func (c *lanConn) openCIV(now time.Time) {
	if c.talks.Load() || c.opens >= 40 || now.Sub(c.opened) < 250*time.Millisecond {
		return
	}
	c.opened = now
	c.opens++
	c.gate(5)
}

func (c *lanConn) gate(v byte) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	c.civ.send([]byte{0xC0, 1, 0, byte(c.count >> 8), byte(c.count), v}, false)
	c.count++
}

// said takes a CI-V packet.
func (c *lanConn) said(b []byte) {
	if len(b) < 22 || b[16] != 0xC1 || int(binary.LittleEndian.Uint16(b[17:])) != len(b)-21 {
		return
	}
	d := b[21:]
	for x := d; !c.talks.Load(); { // several frames may come at once
		i := bytes.Index(x, []byte{0xFE, 0xFE, civMe})
		if i < 0 || len(x) < i+6 {
			break
		}
		if x = x[i+3:]; x[1] != 0x27 { // the scope may go on from an earlier session
			c.talks.Store(true)
		}
	}
	select {
	case c.in <- d:
	default: // nobody reads; civBus copes with gaps
	}
}

func (c *lanConn) sound(b []byte) {
	if len(b) > 24 && int(binary.BigEndian.Uint16(b[22:])) == len(b)-24 {
		c.l.heard(b[24:])
	}
}

// play sends the transmit audio in step with the clock.
func (c *lanConn) play(now time.Time) {
	if !c.l.TX {
		return
	}
	for range 3 {
		if !c.began.IsZero() && now.Sub(c.began) < time.Duration(c.frames)*20*time.Millisecond {
			return
		}
		f := c.l.frame()
		if f == nil {
			if c.l.resting() {
				c.began = time.Time{}
			}
			return
		}
		if c.began.IsZero() || now.Sub(c.began) > time.Duration(c.frames+10)*20*time.Millisecond { // begin, or after a stall
			c.began, c.frames = now, 0
		}
		c.frames++
		for _, p := range [][]byte{f[:lanFirst], f[lanFirst:]} {
			h := make([]byte, 8, 8+len(p))
			h[0] = 0x80
			binary.BigEndian.PutUint16(h[2:], c.sounds)
			binary.BigEndian.PutUint16(h[6:], uint16(len(p)))
			c.sounds++
			c.audio.send(append(h, p...), false)
		}
	}
}

// Read waits for CI-V data like a serial port, 100 ms at most.
func (c *lanConn) Read(b []byte) (int, error) {
	if len(c.rest) == 0 {
		t := time.NewTimer(100 * time.Millisecond)
		defer t.Stop()
		select {
		case c.rest = <-c.in:
		case <-c.dead:
			return 0, c.err
		case <-t.C:
			return 0, nil
		}
	}
	n := copy(b, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// Write sends one CI-V command.
func (c *lanConn) Write(b []byte) (int, error) {
	select {
	case <-c.dead:
		return 0, c.err
	default:
	}
	keys := len(b) > 7 && b[4] == 0x1C && b[5] <= 1 // PTT and tuner, set and not asked
	c.cmu.Lock()
	if keys && b[6] != 0 {
		c.keyed = append([]byte(nil), b...)
	}
	c.cmu.Unlock()
	c.command(b, keys)
	return len(b), nil
}

func (c *lanConn) command(b []byte, keys bool) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	h := []byte{0xC1, byte(len(b)), byte(len(b) >> 8), byte(c.count >> 8), byte(c.count)}
	c.count++
	c.civ.send(append(h, b...), keys)
}

// receive is for a session that ended by itself: Write no longer works then, but the CI-V stream
// may well do. Nobody waits for the answer, so it is said more than once.
func (c *lanConn) receive() {
	select {
	case <-c.dead:
	default:
		return
	}
	c.cmu.Lock()
	on := c.keyed
	c.cmu.Unlock()
	for n := 0; on != nil && n < 3; n++ {
		if on[5] == 1 { // the antenna tuner
			c.command(append(append([]byte(nil), on[:5]...), 1, 0, 0xFD), true)
		}
		c.command(append(append([]byte(nil), on[:5]...), 0, 0, 0xFD), true)
		time.Sleep(10 * time.Millisecond)
	}
}

type noLine struct{}

func (noLine) Set(bool) error { return errors.New("über das Netzwerk gibt es keine CW-Tastleitung") }
func (noLine) Close() error   { return nil }

func (c *lanConn) Line(bool) keyLine { return noLine{} }

// Close logs out; otherwise the radio would count as in use for a while.
func (c *lanConn) Close() error {
	if c.talks.Store(true); c.civ != nil && c.civ.up.Load() { // no more requests to open
		c.receive()
		c.gate(0)
	}
	for _, s := range []*lanStream{c.civ, c.audio} {
		if s != nil && s.up.Load() {
			s.plain(lanBye, 0, 2)
		}
	}
	if c.control != nil && c.control.up.Load() {
		if c.had.Load() {
			c.ask(0x40, lanRelease, func(b []byte) { copy(b[0x10:], c.radio[:]) })
			time.Sleep(30 * time.Millisecond) // the loop still repeats what gets lost
		}
		c.ask(0x40, lanLogout, nil)
		time.Sleep(50 * time.Millisecond)
		c.control.plain(lanBye, 0, 2)
	}
	if c.granted.Load() {
		c.l.say("Ton über das Netzwerk: getrennt")
	}
	close(c.stop)
	c.wg.Wait()
	for _, s := range []*lanStream{c.control, c.civ, c.audio} {
		if s != nil {
			s.c.Close()
		}
	}
	return nil
}
