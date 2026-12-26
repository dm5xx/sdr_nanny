package flex

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"maps"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Relay offers a real FlexRadio as a second radio beside our own: AetherSDR talks to the FlexRadio through this program.
// It rebuilds nothing. Every line and every packet passes unchanged, also what nobody here knows, except where an address
// has to be another one: the port of the streams and the connections for files. See .claude/context/flex-proxy-plan.md.
type Relay struct {
	Radio  string  // address of the FlexRadio, with or without port, or "auto"
	Port   int     // TCP port here
	Record string  // folder for a recording, empty = none
	Bridge *Bridge // the same radio for others, as an OpenWebRX; may be nil

	s        *Server
	mu       sync.Mutex
	addr     string // host:port of the radio, once known
	facts    radioFacts
	up       bool
	state    string
	sessions map[*relaySession]bool
	look     chan struct{} // have the radio looked at now
	ctx      context.Context
	open     chan struct{} // closed when the server has its UDP ports
	closed   bool
	ln       net.Listener
	wg       sync.WaitGroup
	owed     atomic.Bool
}

// radioFacts is what the radio tells about itself.
type radioFacts struct {
	model, version, name, call, serial, slices string
	single                                     bool // multiFLEX is off
	stations                                   map[string]station
}

// station is a GUI client of the radio, whether it came through here or not.
type station struct{ program, name, ip string }

// learn takes what matters for the announcement from a status line.
func (f *radioFacts) learn(l string) {
	_, body, _ := strings.Cut(l, "|")
	w := strings.Fields(body)
	if len(w) < 2 || w[0] != "radio" && w[0] != "client" {
		return
	}
	m := map[string]string{}
	for _, p := range w[1:] {
		if k, v, ok := strings.Cut(p, "="); ok {
			m[k] = v
		}
	}
	if w[0] == "radio" {
		if v := m["mf_enable"]; v != "" {
			f.single = v == "0"
		}
		return
	}
	if !strings.HasPrefix(w[1], "0x") || len(w) < 3 {
		return
	}
	if w[2] == "disconnected" {
		delete(f.stations, w[1])
	} else if m["client_id"] != "" || f.stations[w[1]] != (station{}) {
		o := f.stations[w[1]]
		f.stations[w[1]] = station{cmp.Or(m["program"], o.program), cmp.Or(m["station"], o.name), cmp.Or(m["ip"], o.ip)}
	}
}

func (r *Relay) learn(l string) {
	if _, b, _ := strings.Cut(l, "|"); !strings.HasPrefix(b, "radio ") && !strings.HasPrefix(b, "client ") {
		return
	}
	r.mu.Lock()
	r.facts.learn(l)
	r.mu.Unlock()
}

// RelayInfo is what the window shows.
type RelayInfo struct {
	Name, State string
	Entry       string // its name in AetherSDR
	Online      bool
	Clients     int
	Bridge      *BridgeInfo `json:",omitempty"`
}

const (
	radioPort     = 4992
	relayDial     = 4 * time.Second
	relayStall    = 10 * time.Second // a side that takes nothing for so long is dead
	relayTransfer = 30 * time.Second // for a file connection to come about
	relaySilence  = 4 * time.Second  // of a client that transmits
	relayIdle     = 5 * time.Minute  // of a file connection
	relayUnkey    = 999999           // sequence number of the first command of our own
	filePort      = 42607            // what clients take when the radio names none, or refuses the one it named
)

// AddRelay attaches the FlexRadio before Run.
func (s *Server) AddRelay(r *Relay) {
	r.s, r.sessions, r.state, r.open = s, map[*relaySession]bool{}, "sucht …", make(chan struct{})
	r.look = make(chan struct{}, 1)
	s.relay = r
}

func (r *Relay) say(up bool, f string, a ...any) {
	m := fmt.Sprintf(f, a...)
	r.mu.Lock()
	news := m != r.state
	r.state, r.up = m, up
	r.mu.Unlock()
	if news {
		log.Printf("[flexradio] %s", m)
	}
}

func (r *Relay) online() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.up }

func (r *Relay) info() *RelayInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &RelayInfo{Name: cmp.Or(r.facts.name, "FlexRadio"), Entry: r.facts.entry(), State: r.state, Online: r.up, Clients: len(r.sessions), Bridge: r.Bridge.info()}
}

