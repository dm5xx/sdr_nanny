package flex

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
)

// Bridge is an OpenWebRX server for the receiver in use: others hear and see the panadapter of AetherSDR, each with a
// frequency of his own in it. Our own receivers are in bridgeown.go. Here is the real FlexRadio that is passed on (Relay):
// the samples are the radio's DAX IQ, fetched over a connection of our own while somebody listens. It takes no slice and no
// panadapter, and it never sends anything that could transmit. See .claude/context/bridge-plan.md; the listeners' side is
// owrxserver.go.
type Bridge struct {
	Name  string // for the listeners, before that of the receiver
	Port  int    // TCP port, 0 = any
	Users int    // most listeners at a time

	s *Server

	// Only for spot.
	seen   map[*slice]any
	lead   *slice
	last   *Source   // shown last
	place  float64   // the middle, without a slice
	placed time.Time // when a listener chose it

	mu    sync.Mutex
	ask   *bandWish
	users map[*listener]bool
	view  bridgeView
	state string
	port  int
	wake  chan struct{} // a listener has come
	tx    atomic.Bool   // the radio transmits: nothing to hear
	held  struct {      // what we have bound; only for link
		pan string
		ch  int
	}
}

// bridgeView is what there is to receive.
type bridgeView struct {
	ok           bool
	why          string // if not; empty: it will be in a moment
	center, rate float64
	freq         float64 // the active slice, to start with
	mode         string
	name         string  // of the receiver
	dbm          bool    // levels are dBm, else below full scale
	dial         bool    // it hears freq only
	free         bool    // listeners may choose the band
	max          float64 // up to here
}

// BridgeInfo is what the window shows.
type BridgeInfo struct {
	Port      int // 0 = not open
	State     string
	Online    bool // listeners get something
	Listeners int
}

const (
	iqRate     = 192000
	iqFFT      = 4096
	iqLinger   = 5 * time.Second // the IQ stream stays for a listener who comes back at once
	iqRetry    = 5 * time.Second
	iqSettle   = 500 * time.Millisecond // until the radio has told about all panadapters
	iqSilence  = 2 * time.Second
	iqPatience = 2 * time.Second
	iqDead     = 12 * time.Second // the radio answers our ping every 3 s
	noAether   = "AetherSDR ist nicht mit SDR-Nanny verbunden"
)

func (b *Bridge) info() *BridgeInfo {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return &BridgeInfo{Port: b.port, State: b.state, Online: b.view.ok, Listeners: len(b.users)}
}

func (b *Bridge) listeners() (l []string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for x := range b.users {
		l = append(l, x.who+" (als OpenWebRX)")
	}
	return
}

func (b *Bridge) say(f string, a ...any) {
	m := fmt.Sprintf(f, a...)
	b.mu.Lock()
	news := m != b.state
	b.state = m
	b.mu.Unlock()
	if news {
		log.Printf("[openwebrx-port] %s", m)
	}
}

// nothing tells the listeners why there is nothing to hear.
func (b *Bridge) nothing(why string) {
	b.mu.Lock()
	b.view = bridgeView{why: why}
	b.mu.Unlock()
	b.say("%s", why)
}

func (b *Bridge) count() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.users) }