func (r *Relay) clients() (l []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for x := range r.sessions {
		l = append(l, x.peer.String()+" (am FlexRadio)")
	}
	return append(l, r.Bridge.listeners()...)
}

// Owed tells after Run whether a client was transmitting and the radio has not confirmed the end.
func (r *Relay) Owed() bool { return r.owed.Load() }

// Run offers the radio until stop closes. It returns when all connections are closed.
func (r *Relay) Run(stop <-chan struct{}) {
	defer r.wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.ctx = ctx
	select {
	case <-r.open:
	case <-stop:
		return
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", r.s.cfg.IP, r.Port))
	if err != nil {
		r.say(false, "TCP-Port %d ist belegt: %v", r.Port, err)
		<-stop
		return
	}
	r.ln = ln
	go func() {
		<-stop
		cancel()
		ln.Close()
		r.mu.Lock()
		r.closed = true
		var l []*relaySession
		for x := range r.sessions {
			l = append(l, x)
		}
		r.mu.Unlock()
		for _, x := range l {
			go x.close("Programmende")
		}
	}()
	r.wg.Add(1)
	go func() { defer r.wg.Done(); r.watch(stop) }()
	go r.s.announce(r.discovery, r.online, stop)
	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		r.wg.Add(1)
		go func() { defer r.wg.Done(); r.serve(c.(*net.TCPConn)) }()
	}
}

// watch looks after the radio while nobody is connected; a connection tells by itself.
func (r *Relay) watch(stop <-chan struct{}) {
	for {
		r.mu.Lock()
		busy := len(r.sessions) > 0
		r.mu.Unlock()
		wait := 30 * time.Second // each look is a short connection, which the radio tells its other clients
		if !busy {
			f, addr, err := r.find(stop)
			if err != nil {
				r.say(false, "%v", err)
				wait = 5 * time.Second
			} else {
				r.mu.Lock()
				r.facts, r.addr = f, addr
				r.mu.Unlock()
				r.say(true, "%s „%s“, Firmware %s", f.model, f.name, f.version)
			}
		}
		select {
		case <-stop:
			return
		case <-r.look:
		case <-time.After(wait):
		}
	}
}

func (r *Relay) find(stop <-chan struct{}) (radioFacts, string, error) {
	addr := r.Radio
	if strings.EqualFold(addr, "auto") {
		r.mu.Lock()
		addr = r.addr
		up := r.up
		r.mu.Unlock()
		if addr == "" || !up {
			var err error
			if addr, err = discover(stop); err != nil {
				return radioFacts{}, "", err
			}
		}
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, strconv.Itoa(radioPort))
	}
	f, err := ask(r.ctx, addr)
	return f, addr, err
}

// ours are the serial numbers this program announces: another copy of it is not a FlexRadio.
func ours(serial string) bool {
	return strings.HasPrefix(serial, "0888-") || strings.HasPrefix(serial, "0889-")
}

// discover waits for the announcement of a radio. The socket is only open while there is none: on this very PC it could
// otherwise take announcements away from AetherSDR.
func discover(stop <-chan struct{}) (string, error) {
	lc := net.ListenConfig{Control: reuse}
	c, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", discoveryPort))
	if err != nil {
		return "", fmt.Errorf("Suche nicht möglich, bitte die IP-Adresse eintragen: %w", err)
	}
	defer c.Close()
	b := make([]byte, 2048)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		select {
		case <-stop:
			return "", errors.New("beendet")
		default:
		}
		c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, from, err := c.ReadFrom(b)
		if err != nil {
			continue
		}
		if a := announced(b[:n], from.(*net.UDPAddr).IP); a != "" {
			return a, nil
		}
	}
	return "", errors.New("kein FlexRadio gefunden (eingeschaltet? Sonst die IP-Adresse eintragen)")
}

// announced is the address in a radio's announcement, empty for anything else.
func announced(b []byte, from net.IP) string {
	i := bytes.Index(b, []byte("serial="))
	if i < 0 {
		return ""
	}
	if j := bytes.Index(b, []byte("model=")); j >= 0 {
		i = min(i, j)
	}
	m := map[string]string{}
	for _, f := range strings.Fields(strings.Trim(string(b[min(i, max(0, len(b)-1)):]), "\x00")) {
		if k, v, ok := strings.Cut(f, "="); ok {
			m[k] = strings.Trim(v, "\x00")
		}
	}
	if m["serial"] == "" || ours(m["serial"]) || !strings.HasPrefix(m["model"], "FLEX") && !strings.HasPrefix(m["model"], "AU-") {
		return ""
	}
	return net.JoinHostPort(cmp.Or(m["ip"], from.String()), cmp.Or(m["port"], strconv.Itoa(radioPort)))
}

// ask gets the facts over a connection of its own.
func ask(ctx context.Context, addr string) (f radioFacts, err error) {
	d := net.Dialer{Timeout: relayDial}
	c, err := d.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return f, fmt.Errorf("FlexRadio %s ist nicht erreichbar", addr)
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	c.SetDeadline(time.Now().Add(relayDial))
	fmt.Fprint(c, "C1|info\nC2|version\nC3|sub radio all\nC4|sub client all\n")
	f.stations = map[string]station{}
	b := bufio.NewScanner(c)
	b.Buffer(nil, 1<<20)
	b.Split(anyLine)
	for got := 0; b.Scan(); {
		switch l := strings.TrimSpace(b.Text()); {
		case strings.HasPrefix(l, "R1|0|"):
			m := quoted(l[5:])
			f.model, f.name, f.call, f.serial, f.slices = m["model"], m["name"], m["callsign"], m["chassis_serial"], m["num_slice"]
			f.version = cmp.Or(f.version, m["software_ver"])
			got++
		case strings.HasPrefix(l, "R2|0|"):
			for _, p := range strings.Split(l[5:], "#") {
				if v, ok := strings.CutPrefix(p, "SmartSDR-MB="); ok {
					f.version = v
				}
			}
			got++
		case strings.HasPrefix(l, "R3|"), strings.HasPrefix(l, "R4|"):
			got++
		case strings.HasPrefix(l, "S"):
			f.learn(l)
		}
		if got == 4 {
			if f.model == "" || f.version == "" {
				break
			}
			if ours(f.serial) {
				return f, fmt.Errorf("%s ist SDR-Nanny selbst, kein FlexRadio", addr)
			}
			return f, nil
		}
	}
	return f, fmt.Errorf("%s antwortet nicht wie ein FlexRadio", addr)
}

// quoted reads key=value,key="quoted, value".
func quoted(s string) map[string]string {
	m := map[string]string{}
	for s != "" {
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		v := ""
		if strings.HasPrefix(rest, `"`) {
			v, rest, _ = strings.Cut(rest[1:], `"`)
			rest = strings.TrimPrefix(rest, ",")
		} else {
			v, rest, _ = strings.Cut(rest, ",")
		}
		m[strings.TrimSpace(k)], s = v, rest
	}
	return m
}

// anyLine splits at carriage return and line feed and keeps the terminator: both end a command.
func anyLine(b []byte, eof bool) (int, []byte, error) {
	if i := bytes.IndexAny(b, "\r\n"); i >= 0 {
		return i + 1, b[:i+1], nil
	}
	if eof && len(b) > 0 {
		return len(b), b, nil
	}
	return 0, nil, nil
}

// discovery is the announcement: the real radio's model and firmware, so that AetherSDR shows all it has, but a serial
// number of its own, because AetherSDR may see the real one as well.
func (r *Relay) discovery(ip string) string {
	r.mu.Lock()
	f, used := r.facts, max(len(r.sessions), len(r.facts.stations))
	var h, p, st, ips []string
	for _, k := range slices.Sorted(maps.Keys(f.stations)) {
		s := f.stations[k]
		clean := func(v string) string { return strings.ReplaceAll(v, ",", "_") }
		h, p, st, ips = append(h, k), append(p, clean(s.program)), append(st, clean(s.name)), append(ips, s.ip)
	}
	r.mu.Unlock()
	list := func(l []string) string { return strings.Join(l, ",") }
	multi := 1
	if f.single {
		multi = 0
	}
	id := fnv.New32a()
	id.Write([]byte(f.serial + ip))
	n, _ := strconv.Atoi(f.slices)
	n = max(n, 1)
	name := f.entry()
	digits := strings.Map(func(c rune) rune {
		if c < '0' || c > '9' {
			return -1
		}
		return c
	}, f.model)
	return fmt.Sprintf("name=%s nickname=%s model=%s serial=0889-%04d-%s-%04d version=%s ip=%s port=%d status=Available "+
		"callsign=%s mf_enable=%d max_slices=%d available_slices=%d max_panadapters=%d available_panadapters=%d max_licensed_version=4 "+
		"gui_client_handles=%s gui_client_programs=%s gui_client_stations=%s gui_client_ips=%s",
		name, name, f.model, id.Sum32()>>16%10000, cmp.Or(digits, "0000"), id.Sum32()&0xFFFF%10000, f.version, ip, r.Port,
		clean1(f.call), multi, n, max(n-used, 0), n, max(n-used, 0), list(h), list(p), list(st), list(ips))
}