// Run serves until stop closes.
func (b *Bridge) Run(stop <-chan struct{}) {
	b.mu.Lock()
	b.users, b.wake, b.view.why = map[*listener]bool{}, make(chan struct{}, 1), noAether
	b.mu.Unlock()
	ln, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", b.s.cfg.IP, b.Port))
	if err != nil {
		b.say("TCP-Port %d ist belegt: %v", b.Port, err)
		<-stop
		return
	}
	b.mu.Lock()
	b.port = ln.Addr().(*net.TCPAddr).Port
	b.mu.Unlock()
	log.Printf("[openwebrx-port] der gerade benutzte Empfänger ist als OpenWebRX auf Port %d erreichbar", b.port)
	h := &http.Server{Handler: b.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	go h.Serve(ln)
	defer func() {
		h.Close()
		b.mu.Lock()
		defer b.mu.Unlock()
		b.port = 0
		for l := range b.users { // not the server's any more
			l.c.c.Close()
		}
	}()
	for {
		wait := 500 * time.Millisecond
		addr, handle := b.s.relay.client("")
		p, own := b.spot()
		own = own && (p.led || handle == "")
		switch {
		case !own && handle == "":
			b.nothing(noAether)
		case b.count() == 0:
			b.say("wartet auf Hörer")
			b.mu.Lock()
			b.view = bridgeView{}
			b.mu.Unlock()
		case own:
			b.play(p, stop)
			b.mu.Lock()
			b.view = bridgeView{}
			b.mu.Unlock()
			wait = ownTick
		default:
			err := b.link(addr, handle, stop)
			b.mu.Lock()
			b.view = bridgeView{}
			b.mu.Unlock()
			if err != nil {
				b.nothing(err.Error())
				wait = 3 * time.Second
			}
		}
		select {
		case <-stop:
			return
		case <-b.wake:
		case <-time.After(wait):
		}
	}
}

// client is a GUI client that came through the relay: the one with the given handle if it is still there, else the first.
func (r *Relay) client(handle string) (addr, h string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var first time.Time
	for x := range r.sessions {
		if !x.gui.Load() || x.ending.Load() {
			continue
		}
		x.mu.Lock()
		k := x.handle
		x.mu.Unlock()
		if k == "" {
			continue
		}
		if k == handle {
			return r.addr, k
		}
		if h == "" || x.at.Before(first) {
			h, first = k, x.at
		}
	}
	return r.addr, h
}

// iqPan and iqSlice are what the radio tells about those of all its clients.
type iqPan struct {
	handle  string
	center  float64 // Hz
	channel int     // DAX IQ channel, 0 = none
}

type iqSlice struct {
	handle, pan, mode string
	freq              float64
	active            bool
}

// iqLink is our connection to the radio. All but receive runs in one goroutine.
type iqLink struct {
	b      *Bridge
	c      net.Conn
	udp    *net.UDPConn
	host   net.IP
	handle string // of the AetherSDR we follow
	bindID string // its client_id
	bound1 bool   // "client bind" was tried

	seq     int
	waiting map[int]func(code, body string)
	pans    map[string]*iqPan
	slices  map[string]*iqSlice
	others  map[string]int // DAX IQ streams of other clients -> channel
	mine    string         // our own handle

	pan      string // the one shown
	ch       int    // channel of our stream, 0 = none
	borrowed bool   // it is AetherSDR's own: we listen, but neither bind nor set anything
	creating bool
	asking   bool      // for the binding
	set      string    // the pan we have bound
	gen      int       // counts streams, so that a late answer is recognised
	later    time.Time // for the next stream
	calm     time.Time // for binding the same channel again: should somebody undo it at once, no quarrel
	calmed   string    // that panadapter
	good     time.Time // when everything was as it should be for the last time
	trouble  string    // what the radio has refused
	refused  map[int]time.Time
	bigs     map[uint32]bool // big endian streams
	again    time.Time       // the last stream made because of silence

	stream atomic.Uint32 // 0 = none
	big    atomic.Bool   // big endian
	want   atomic.Int64  // rate asked for, 0 = take what comes
	since  atomic.Int64  // when that was, UnixNano
	last   atomic.Int64  // last packet, UnixNano
}

// link works for the listeners until they, AetherSDR or the radio are gone.
func (b *Bridge) link(addr, handle string, stop <-chan struct{}) error {
	d := net.Dialer{Timeout: relayDial}
	c, err := d.Dial("tcp4", addr)
	if err != nil {
		return fmt.Errorf("FlexRadio %s ist nicht erreichbar", addr)
	}
	defer c.Close()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: c.LocalAddr().(*net.TCPAddr).IP})
	if err != nil {
		return err
	}
	udp.SetReadBuffer(1 << 20)
	l := &iqLink{b: b, c: c, udp: udp, host: c.RemoteAddr().(*net.TCPAddr).IP, handle: handle, waiting: map[int]func(string, string){},
		pans: map[string]*iqPan{}, slices: map[string]*iqSlice{}, others: map[string]int{}, refused: map[int]time.Time{}, bigs: map[uint32]bool{}}
	lines, done, heard := make(chan string, 256), make(chan struct{}), make(chan struct{})
	defer close(done)
	go func() { // ends with the connection
		defer close(lines)
		r := bufio.NewScanner(c)
		r.Buffer(nil, 1<<20)
		for r.Scan() {
			select {
			case lines <- r.Text():
			case <-done:
				return
			}
		}
	}()
	go func() { defer close(heard); l.receive() }()
	defer func() { udp.Close(); <-heard; b.tx.Store(false) }()

	port := udp.LocalAddr().(*net.UDPAddr).Port
	l.send(fmt.Sprintf("client udpport %d", port), nil)
	udp.WriteToUDP([]byte{0}, &net.UDPAddr{IP: l.host, Port: discoveryPort}) // how older radios learn the port
	// The interlock comes with "radio".
	for _, s := range []string{"radio", "client", "tx", "pan", "slice", "daxiq"} {
		l.send("sub "+s+" all", nil)
	}
	start := time.Now()
	said, pinged, needed := start, start, start
	l.good = start
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			l.leave(lines)
			return nil
		case s, ok := <-lines:
			if !ok {
				return errors.New("Verbindung zum FlexRadio getrennt")
			}
			said = time.Now()
			l.line(s)
			continue
		case <-t.C:
		}
		now := time.Now()
		if b.count() > 0 {
			needed = now
		}
		p, own := b.spot()
		if _, h := b.s.relay.client(handle); h != handle || now.Sub(needed) > iqLinger || own && p.led {
			l.leave(lines)
			return nil
		}
		if now.Sub(said) > iqDead {
			return errors.New("das FlexRadio antwortet nicht")
		}
		if now.Sub(pinged) > 3*time.Second {
			pinged = now
			l.send("ping", nil)
		}
		if now.Sub(start) > iqSettle {
			l.steer(now)
		}
	}
}