// entry is the name it has in AetherSDR. The real one may be there, too.
func (f radioFacts) entry() string { return cmp.Or(clean1(f.name), "FlexRadio") + "_via_SDR-Nanny" }

func clean1(s string) string { return strings.Join(strings.Fields(s), "_") }

// relaySession is one client and its connection to the radio.
type relaySession struct {
	r     *Relay
	at    time.Time // of the connection
	c, to *net.TCPConn
	udp   *net.UDPConn                // the radio sends here, and gets the client's datagrams from here
	peer  net.IP                      // of the client
	host  net.IP                      // of the radio
	play  atomic.Pointer[net.UDPAddr] // where the client wants its streams
	rec   *recorder                   // may be nil
	once  sync.Once
	mu    sync.Mutex
	files map[string]string // sequence number -> file command under way
	// the interlock, to unkey when the client is gone
	handle string
	tx     string // handle of who transmits
	keyed  bool
	asked  bool // the client has ever keyed
	// the end
	gate   sync.Mutex // for writing to the radio
	air    sync.Mutex // the same for datagrams, never held for long
	on     relayAir
	ending atomic.Bool // the client's words no longer count
	heard  atomic.Bool // the radio has answered our own last command
	lost   atomic.Bool // the radio has closed the connection
	pings  atomic.Bool
	gui    atomic.Bool  // like AetherSDR, not a helper
	last   atomic.Int64 // when the client last said something
}

func (r *Relay) serve(c *net.TCPConn) {
	r.mu.Lock()
	addr, up := r.addr, r.up
	r.mu.Unlock()
	if !up {
		c.Close()
		return
	}
	d := net.Dialer{Timeout: relayDial}
	t, err := d.DialContext(r.ctx, "tcp4", addr)
	if err != nil {
		c.Close()
		r.mu.Lock()
		busy := len(r.sessions) > 0
		r.mu.Unlock()
		r.say(busy, "FlexRadio %s ist nicht erreichbar", addr)
		return
	}
	x := &relaySession{r: r, at: time.Now(), c: c, to: t.(*net.TCPConn), files: map[string]string{},
		peer: c.RemoteAddr().(*net.TCPAddr).IP, host: t.RemoteAddr().(*net.TCPAddr).IP}
	if x.udp, err = net.ListenUDP("udp4", &net.UDPAddr{IP: t.LocalAddr().(*net.TCPAddr).IP}); err != nil {
		log.Printf("[flexradio] %v", err)
		c.Close()
		t.Close()
		return
	}
	x.udp.SetReadBuffer(4 << 20)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		c.Close()
		t.Close()
		x.udp.Close()
		return
	}
	r.sessions[x] = true
	r.mu.Unlock()
	if r.Record != "" {
		x.rec = record(r.Record)
	}
	log.Printf("[flexradio] %s verbunden", x.peer)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); x.pump(x.c, x.to, '>', x.fromClient); x.close("Client getrennt") }()
	go func() {
		defer wg.Done()
		x.pump(x.to, x.c, '<', x.fromRadio)
		x.lost.Store(true)
		x.close("FlexRadio getrennt")
	}()
	go func() { defer wg.Done(); x.streams() }()
	done := make(chan struct{})
	go x.guard(done)
	wg.Wait()
	close(done)
	r.s.air.stop(x)
	r.mu.Lock()
	delete(r.sessions, x)
	r.mu.Unlock()
	select {
	case r.look <- struct{}{}: // who is connected has changed
	default:
	}
	x.rec.close()
}

// unkey is all the relay ever sends by itself: every way to transmit, off.
var unkey = []string{"xmit 0", "transmit tune 0", "cwx clear", "cw key immediate 0", "cw ptt 0", "dvk playback_stop"}

// close ends both sides: a radio whose client is gone must not wait for it. If that client was transmitting, the radio is
// told to stop, and nothing the client sends comes after that.
func (x *relaySession) close(why string) {
	x.once.Do(func() {
		x.air.Lock()
		x.ending.Store(true)
		x.air.Unlock()
		x.c.SetWriteDeadline(time.Now()) // a client that takes nothing must not hold up the radio's answer
		x.to.SetWriteDeadline(time.Now().Add(time.Second))
		x.gate.Lock()
		defer x.gate.Unlock()
		if on, asked := x.transmitting(); on || asked {
			x.to.SetWriteDeadline(time.Now().Add(time.Second))
			for i, c := range unkey {
				fmt.Fprintf(x.to, "C%d|%s\n", relayUnkey+i, c)
			}
			for end := time.Now().Add(time.Second); !x.lost.Load() && (on || !x.heard.Load()) && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
				on, _ = x.transmitting()
			}
			if on || !x.lost.Load() && !x.heard.Load() {
				x.r.owed.Store(true) // until the radio says otherwise to another client
				log.Printf("[flexradio] ACHTUNG: %s hat gesendet, und das FlexRadio bestätigt das Ende nicht. Bitte am Gerät nachsehen.", x.peer)
			}
		}
		x.c.Close()
		x.to.Close()
		x.udp.Close()
		log.Printf("[flexradio] %s: %s", x.peer, why)
	})
}

// transmitting tells whether the radio transmits for this client, and whether the client has asked for it at any time, unless
// another station transmits now.
func (x *relaySession) transmitting() (on, asked bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	mine := sameHandle(x.tx, x.handle)
	return x.keyed && mine, x.asked && (!x.keyed || mine)
}

// guard ends a transmission whose client has fallen silent: a computer that lost its power or its network says no goodbye.
// AetherSDR sends a ping every second.
func (x *relaySession) guard(done <-chan struct{}) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		if on, _ := x.transmitting(); on && x.pings.Load() && time.Since(time.Unix(0, x.last.Load())) > relaySilence {
			x.close("Client beim Senden verstummt")
		}
	}
}

func sameHandle(a, b string) bool {
	h := func(s string) uint64 {
		v, _ := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, 64)
		return v
	}
	return h(a) != 0 && h(a) == h(b)
}

// pass writes unless the session is ending.
func (x *relaySession) pass(to *net.TCPConn, dir byte, b []byte) bool {
	if dir == '>' {
		x.last.Store(time.Now().UnixNano())
		x.gate.Lock()
		defer x.gate.Unlock()
	}
	to.SetWriteDeadline(time.Now().Add(relayStall)) // before the look at ending: close sets a shorter one after it
	if x.ending.Load() {
		return false
	}
	_, err := to.Write(b)
	return err == nil
}

// pump passes lines on as they come; change may replace one.
func (x *relaySession) pump(from, to *net.TCPConn, dir byte, change func([]byte) []byte) {
	b := bufio.NewReaderSize(from, 64<<10)
	var line []byte
	gone := false
	for {
		// Everything that has arrived goes out in one piece: a radio's first answer is some hundred lines.
		var out []byte
		for {
			c, err := b.ReadByte()
			if err != nil {
				if len(out) > 0 && !gone { // the start of a line would spoil what close sends
					x.pass(to, dir, out)
				}
				return
			}
			if line = append(line, c); c == '\n' || c == '\r' {
				if len(line) > 1 {
					x.rec.line(dir, line)
				}
				out = append(out, change(line)...)
				line = line[:0]
			}
			if b.Buffered() == 0 || len(out) > 256<<10 {
				break
			}
		}
		if len(line) > 4<<20 { // not lines at all
			return
		}
		if len(out) > 0 && !gone {
			if !x.pass(to, dir, out) {
				if dir == '>' {
					return
				}
				gone = true // but go on listening: the radio still has to confirm that it receives
				go x.close("Client getrennt")
			}
		}
	}
}

var (
	udpPortCmd = regexp.MustCompile(`^(CD?\d+\|\s*client\s+udpport\s+)(\d+)(\s*)$`)
	fileCmd    = regexp.MustCompile(`^CD?(\d+)\|\s*((?:file|dvk)\s+(?:upload|download)\b.*?)\s*$`)
	fileReply  = regexp.MustCompile(`^(R(\d+)\|0*\|)([^|\r\n]*)(.*)$`)
	keying     = regexp.MustCompile(`^CD?\d+\|\s*(?:xmit 1|transmit tune (?:1|on)|atu start|dvk playback_start|cwx (?:macro )?send|cw (?:key|ptt)\b.* 1\b)`)
	byHand     = regexp.MustCompile(`^CD?\d+\|\s*(xmit|transmit tune)\s+(0|1|on|off)\b`)
	somePort   = regexp.MustCompile(`\d{4,5}`)
)