// send is the only way anything goes to the radio: subscriptions, our stream and the IQ channel of a panadapter.
func (l *iqLink) send(cmd string, answer func(code, body string)) {
	l.seq++
	if answer != nil {
		l.waiting[l.seq] = answer
	}
	l.c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintf(l.c, "C%d|%s\n", l.seq, cmd); err != nil {
		l.c.Close() // ends link through lines
	}
}

func okay(code string) bool { return strings.Trim(code, "0") == "" }

func (l *iqLink) line(s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	head, body, _ := strings.Cut(s[1:], "|")
	switch s[0] {
	case 'H':
		l.mine = head
	case 'R':
		n, _ := strconv.Atoi(head)
		code, text, _ := strings.Cut(body, "|")
		if f := l.waiting[n]; f != nil {
			delete(l.waiting, n)
			f(code, text)
		}
	case 'S':
		l.status(body)
	}
}

func (l *iqLink) status(s string) {
	w := strings.Fields(s)
	if len(w) < 2 {
		return
	}
	kv := map[string]string{}
	for _, f := range w[1:] {
		if k, v, ok := strings.Cut(f, "="); ok {
			kv[k] = v
		}
	}
	gone := slices.Contains(w, "removed")
	mhz := func(k string, to *float64) {
		if v, err := strconv.ParseFloat(kv[k], 64); err == nil && v > 0 && v < 1e5 {
			*to = math.Round(v * 1e6)
		}
	}
	text := func(k string, to *string) {
		if v := kv[k]; v != "" {
			*to = v
		}
	}
	switch {
	case w[0] == "interlock":
		if v := kv["state"]; v != "" {
			l.b.tx.Store(v == "TRANSMITTING" || v == "PTT_REQUESTED" || v == "UNKEY_REQUESTED")
		}
	case w[0] == "client":
		if sameHandle(w[1], l.handle) {
			text("client_id", &l.bindID)
		}
	case w[0] == "display" && w[1] == "pan" && len(w) > 2:
		if gone {
			delete(l.pans, w[2])
			return
		}
		p := l.pans[w[2]]
		if p == nil {
			p = &iqPan{}
			l.pans[w[2]] = p
		}
		text("client_handle", &p.handle)
		mhz("center", &p.center)
		if v, err := strconv.Atoi(kv["daxiq_channel"]); err == nil {
			p.channel = v
		}
	case w[0] == "slice":
		if gone || kv["in_use"] == "0" {
			delete(l.slices, w[1])
			return
		}
		x := l.slices[w[1]]
		if x == nil {
			x = &iqSlice{}
			l.slices[w[1]] = x
		}
		text("client_handle", &x.handle)
		text("pan", &x.pan)
		text("mode", &x.mode)
		mhz("RF_frequency", &x.freq)
		if v := kv["active"]; v != "" {
			x.active = v == "1"
		}
	case w[0] == "stream":
		id := streamID(w[1])
		if v := kv["payload_endian"]; v != "" && id != 0 { // may come before the answer that tells which stream is ours
			l.bigs[id] = v == "big"
		}
		if gone {
			delete(l.bigs, id)
		}
		if id == l.stream.Load() && id != 0 {
			if gone { // not by us: make another one
				l.stream.Store(0)
				l.unbind()
				l.ch, l.borrowed = 0, false
				return
			}
			l.big.Store(l.bigs[id])
			return
		}
		if gone {
			delete(l.others, w[1])
		} else if v, err := strconv.Atoi(kv["daxiq_channel"]); err == nil && kv["type"] == "dax_iq" && !sameHandle(kv["client_handle"], l.mine) {
			l.others[w[1]] = v
		}
	}
}