func (x *relaySession) fromClient(l []byte) []byte {
	if _, b, ok := bytes.Cut(l, []byte("|cw")); ok {
		x.airCommand("cw" + strings.TrimRight(string(b), "\r\n"))
	} else if bytes.Contains(l, []byte("|stream create")) && bytes.Contains(l, []byte("netcw")) { // counts from 1 again
		x.on.mu.Lock()
		x.on.clock = cwClock{}
		x.on.mu.Unlock()
	} else if m := byHand.FindSubmatch(l); m != nil {
		x.airHand(string(m[1]), string(m[2]))
	}
	if m := udpPortCmd.FindSubmatch(l); m != nil {
		p, err := strconv.Atoi(string(m[2]))
		if err != nil || p < 1 || p > 65535 {
			return l
		}
		x.play.Store(&net.UDPAddr{IP: x.peer, Port: p})
		x.udp.WriteToUDP([]byte{0}, &net.UDPAddr{IP: x.host, Port: discoveryPort}) // how older radios learn the port
		return fmt.Appendf(nil, "%s%d%s", m[1], x.udp.LocalAddr().(*net.UDPAddr).Port, m[3])
	}
	if keying.Match(l) {
		x.mu.Lock()
		x.asked = true
		x.mu.Unlock()
	}
	if bytes.Contains(l, []byte("|client gui")) {
		x.gui.Store(true)
	}
	if bytes.Contains(l, []byte("|ping")) {
		x.pings.Store(true)
	}
	if m := fileCmd.FindSubmatch(l); m != nil {
		x.mu.Lock()
		x.files[string(m[1])] = string(m[2])
		x.mu.Unlock()
	}
	return l
}

func (x *relaySession) fromRadio(l []byte) []byte {
	switch l[0] {
	case 'H':
		x.mu.Lock()
		x.handle = strings.TrimSpace(string(l[1:]))
		x.mu.Unlock()
	case 'S':
		x.r.learn(string(l))
		if _, b, ok := bytes.Cut(l, []byte("|interlock ")); ok {
			x.mu.Lock()
			for _, f := range strings.Fields(string(b)) {
				if v, ok := strings.CutPrefix(f, "tx_client_handle="); ok {
					x.tx = v
				} else if v, ok := strings.CutPrefix(f, "state="); ok {
					x.keyed = v == "TRANSMITTING" || v == "PTT_REQUESTED" || v == "UNKEY_REQUESTED"
					if !x.keyed {
						x.r.owed.Store(false)
					}
				}
			}
			x.mu.Unlock()
		}
		if _, b, ok := bytes.Cut(l, []byte("|")); ok {
			x.airStatus(string(b))
		}
	case 'R':
		if bytes.HasPrefix(l, fmt.Appendf(nil, "R%d|", relayUnkey+len(unkey)-1)) {
			x.heard.Store(true)
		}
		x.mu.Lock()
		waiting := len(x.files) > 0
		x.mu.Unlock()
		if !waiting {
			return l
		}
		seq, _, _ := strings.Cut(string(l[1:]), "|")
		x.mu.Lock()
		cmd, ok := x.files[seq]
		delete(x.files, seq)
		x.mu.Unlock()
		m := fileReply.FindSubmatch(bytes.TrimRight(l, "\r\n"))
		if !ok || m == nil {
			return l
		}
		port, _ := strconv.Atoi(somePort.FindString(string(m[3])))
		if strings.Contains(cmd, "download") {
			if port == 0 && strings.HasPrefix(cmd, "file") { // without one, no dvk download takes place
				port = filePort
			}
			if port > 0 {
				x.download(port)
			}
			return l
		}
		if port == 0 { // what clients take when the radio names none
			port = filePort
			if k := strings.Fields(cmd); len(k) > 3 && (k[3] == "update" || strings.HasPrefix(k[3], "db_")) {
				port = 4995
			}
		}
		if here := x.upload(port); here > 0 {
			body := fmt.Sprint(here)
			if somePort.Match(m[3]) {
				body = strings.Replace(string(m[3]), somePort.FindString(string(m[3])), body, 1)
			}
			return fmt.Appendf(nil, "%s%s%s%s", m[1], body, m[4], l[len(bytes.TrimRight(l, "\r\n")):])
		}
	}
	return l
}