func streamID(s string) uint32 {
	v, _ := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "0x"), 16, 32)
	return uint32(v)
}

// choose is the panadapter of the slice selected in AetherSDR, else the one shown so far, else any of it.
func (l *iqLink) choose() (pan string, active *iqSlice) {
	for _, x := range l.slices {
		if p := l.pans[x.pan]; x.active && p != nil && sameHandle(x.handle, l.handle) && sameHandle(p.handle, l.handle) {
			return x.pan, x
		}
	}
	if p := l.pans[l.pan]; p != nil && sameHandle(p.handle, l.handle) {
		return l.pan, nil
	}
	for k, p := range l.pans {
		if sameHandle(p.handle, l.handle) && (pan == "" || k < pan) {
			pan = k
		}
	}
	return
}

// steer brings our stream to the panadapter that is to be shown. A channel feeds one panadapter, and a panadapter has one
// channel: whoever binds takes it from the other. So a channel somebody uses is left alone. If AetherSDR itself has given the
// panadapter a channel, we listen on that one and change nothing.
func (l *iqLink) steer(now time.Time) {
	pan, active := l.choose()
	if pan == "" {
		l.pan = ""
		l.drop()
		l.b.nothing("In AetherSDR ist kein Panadapter offen")
		return
	}
	p := l.pans[pan]
	l.pan = pan
	if h := &l.b.held; h.pan != "" { // left over from a connection that broke
		if q := l.pans[h.pan]; q != nil && l.set == "" && l.ch == 0 && !l.creating && q.channel == h.ch && !l.streaming(h.ch) {
			l.send(fmt.Sprintf("display pan set %s daxiq_channel=0", h.pan), nil)
			q.channel = 0
		}
		if l.set == "" {
			h.pan = ""
		}
	}
	theirs := p.channel != 0 && !(l.set == pan && p.channel == l.ch && !l.borrowed)
	switch {
	case l.creating || l.asking || now.Before(l.later):
	case theirs:
		if l.ch != p.channel || !l.borrowed {
			l.drop()
			l.create(p.channel, true)
		}
	case l.ch == 0 || l.borrowed || l.used(l.ch, pan):
		l.drop()
		for c := 4; c > 0; c-- {
			if !l.used(c, "") && now.After(l.refused[c]) {
				l.create(c, false)
				break
			}
		}
		if l.creating {
			break
		}
		l.later = now.Add(iqRetry)
		l.trouble = cmp.Or(l.trouble, "Kein DAX-IQ-Kanal des FlexRadios ist frei")
	case p.channel != l.ch && (l.calmed != pan || now.After(l.calm)):
		l.bind(pan)
	}
	v := bridgeView{center: p.center, name: "FlexRadio"}
	if active != nil {
		v.freq, v.mode = active.freq, active.mode
	}
	fresh := now.Sub(time.Unix(0, l.last.Load())) < iqSilence
	l.b.mu.Lock()
	v.rate = l.b.view.rate
	v.ok = l.ch != 0 && p.channel == l.ch && p.center > 0 && v.rate > 0 && (fresh || l.b.view.ok && l.b.tx.Load())
	if v.ok {
		l.b.view = v
	}
	l.b.mu.Unlock()
	if v.ok {
		l.good, l.trouble = now, ""
		l.b.say("in Betrieb")
	} else if now.Sub(l.good) > iqPatience { // a change of the panadapter takes a moment: no error for that
		l.b.nothing(cmp.Or(l.trouble, "Das FlexRadio schickt gerade keine Daten"))
		if l.trouble == "" && !l.b.tx.Load() && now.Sub(l.again) > 2*iqRetry { // perhaps the stream is gone without a word
			l.again = now
			l.drop()
		}
	}
}

// used tells whether somebody else has the channel: on another panadapter than except, or as a stream.
func (l *iqLink) used(ch int, except string) bool {
	for k, p := range l.pans {
		if p.channel == ch && k != except && k != l.set {
			return true
		}
	}
	return l.streaming(ch)
}

func (l *iqLink) streaming(ch int) bool {
	for _, c := range l.others {
		if c == ch {
			return true
		}
	}
	return false
}

func (l *iqLink) create(ch int, borrowed bool) {
	l.gen++
	gen := l.gen
	l.creating, l.ch, l.borrowed = true, ch, borrowed
	l.send(fmt.Sprintf("stream create type=dax_iq daxiq_channel=%d", ch), func(code, body string) {
		id := streamID(body)
		if !okay(code) || id == 0 {
			l.creating, l.ch = false, 0
			l.refused[ch] = time.Now().Add(10 * iqRetry)
			if borrowed {
				l.later = time.Now().Add(iqRetry)
			}
			log.Printf("[openwebrx-port] DAX-IQ-Kanal %d: abgelehnt (%s %s)", ch, code, body)
			l.trouble = "Das FlexRadio gibt keinen DAX-IQ-Kanal her"
			return
		}
		delete(l.others, fmt.Sprintf("0x%08X", id))
		l.big.Store(l.bigs[id])
		l.last.Store(0)
		l.want.Store(0)
		if !borrowed {
			l.since.Store(time.Now().UnixNano())
			l.want.Store(iqRate)
			l.speed(gen, id, iqRate)
		}
		l.stream.Store(id)
		l.creating, l.calm = false, time.Time{}
	})
}

// speed asks for the rate, and for half of it if the radio cannot do that.
func (l *iqLink) speed(gen int, id uint32, rate int) {
	l.send(fmt.Sprintf("stream set 0x%08X daxiq_rate=%d", id, rate), func(code, _ string) {
		if okay(code) || gen != l.gen {
			return
		}
		if rate /= 2; rate >= 48000 {
			l.want.Store(int64(rate))
			l.speed(gen, id, rate)
		} else {
			l.want.Store(0)
		}
	})
}

func (l *iqLink) bind(pan string) {
	if l.set != "" && l.set != pan {
		l.unbind()
	}
	l.asking = true
	ch := l.ch
	l.send(fmt.Sprintf("display pan set %s daxiq_channel=%d", pan, ch), func(code, body string) {
		l.asking = false
		l.calm, l.calmed = time.Now().Add(iqRetry), pan
		if okay(code) && l.ch != ch { // the stream has gone meanwhile
			l.send(fmt.Sprintf("display pan set %s daxiq_channel=0", pan), nil)
			if p := l.pans[pan]; p != nil {
				p.channel = 0
			}
			return
		}
		if okay(code) {
			l.set = pan
			l.b.held.pan, l.b.held.ch = pan, ch
			if p := l.pans[pan]; p != nil {
				p.channel = ch
			}
			return
		}
		const no = "Das FlexRadio gibt die Daten des Panadapters nicht her"
		if l.trouble != no { // it is asked every few seconds
			log.Printf("[openwebrx-port] Panadapter %s: abgelehnt (%s %s)", pan, code, body)
		}
		l.trouble = no
		if !l.bound1 && l.bindID != "" { // perhaps it wants to know whose helper we are
			l.bound1, l.calm = true, time.Time{}
			l.send("client bind client_id="+l.bindID, nil)
		}
	})
}

// unbind frees the panadapter unless somebody has given it another channel meanwhile.
func (l *iqLink) unbind() {
	if p := l.pans[l.set]; p != nil && p.channel == l.ch && !l.borrowed {
		l.send(fmt.Sprintf("display pan set %s daxiq_channel=0", l.set), nil)
		p.channel = 0
		l.b.held.pan = ""
	}
	l.set = ""
}

func (l *iqLink) drop() {
	if l.creating || l.asking { // the answer comes first
		return
	}
	l.unbind()
	if id := l.stream.Swap(0); id != 0 {
		l.send(fmt.Sprintf("stream remove 0x%08X", id), nil)
	}
	l.ch, l.borrowed = 0, false
}

// leave gives everything back and waits a moment for the radio to have read it.
func (l *iqLink) leave(lines <-chan string) {
	late := time.After(time.Second)
	left := false
	for {
		if !l.creating && !l.asking && !left {
			l.drop()
			left = true
			l.send("ping", func(string, string) { late = nil })
		}
		if late == nil {
			return
		}
		select {
		case s, ok := <-lines:
			if !ok {
				return
			}
			l.line(s)
		case <-late:
			return
		}
	}
}