func localIP(c *net.TCPConn) net.IP { return c.LocalAddr().(*net.TCPAddr).IP }

// upload opens a port for the client and passes what comes on to the radio's; 0 if that fails.
func (x *relaySession) upload(port int) int {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: localIP(x.c)})
	if err != nil {
		log.Printf("[flexradio] Datei: %v", err)
		return 0
	}
	go x.file(ln, x.peer, localIP(x.to), x.host, port, filePort)
	return ln.Addr().(*net.TCPAddr).Port
}

// download: the radio connects to the client, which it takes to be here.
func (x *relaySession) download(port int) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: localIP(x.to), Port: port})
	if err != nil {
		log.Printf("[flexradio] Datei: %v", err)
		return
	}
	go x.file(ln, x.host, localIP(x.c), x.peer, port)
}

// file joins one connection from from with a new one to the first of the ports that accepts, and lasts as long as they do.
func (x *relaySession) file(ln *net.TCPListener, from, via, to net.IP, ports ...int) {
	defer ln.Close()
	ln.SetDeadline(time.Now().Add(relayTransfer))
	var a *net.TCPConn
	for a == nil {
		c, err := ln.AcceptTCP()
		if err != nil {
			log.Print("[flexradio] Datei: keine Verbindung")
			return
		}
		if c.RemoteAddr().(*net.TCPAddr).IP.Equal(from) {
			a = c
		} else {
			c.Close()
		}
	}
	ln.Close()
	defer a.Close()
	d := net.Dialer{Timeout: relayDial, LocalAddr: &net.TCPAddr{IP: via}}
	var b net.Conn
	var err error
	for i, end := 0, time.Now().Add(relayDial); ; i++ { // the other side may still be opening its port
		if b, err = d.Dial("tcp4", net.JoinHostPort(to.String(), strconv.Itoa(ports[i%len(ports)]))); err == nil || time.Now().After(end) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		log.Printf("[flexradio] Datei: %v", err)
		return
	}
	defer b.Close()
	for _, c := range []net.Conn{a, b} {
		c.SetDeadline(time.Now().Add(relayIdle))
	}
	done := make(chan int64, 2)
	join := func(to, from *net.TCPConn) {
		n := int64(0)
		for p := make([]byte, 64<<10); ; {
			k, err := from.Read(p)
			for _, c := range []*net.TCPConn{from, to} { // either direction keeps both alive
				c.SetDeadline(time.Now().Add(relayIdle))
			}
			if k > 0 {
				if _, werr := to.Write(p[:k]); werr != nil {
					break
				}
				n += int64(k)
			}
			if err != nil {
				break
			}
		}
		to.CloseWrite()
		done <- n
	}
	go join(b.(*net.TCPConn), a)
	go join(a, b.(*net.TCPConn))
	log.Printf("[flexradio] Datei übertragen, %d Byte", <-done+<-done)
}

// streams passes the radio's packets on.
func (x *relaySession) streams() {
	b := make([]byte, 64<<10)
	for {
		n, from, err := x.udp.ReadFromUDP(b)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil { // e.g. an ICMP message on Windows
			time.Sleep(time.Millisecond)
			continue
		}
		if to := x.play.Load(); to != nil && from.IP.Equal(x.host) {
			x.rec.packet('<', from.Port, b[:n])
			x.r.s.udp.WriteToUDP(b[:n], to)
		}
	}
}

// datagram takes what a client sent to one of our stream ports; false if it is none of the relay's.
func (r *Relay) datagram(port int, from *net.UDPAddr, b []byte) bool {
	if r == nil {
		return false
	}
	var x *relaySession
	r.mu.Lock()
	for k := range r.sessions {
		if p := k.play.Load(); p != nil && p.Port == from.Port && p.IP.Equal(from.IP) {
			x = k
			x.rec.packet('>', port, b) // under the lock: once out of the list, the recorder is closed
		}
	}
	r.mu.Unlock()
	if x == nil {
		return false
	}
	x.air.Lock()
	if !x.ending.Load() {
		x.udp.WriteToUDP(b, &net.UDPAddr{IP: x.host, Port: port})
	}
	x.air.Unlock()
	x.airPacket(b)
	return true
}