// receive hands the radio's samples to everybody. It never waits for a listener.
func (l *iqLink) receive() {
	b := l.b
	buf := make([]byte, 64<<10)
	x := make([]complex64, 0, 4096)
	spec := dsp.NewIQSpec(iqFFT)
	next, id := byte(0), uint32(0)
	rate, fed := 0, time.Now()
	heard, ahead := fed, 0                  // the last packet, and samples given in advance
	full := &tap{new(atomic.Uint64), &b.tx} // no calibration: dB below full scale
	hand := func(give func(u *listener, center float64)) []*listener {
		b.mu.Lock()
		if rate > 0 {
			b.view.rate = float64(rate)
		}
		center := b.view.center
		users := make([]*listener, 0, len(b.users))
		for u := range b.users {
			users = append(users, u)
		}
		b.mu.Unlock()
		for _, u := range users {
			give(u, center)
		}
		return users
	}
	for {
		l.udp.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		n, from, err := l.udp.ReadFromUDP(buf)
		if d := time.Since(fed); d > 60*time.Millisecond { // should the radio send no samples while it transmits: the own signal needs a clock
			if n := int(d * time.Duration(rate) / time.Second); b.tx.Load() && n > 0 && d < time.Second {
				hand(func(u *listener, center float64) { u.feed(full, nil, n, float64(rate), center, true) })
				ahead += n
			}
			fed = time.Now()
		}
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil { // e.g. an ICMP message on Windows
			time.Sleep(time.Millisecond)
			continue
		}
		p, ok := iqPacket(buf[:n])
		if !ok || !from.IP.Equal(l.host) || p.stream != l.stream.Load() {
			continue
		}
		now := time.Now()
		if w := l.want.Load(); w != 0 && int64(p.rate) != w && now.UnixNano()-l.since.Load() < int64(time.Second) {
			continue // the rate from before
		}
		l.last.Store(now.UnixNano())
		if p.stream != id {
			id, next = p.stream, p.seq
		}
		lost := int(p.seq-next) & 15
		if lost > 8 { // late, its place was filled
			continue
		}
		next = (p.seq + 1) & 15
		x = p.samples(x[:0], l.big.Load())
		tx := b.tx.Load()
		if !tx || p.rate != rate || now.Sub(heard) > 300*time.Millisecond { // nothing was late, there was nothing
			ahead = 0
		}
		rate, fed, heard = p.rate, now, now
		blocks := lost + 1
		for blocks > 0 && ahead >= len(x) && len(x) > 0 {
			blocks--
			ahead -= len(x)
		}
		users := hand(func(u *listener, center float64) {
			for range blocks - 1 { // silence keeps the time
				u.feed(full, nil, len(x), float64(p.rate), center, tx)
			}
			if blocks > 0 {
				u.feed(full, x, len(x), float64(p.rate), center, tx)
			}
		})
		spec.Write(x, p.rate/24, func(row []float32) {
			m := packSpectrum(row)
			for _, u := range users {
				u.look(m)
			}
		})
	}
}

// iqData is a DAX IQ packet.
type iqData struct {
	stream uint32
	seq    byte
	rate   int
	b      []byte
}

func iqPacket(b []byte) (p iqData, ok bool) {
	if len(b) < vitaHeader {
		return
	}
	h := binary.BigEndian.Uint32(b)
	size := int(h&0xFFFF) * 4
	if h>>28 != 1 || h&(1<<27) == 0 || size > len(b) || binary.BigEndian.Uint32(b[8:]) != 0x1C2D { // data with stream and class
		return
	}
	class := binary.BigEndian.Uint32(b[12:]) - 0x534C02E3
	if class > 3 {
		return
	}
	if h&(1<<26) != 0 { // trailer
		size -= 4
	}
	if size < vitaHeader {
		return
	}
	return iqData{stream: binary.BigEndian.Uint32(b[4:]), seq: byte(h >> 16 & 15), rate: 24000 << class, b: b[vitaHeader:size]}, true
}

// samples appends the packet's, full scale = 1.
func (p iqData) samples(x []complex64, big bool) []complex64 {
	val := func(b []byte) float32 {
		u := binary.LittleEndian.Uint32(b)
		if big {
			u = binary.BigEndian.Uint32(b)
		}
		v := math.Float32frombits(u) / 32768
		if !(v > -1e3 && v < 1e3) { // also not a number: it would stay in the filters for ever
			return 0
		}
		return v
	}
	for b := p.b; len(b) >= 8; b = b[8:] {
		x = append(x, complex(val(b), val(b[4:])))
	}
	return x
}
