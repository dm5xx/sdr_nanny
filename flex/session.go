package flex

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"log"
	"math"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
)

// Result codes as FlexRadios report them.
const (
	errNoSlice  = 0x50000003 // no resource left
	errNotFound = 0x50000016 // no such object
	errBadValue = 0x50000014
	errReadOnly = 0x50000063 // transmitter not available
)

// session is one connected client with its own panadapters and slices.
type session struct {
	s       *Server
	conn    *net.TCPConn
	peer    net.IP
	handle  uint32
	seen    time.Time // last command, guarded by Server.mu
	program string
	station string
	pitch   float64
	mic     string // selected microphone: PC or MIC
	tunePwr int    // percent, for TUNE
	txDax   bool   // transmit audio comes from the DAX stream, not the microphone
	daxTx   int    // DAX transmit stream: 0 none, 1 deselected, 2 selected
	out     chan string
	dest    atomic.Pointer[net.UDPAddr]
	quit    chan struct{}

	// guarded by Server.audioMu
	rxStream uint32
	rxSeq    uint8
	dax      map[int]*daxStream
	clock    float64
	mix      []*slice
}

type daxStream struct {
	id  uint32
	seq uint8
	v   vita
}

// slice is one receiver. Guarded by Server.mu, the fifo by Server.audioMu.
type slice struct {
	id     int
	sess   *session
	pan    *pan
	p      dsp.RxParams
	rx     *dsp.Receiver
	active bool
	src    *Source // its receive antenna
	want   string  // the receiver the operator chose, which may be away
	tx     bool    // the transceiver follows this slice
	trx    *TRX    // its transmit antenna
	level  float64
	apan   float64
	mute   bool
	dax    int
	rit    bool
	ritHz  float64
	xit    bool // the transmitter is xitHz beside the slice
	xitHz  float64
	name   string                // A, B, ... fixed at creation, as on a real radio
	filt   map[string][2]float64 // remembered per mode
	extra  map[string]string     // settings we only echo

	fifo   []float32
	ready  bool
	gl, gr float32 // mixer gains, set together with level/apan/mute
}

func (l *slice) letter() string { return l.name }

// freeLetter is the first letter none of the session's slices uses.
func (x *session) freeLetter() string {
	for c := 'A'; ; c++ {
		used := false
		for _, o := range x.s.slices {
			used = used || o.sess == x && o.name == string(c)
		}
		if !used {
			return string(c)
		}
	}
}

func (x *session) send(line string) {
	select {
	case x.out <- line:
	default: // the client has stopped reading
		x.conn.Close()
	}
}

func (x *session) status(f string, a ...any) {
	x.send(fmt.Sprintf("S%08X|%s\n", x.handle, fmt.Sprintf(f, a...)))
}

func (s *Server) serve(c *net.TCPConn) {
	c.SetNoDelay(true)
	c.SetKeepAlive(true)
	c.SetKeepAlivePeriod(10 * time.Second)
	x := &session{s: s, conn: c, peer: c.RemoteAddr().(*net.TCPAddr).IP.To4(), pitch: 600, tunePwr: 10,
		out: make(chan string, 4096), quit: make(chan struct{}), dax: map[int]*daxStream{}}
	if x.mic = "MIC"; s.hasMic() {
		x.mic = "PC"
	}
	s.mu.Lock()
	s.nextH++
	x.handle = s.nextH
	s.sessions[x] = true
	s.mu.Unlock()
	log.Printf("[flex] %s verbunden", x.peer)
	go func() {
		for {
			select {
			case l := <-x.out:
				c.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := c.Write([]byte(l)); err != nil {
					c.Close()
					return
				}
			case <-x.quit:
				return
			}
		}
	}()
	go x.meterLoop()
	x.send("V" + apiVersion + "\n")
	x.send(fmt.Sprintf("H%08X\n", x.handle))

	r := bufio.NewReaderSize(c, 64<<10)
	for {
		// The client pings every second; a minute of silence means it is gone.
		c.SetReadDeadline(time.Now().Add(time.Minute))
		line, err := r.ReadSlice('\n')
		if err != nil {
			break
		}
		l := strings.TrimSpace(string(line))
		if len(l) < 2 || (l[0] != 'C' && l[0] != 'c') {
			continue
		}
		seq, cmd, ok := strings.Cut(l[1:], "|")
		if !ok {
			continue
		}
		seq = strings.TrimPrefix(strings.TrimPrefix(seq, "D"), "d") // debug flag
		x.command(seq, strings.TrimSpace(cmd))
	}
	c.Close()
	close(x.quit)
	s.mu.Lock()
	if s.txBy == x || len(s.sessions) <= 1 {
		s.unkey() // nobody is left to end the transmission
	}
	for _, l := range s.slices {
		if l.sess == x {
			s.dropSlice(l)
		}
	}
	for _, p := range s.pans {
		if p.sess == x {
			close(p.quit)
			delete(s.pans, p.num)
		}
	}
	delete(s.sessions, x)
	s.mu.Unlock()
	s.audioMu.Lock()
	x.rxStream, x.dax, x.mix = 0, nil, nil
	delete(s.listeners, x)
	s.audioMu.Unlock()
	log.Printf("[flex] %s getrennt", x.peer)
}

func kv(fields []string) map[string]string {
	m := map[string]string{}
	for _, f := range fields {
		if k, v, ok := strings.Cut(f, "="); ok {
			m[strings.ToLower(k)] = v
		}
	}
	return m
}

func num(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func hexID(s string) uint32 {
	v, _ := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, 32)
	return uint32(v)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// command handles one client command and always answers it exactly once.
func (x *session) command(seq, cmd string) {
	f := strings.Fields(cmd)
	code, body := 0, ""
	var after []func() // status lines that must follow the reply
	if len(f) == 0 {
		x.send(fmt.Sprintf("R%s|%X|\n", seq, errBadValue))
		return
	}
	{
		w := func(i int) string {
			if i < len(f) {
				return f[i]
			}
			return ""
		}
		s := x.s
		s.mu.Lock()
		defer s.mu.Unlock()
		x.seen = time.Now()
		defer func() {
			x.send(fmt.Sprintf("R%s|%X|%s\n", seq, code, body))
			for _, fn := range after {
				fn()
			}
		}()
		switch w(0) {
		case "client":
			body = x.client(f)
		case "info":
			body = fmt.Sprintf("model=%s,chassis_serial=%s,callsign=%s,name=%s,software_ver=%s,ip=%s,num_scu=2,num_slice=%d,num_tx=%d",
				s.cfg.Model, s.cfg.Serial, s.cfg.Callsign, s.cfg.Name, version, x.conn.LocalAddr().(*net.TCPAddr).IP, s.cfg.MaxSlices, b2i(s.canTX()))
		case "mic":
			switch {
			case w(1) == "list" && s.hasMic():
				body = "MIC,PC"
			case w(1) == "list":
				body = "MIC"
			case w(1) == "input" && s.hasMic() && (strings.EqualFold(w(2), "PC") || strings.EqualFold(w(2), "MIC")):
				x.mic = strings.ToUpper(w(2))
				after = append(after, x.transmit)
			case w(1) != "list": // also boost, bias and acc: back to what it was
				after = append(after, x.transmit)
			}
		case "sub":
			after = append(after, func() { x.subscribe(w(1)) })
		case "display":
			code, body, after = x.display(f)
		case "slice":
			code, body, after = x.slice(f)
		case "filt":
			if l := x.sliceArg(w(1)); l == nil {
				code = errNotFound
			} else {
				lo, a := num(w(2))
				hi, b := num(w(3))
				if !a || !b || lo >= hi {
					code = errBadValue
					break
				}
				l.setFilter(lo, hi)
				after = append(after, func() { l.report("filter_lo", "filter_hi") })
			}
		case "stream":
			code, body, after = x.stream(f)
		case "cw":
			code, after = x.cwCmd(f)
		case "cwx":
			code, body, after = x.cwx(f)
		case "xmit":
			if w(1) != "1" {
				s.release()
			} else if !s.key(x) {
				code = errReadOnly
			} else {
				s.cw.manual.Store(true)
			}
			after = append(after, x.interlock)
		case "transmit":
			m := kv(f[1:])
			switch on := w(2) == "1" || m["tune"] == "1"; {
			case m["mox"] == "1":
				code = errReadOnly
				after = append(after, x.interlock)
			case (w(1) == "tune" || m["tune"] != "") && on:
				if !s.tune(x) {
					code = errReadOnly
				}
				after = append(after, x.interlock)
			case w(1) == "tune" || m["tune"] != "":
				if s.tuned != nil && s.txBy == x {
					s.unkey()
				}
				after = append(after, x.interlock)
			}
			if v, ok := num(m["tunepower"]); ok {
				x.tunePwr = min(max(int(v), 1), 100)
			}
			var was map[string]int
			if t := s.txTRX(); t != nil {
				was = t.controls(x.mic == "PC")
			}
			for _, c := range mapped {
				if v, ok := num(m[c.set]); ok {
					// Both edges come together; the one not moved must not undo the other at a radio with fixed pairs.
					if c.set == FilterLow || c.set == FilterHigh {
						if o, has := was[c.set]; has && o == int(v) {
							continue
						}
					}
					if t := s.txTRX(); t != nil && t.up {
						t.control(x.mic == "PC", c.set, int(v))
					}
				}
			}
			if v := m["show_tx_in_waterfall"]; v != "" {
				s.hideTx = v == "0"
			}
			after = append(after, x.transmit) // what no radio has goes back to the true value
			if v, ok := num(m["rfpower"]); ok {
				if t := s.txTRX(); t != nil && t.TX && t.up {
					s.setPower(t, int(v))
				} else {
					after = append(after, x.transmit) // back to the true value
				}
			}
			if d, ok := m["dax"]; ok {
				x.txDax = d == "1"
				after = append(after, x.transmit)
			}
		case "atu":
			switch t := s.txTRX(); {
			case w(1) == "start":
				if !s.atu(x) {
					code = errReadOnly
				}
			case w(1) == "bypass" && t != nil && t.TX && t.up && s.txOwner(x):
				if r, ok := t.rig.(AutoTuner); ok {
					r.AntennaTuner(false)
				}
			default:
				code = errReadOnly
			}
			after = append(after, x.atuStatus, x.interlock)
		case "dvk", "ntp_sources":
			code = errReadOnly
		default:
			if !slices.Contains(verbs, strings.ToLower(w(0))) {
				s.strange(w(0))
			}
		}
	}
}

func (x *session) client(f []string) string {
	if len(f) < 2 {
		return ""
	}
	switch f[1] {
	case "gui":
		if len(f) > 2 {
			return f[2]
		}
		b := make([]byte, 16)
		rand.Read(b)
		b[6], b[8] = b[6]&15|0x40, b[8]&0x3f|0x80
		return fmt.Sprintf("%X-%X-%X-%X-%X", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	case "program":
		x.program = strings.Join(f[2:], " ")
	case "station":
		x.station = strings.Join(f[2:], " ")
	case "ip":
		return x.peer.String()
	case "udpport":
		if len(f) > 2 {
			if p, err := strconv.Atoi(f[2]); err == nil && p > 0 && p < 65536 {
				x.dest.Store(&net.UDPAddr{IP: x.peer, Port: p})
				log.Printf("[flex] Datenströme an %s:%d", x.peer, p)
			}
		}
	}
	return ""
}

func (x *session) transmit() {
	p, top := 0, 0
	if t := x.s.txTRX(); t != nil && t.TX && t.up {
		p, top = t.pwr, 100
	}
	k := x.s.cw
	k.mu.Lock()
	w, h := k.wpm, k.hang/time.Millisecond
	k.mu.Unlock()
	var c map[string]int
	if t := x.s.txTRX(); t != nil && t.TX && t.up {
		c = t.controls(x.mic == "PC")
	}
	more := ""
	for _, m := range mapped {
		v, ok := c[m.set]
		if !ok {
			v = m.none
		}
		more += fmt.Sprintf(" %s=%d", m.get, v)
	}
	if n := x.s.tuned; n != nil {
		p = n.power // not the lowered one
	}
	x.status("transmit pitch=%.0f rfpower=%d tunepower=%d mox=0 tune=%d vox_enable=0 compander=0 mic_boost=0 mic_bias=0 mic_acc=0 max_power_level=%d mic_selection=%s dax=%d speed=%d break_in=1 break_in_delay=%d show_tx_in_waterfall=%d%s",
		x.pitch, p, x.tunePwr, b2i(x.s.tuned != nil && !x.s.tuned.over && x.s.txBy == x), top, x.mic, b2i(x.txDax), w, h, b2i(!x.s.hideTx), more)
}

// txStream is the id of the client's microphone stream; its DAX stream is one more.
func (x *session) txStream() uint32 { return 0x84000000 | x.handle&0xFF<<8 | 2 }

func (x *session) interlock() {
	s := x.s
	if t := s.txTRX(); t != nil && t.TX && t.up && t.swrLock == 0 || s.txOn.Load() {
		st, h := "READY", s.txSlice().owner()
		if s.txOn.Load() {
			st = "TRANSMITTING"
			if s.txBy != nil {
				h = s.txBy.handle
			}
		}
		x.status("interlock state=%s reason= source=SW tx_allowed=1 tx_client_handle=0x%08X", st, h)
		return
	}
	x.status("interlock state=NOT_READY reason=NO_TX_ASSIGNMENT tx_allowed=0 tx_client_handle=0x00000000")
}

func (l *slice) owner() uint32 {
	if l == nil {
		return 0
	}
	return l.sess.handle
}

func (x *session) radio() {
	s := x.s
	x.status("radio slices=%d panadapters=%d model=%s callsign=%s nickname=%s bands=%s tnf_enabled=0 full_duplex_enabled=0 binaural_rx=0 "+
		"lineout_gain=50 lineout_mute=0 headphone_gain=50 headphone_mute=0 mf_enable=1 rtty_mark_default=2125 freq_error_ppb=0",
		max(s.cfg.MaxSlices-len(s.slices), 0), max(s.cfg.MaxSlices-len(s.pans), 0), s.cfg.Model, s.cfg.Callsign, s.cfg.Name, s.bands())
}

func (x *session) subscribe(topic string) {
	switch topic {
	case "radio":
		x.radio()
		x.status("radio oscillator state=tcxo setting=tcxo locked=1 tcxo_present=1 ext_present=0 gpsdo_present=0")
	case "tx":
		x.interlock()
		x.transmit()
	case "slice":
		for _, l := range x.mySlices() {
			l.report()
		}
	case "license": // AetherSDR offers these two by licence: the automatic AGC threshold is done here, the Flex's DSP is not
		x.status("license feature name=auto_agc_t enabled=1 reason=built_in")
		x.status("license feature name=noise_reduction enabled=0 reason=built_in")
	case "cwx":
		x.cwStatus()
	case "pan":
		for _, p := range x.s.pans {
			if p.sess == x {
				p.report()
			}
		}
	case "meter":
		x.defineTXMeters()
		for _, l := range x.mySlices() {
			l.defineMeter()
		}
	}
}

func (x *session) mySlices() []*slice {
	var o []*slice
	for _, l := range x.s.slices {
		if l.sess == x {
			o = append(o, l)
		}
	}
	sort.Slice(o, func(i, j int) bool { return o[i].id < o[j].id })
	return o
}

// ---- panadapters ----

func (x *session) findPan(id uint32) *pan {
	for _, p := range x.s.pans {
		if p.sess == x && (p.id == id || p.wf == id) {
			return p
		}
	}
	return nil
}

func (x *session) display(f []string) (code int, body string, after []func()) {
	s := x.s
	if len(f) < 3 {
		return
	}
	id := ""
	for _, t := range f[2:] {
		if strings.HasPrefix(strings.ToLower(t), "0x") {
			id = t
			break
		}
	}
	p := x.findPan(hexID(id))
	switch f[2] {
	case "create", "c":
		n := 0
		for s.pans[n] != nil {
			n++
		}
		if n >= s.cfg.MaxSlices {
			return errNoSlice, "", nil
		}
		m := kv(f[3:])
		p = &pan{num: n, id: 0x40000000 + uint32(n), wf: 0x42000000 + uint32(n), sess: x, center: 14.1e6, span: 200e3,
			minDB: -135, maxDB: -40, xpix: 1000, ypix: 700, fps: 25, avg: 5, wfRate: 80, autoBlack: 1, blackLvl: 15, gain: 50,
			extra: map[string]string{}, quit: make(chan struct{}), src: s.pick("", nil)}
		p.want = p.src.Name
		if v, ok := num(firstOf(m, "freq", "center")); ok {
			p.setCenter(v * 1e6)
		}
		s.pans[n] = p
		go s.panLoop(p)
		return 0, fmt.Sprintf("0x%08X,0x%08X", p.id, p.wf), []func(){p.report}
	case "remove", "r":
		// The client removes the pan and then its waterfall; the second is a no-op.
		if p == nil {
			return
		}
		after = append(after, func() {
			for _, l := range x.mySlices() {
				if l.pan == p {
					s.removeSlice(l)
				}
			}
			close(p.quit)
			delete(s.pans, p.num)
			x.status("display pan 0x%08X removed", p.id)
			x.status("display waterfall 0x%08X removed", p.wf)
			x.radio()
		})
		return
	case "rfgain_info":
		src := s.pick("", nil)
		if p != nil {
			src = p.src
		}
		lo, hi := src.fe.GainRange()
		return 0, fmt.Sprintf("%d,%d,1", lo, hi), nil
	case "set", "s":
	default:
		return
	}
	if p == nil {
		return errNotFound, "", nil
	}
	gainTo := math.NaN()
	for k, v := range kv(f[3:]) {
		n, ok := num(v)
		iv := func(d *int, lo, hi int) {
			if ok {
				*d = min(max(int(n), lo), hi)
			}
		}
		switch k {
		case "xpixels", "x_pixels":
			iv(&p.xpix, 16, 8192)
		case "ypixels", "y_pixels":
			iv(&p.ypix, 16, 8192)
		case "fps":
			iv(&p.fps, 1, 60)
		case "average":
			iv(&p.avg, 0, 100)
		case "line_duration":
			iv(&p.wfRate, 1, 100)
		case "black_level":
			iv(&p.blackLvl, 0, 125)
		case "color_gain":
			iv(&p.gain, 0, 100)
		case "auto_black":
			iv(&p.autoBlack, 0, 1)
		case "min_dbm":
			if ok {
				p.minDB = min(max(n, -250), 100)
			}
		case "max_dbm":
			if ok {
				p.maxDB = min(max(n, -250), 100)
			}
		case "bandwidth":
			if ok {
				p.setSpan(n * 1e6)
			}
		case "center":
			if ok {
				p.setCenter(n * 1e6)
			}
		case "band":
			if b, ok := bandPlan[strings.TrimSuffix(strings.ToLower(v), "m")]; ok && b.mhz*1e6 < p.src.maxHz() {
				p.setCenter(b.mhz * 1e6)
				for _, l := range x.mySlices() {
					if l.pan == p {
						l.setMode(b.mode)
						l.tune(b.mhz * 1e6)
						after = append(after, func() { l.report() })
						break
					}
				}
			}
		case "band_zoom", "segment_zoom":
			if n == 1 {
				p.zoomSave = p.span
				if k == "band_zoom" {
					p.setSpan(maxPan)
					for _, b := range bandEdges {
						if c := p.center / 1e6; c >= b[0]-.05 && c <= b[1]+.05 {
							p.setSpan((b[1] - b[0]) * 1.1e6)
							p.setCenter((b[0] + b[1]) / 2 * 1e6)
						}
					}
				} else {
					p.setSpan(50e3)
				}
			} else if p.zoomSave > 0 {
				p.setSpan(p.zoomSave)
				p.zoomSave = 0
			}
			p.extra[k] = v
		case "rfgain":
			if ok {
				gainTo = n
			}
		case "rxant":
			if r := s.source(v); r != nil {
				p.want = v
				p.src = s.pick(v, p.src)
				if p.src == r && r.connect(v) {
					after = append(after, s.tellAntennas)
				}
				p.setSpan(p.span)
				p.setCenter(p.center)
			}
		default:
			if off, none := lacking[k]; none {
				if wish := v; off.flash && v != off.value && safe(v) {
					after = append(after, func() {
						x.status("display pan 0x%08X client_handle=0x%08X %s=%s", p.id, x.handle, off.key, wish)
						x.status("display pan 0x%08X client_handle=0x%08X %s=%s", p.id, x.handle, off.key, off.value)
					})
				}
				k, v = off.key, off.value
			} else if !slices.Contains(echoed, k) {
				s.strange("display " + k)
			}
			if safe(k) && safe(v) && len(p.extra) < 64 {
				p.extra[k] = v
			}
		}
	}
	if p.maxDB-p.minDB < 5 {
		p.maxDB = p.minDB + 5
	}
	after = append([]func(){p.report}, after...)
	if r := p.src; !math.IsNaN(gainTo) && gainTo != r.gain {
		if r.autoGain {
			r.autoGain = false
			log.Printf("[%s] RF-Verstärkung von Hand gesetzt, Automatik aus", r.Name)
		}
		go r.SetGain(gainTo) // takes the lock itself
	}
	return
}

func safe(s string) bool {
	if len(s) > 200 {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c == '|' || c == '=' || c > '~' {
			return false
		}
	}
	return true
}

func firstOf(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return ""
}

func (p *pan) setCenter(hz float64) {
	r := p.src
	p.center = min(max(hz, 0), r.maxHz()+5000)
	r.view(p.center, p.span)
}

func (p *pan) setSpan(hz float64) { p.span = min(max(hz, 1230), p.src.span()) }

func (p *pan) report() {
	x := p.sess
	x.status("display pan 0x%08X client_handle=0x%08X waterfall=0x%08X center=%.6f bandwidth=%.6f min_dbm=%.2f max_dbm=%.2f "+
		"x_pixels=%d y_pixels=%d fps=%d average=%d rfgain=%.0f ant_list=%s rxant=%s%s",
		p.id, x.handle, p.wf, p.center/1e6, p.span/1e6, p.minDB, p.maxDB, p.xpix, p.ypix, p.fps, p.avg, p.src.gain, x.s.antennas(p.src.antenna()), p.src.antenna(), extras(p.extra))
	x.status("display waterfall 0x%08X client_handle=0x%08X panadapter=0x%08X center=%.6f bandwidth=%.6f line_duration=%d auto_black=%d black_level=%d color_gain=%d",
		p.wf, x.handle, p.id, p.center/1e6, p.span/1e6, p.wfRate, p.autoBlack, p.blackLvl, p.gain)
}

func extras(m map[string]string) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var b strings.Builder
	for _, k := range ks {
		fmt.Fprintf(&b, " %s=%s", k, m[k])
	}
	return b.String()
}

// ---- slices ----

const modeList = "LSB,USB,AM,SAM,CW,DIGL,DIGU,RTTY,FM,NFM,DFM"

var modeFilter = map[string][2]float64{
	"USB": {100, 2900}, "LSB": {-2900, -100}, "DIGU": {95, 3000}, "DIGL": {-3000, -95},
	"CW": {-200, 200}, "AM": {-4000, 4000}, "SAM": {-4000, 4000},
	"FM": {-8000, 8000}, "NFM": {-5500, 5500}, "DFM": {-8000, 8000}, "RTTY": {-285, 115},
}

var bandPlan = map[string]struct {
	mhz  float64
	mode string
}{
	"2200": {.1375, "CW"}, "630": {.475, "CW"}, "160": {1.9, "LSB"}, "80": {3.7, "LSB"}, "60": {5.357, "USB"},
	"40": {7.15, "LSB"}, "30": {10.125, "DIGU"}, "20": {14.225, "USB"}, "17": {18.13, "USB"}, "15": {21.3, "USB"},
	"12": {24.95, "USB"}, "10": {28.4, "USB"}, "6": {50.15, "USB"}, "wwv": {10, "AM"}, "gen": {6.07, "AM"},
}

var bandEdges = [][2]float64{{.1357, .1378}, {.472, .479}, {1.81, 2}, {3.5, 3.8}, {5.35, 5.367}, {7, 7.2}, {10.1, 10.15},
	{14, 14.35}, {18.068, 18.168}, {21, 21.45}, {24.89, 24.99}, {28, 29.7}, {50, 52}}

func (x *session) sliceArg(a string) *slice {
	n, err := strconv.Atoi(a)
	if err != nil {
		return nil
	}
	if l := x.s.slices[n]; l != nil && l.sess == x {
		return l
	}
	return nil
}

func (l *slice) setMode(m string) bool {
	m = strings.ToUpper(m)
	fl, ok := modeFilter[m]
	if !ok {
		return false
	}
	if m == l.p.Mode {
		return true
	}
	if l.p.Mode != "" {
		l.filt[l.p.Mode] = [2]float64{l.p.Lo, l.p.Hi}
	}
	if o, ok := l.filt[m]; ok {
		fl = o
	}
	l.p.Mode, l.p.Lo, l.p.Hi = m, fl[0], fl[1]
	return true
}

func (l *slice) setFilter(lo, hi float64) {
	l.p.Lo, l.p.Hi = min(max(lo, -12000), 11980), max(min(hi, 12000), -11980)
	if l.p.Hi-l.p.Lo < 20 {
		l.p.Hi = l.p.Lo + 20
	}
	l.apply()
}

func (l *slice) tune(hz float64) bool {
	if hz < 1000 || hz > l.src.maxHz() {
		return false
	}
	l.p.Freq = hz
	l.src.follow(hz)
	return true
}

// tuneRx points the demodulator at the slice's place in the sample stream.
func (l *slice) tuneRx() {
	p := l.p
	if l.rit {
		p.Freq += l.ritHz
	}
	p.RF, p.Freq = p.Freq, l.src.rel(p.Freq)
	l.rx.SetParams(p)
}

// use moves the slice to another receiver.
func (l *slice) use(r *Source) {
	if r == l.src {
		return
	}
	s := l.sess.s
	l.src.wb.Remove(l.rx.Ch)
	s.audioMu.Lock()
	l.src = r
	l.ready, l.fifo = false, nil
	s.audioMu.Unlock()
	l.p.Freq = min(l.p.Freq, r.maxHz())
	r.follow(l.p.Freq)
	l.rx = dsp.NewReceiver(r.FS, &r.cal, l.audio)
	l.rx.Pause = &s.txOn
	l.apply()
	r.wb.Add(l.rx.Ch)
}

// apply hands the settings to the receiver and the mixer.
func (l *slice) apply() {
	l.tuneRx()
	g := math.Pow(l.level/50, 1.7)
	if l.mute {
		g = 0
	}
	if l.tx && l.trx != nil {
		l.trx.led = l // so that tickTRX notices when another one takes over
		l.trx.follow(l)
	}
	// It may listen on one radio and transmit on another.
	if t := l.src.trx; t != nil && !(l.tx && l.trx == t) && l.sess.s.leader(t) == l {
		t.led = l
		t.follow(l)
	}
	l.sess.s.audioMu.Lock()
	l.gl = float32(g * min(1, (100-l.apan)/50))
	l.gr = float32(g * min(1, l.apan/50))
	l.sess.s.audioMu.Unlock()
}

func (x *session) slice(f []string) (code int, body string, after []func()) {
	s := x.s
	if len(f) < 2 {
		return
	}
	m := kv(f[1:])
	switch f[1] {
	case "list":
		for _, l := range x.mySlices() {
			body += strconv.Itoa(l.id) + " "
		}
		return 0, strings.TrimSpace(body), nil
	case "create", "c":
		n := 0
		for s.slices[n] != nil {
			n++
		}
		if n >= s.cfg.MaxSlices {
			return errNoSlice, "", nil
		}
		p := x.findPan(hexID(firstOf(m, "pan", "panadapter")))
		if p == nil {
			for _, q := range s.pans {
				if q.sess == x && (p == nil || q.num < p.num) {
					p = q
				}
			}
		}
		if p == nil {
			return errNotFound, "", nil
		}
		hz := p.center
		if v, ok := num(firstOf(m, "freq", "rf_frequency")); ok && v > 0 {
			hz = v * 1e6
		}
		src, moved := p.src, false
		if r := s.source(m["rxant"]); r != nil && r.online() {
			src = r
			moved = r.connect(m["rxant"])
		}
		hz = min(max(hz, 10e3), src.maxHz())
		l := &slice{id: n, sess: x, pan: p, src: src, want: src.Name, name: x.freeLetter(), level: 50, apan: 50, filt: map[string][2]float64{}, extra: map[string]string{}}
		l.p = dsp.RxParams{Freq: hz, Pitch: x.pitch, Mark: 2125, AGC: "med", AGCT: 65, AGCOff: 10,
			SqLevel: 20, NBLevel: 50, NRLevel: 50, ANFLevel: 50}
		if !l.setMode(m["mode"]) {
			if hz < 10e6 {
				l.setMode("LSB")
			} else {
				l.setMode("USB")
			}
		}
		l.rx = dsp.NewReceiver(src.FS, &src.cal, l.audio)
		l.rx.Pause = &s.txOn
		// The first slice is the one the transceiver follows. With a radio
		// attached it starts where the radio's dial is, not the other way round.
		l.trx = s.defaultTRX()
		l.tx = l.trx != nil && s.txSlice() == nil
		dial := src.trx // also a slice that only listens to a radio nobody uses yet
		if l.tx {
			dial = l.trx
		} else if dial != nil && (dial.remote || s.leader(dial) != nil) {
			dial = nil
		}
		if dial != nil {
			if f, md, ok := dial.rig.Dial(); ok && l.tune(f) {
				l.setMode(md)
				hz = f
			}
		}
		src.follow(l.p.Freq)
		l.apply()
		s.slices[n] = l
		s.audioMu.Lock()
		x.mix = append(x.mix, l)
		s.audioMu.Unlock()
		src.wb.Add(l.rx.Ch)
		x.activate(l)
		if math.Abs(p.center-hz) > p.span/2 {
			p.setCenter(hz)
		}
		return 0, strconv.Itoa(n), []func(){func() {
			p.report()
			l.report()
			if moved {
				s.tellAntennas()
			}
			for _, o := range x.mySlices() {
				if o != l {
					o.report("active")
				}
			}
			l.defineMeter()
			x.radio()
			if l.tx {
				s.interlocks()
				x.transmit()
			}
		}}
	case "remove", "r":
		if len(f) > 2 {
			if l := x.sliceArg(f[2]); l != nil {
				return 0, "", []func(){func() { s.removeSlice(l); x.radio() }}
			}
		}
		return errNotFound, "", nil
	case "tune", "t":
		if len(f) < 4 {
			return errBadValue, "", nil
		}
		l := x.sliceArg(f[2])
		if l == nil {
			return errNotFound, "", nil
		}
		v, ok := num(f[3])
		if !ok || !l.tune(v*1e6) {
			return errBadValue, "", []func(){func() { l.report("RF_frequency") }}
		}
		l.apply()
		after = append(after, func() { l.report("RF_frequency") })
		// Without autopan=0 the view follows when the slice leaves it.
		if p := l.pan; m["autopan"] != "0" && math.Abs(l.p.Freq-p.center) > p.span*.45 {
			p.setCenter(l.p.Freq)
			after = append(after, p.report)
		}
		return
	case "set", "s":
	case "reset": // of the Flex's DSP parameters
		return errReadOnly, "", nil
	default:
		return
	}
	if len(f) < 4 {
		return
	}
	l := x.sliceArg(f[2])
	if l == nil {
		return errNotFound, "", nil
	}
	var changed []string
	for k, v := range kv(f[3:]) {
		n, ok := num(v)
		on := v == "1" || v == "on"
		pct := min(max(n, 0), 100)
		switch k {
		case "rf_frequency", "freq":
			ok = ok && l.tune(n*1e6)
			k = "RF_frequency"
		case "mode":
			ok = l.setMode(v)
			changed = append(changed, "filter_lo", "filter_hi")
		case "filter_lo":
			if hi, has := num(m["filter_hi"]); ok && has {
				l.setFilter(n, hi)
			} else if ok {
				l.setFilter(n, l.p.Hi)
			}
		case "filter_hi":
			if ok && m["filter_lo"] == "" {
				l.setFilter(l.p.Lo, n)
			}
		case "active":
			if ok = true; on {
				x.activate(l)
				after = append(after, func() {
					for _, o := range x.mySlices() {
						if o != l {
							o.report("active")
						}
					}
				})
			}
		case "audio_level", "audio_gain":
			l.level, k = pct, "audio_level"
		case "audio_pan":
			l.apan = pct
		case "audio_mute":
			ok, l.mute = true, on
		case "agc_mode":
			switch v {
			case "off", "slow", "med", "fast":
				ok, l.p.AGC = true, v
			}
		case "agc_threshold":
			if l.p.AGCT = pct; l.p.AGCAuto && m["agc_threshold_mode"] == "" { // moved by hand
				l.p.AGCAuto = false
				changed = append(changed, "agc_threshold_mode")
			}
		case "agc_threshold_mode":
			if ok = v == "auto" || v == "manual"; ok {
				l.p.AGCAuto = v == "auto"
			}
		case "agc_off_level":
			l.p.AGCOff = pct
		case "squelch":
			ok, l.p.Squelch = true, on
		case "squelch_level":
			l.p.SqLevel = pct
		case "nb":
			if ok = true; l.src.hasNB() {
				l.p.NB = on
			}
		case "nb_level":
			l.p.NBLevel = pct
		case "nr":
			ok, l.p.NR = true, on
		case "nr_level":
			l.p.NRLevel = pct
		case "anf":
			ok, l.p.ANF = true, on
		case "anf_level":
			l.p.ANFLevel = pct
		case "rit_on":
			if ok = true; l.src.hasRIT() {
				l.rit = on
			}
		case "rit_freq":
			l.ritHz = min(max(n, -99999), 99999)
		case "xit_on":
			if ok = true; !on || l.canXIT() {
				l.xit = on
			}
		case "xit_freq":
			l.xitHz = min(max(n, -99999), 99999)
		case "rtty_mark":
			if ok {
				l.p.Mark = min(max(n, 100), 6000)
			}
		case "dax":
			if ok {
				s.audioMu.Lock()
				l.dax = min(max(int(n), 0), 8)
				s.audioMu.Unlock()
			}
		case "pan":
			if q := x.findPan(hexID(v)); q != nil {
				l.pan, ok = q, true
			}
		case "tx":
			if l.trx == nil || s.txOn.Load() {
				ok = false
				break
			}
			if on {
				for _, o := range s.slices {
					if o.tx && o != l {
						o.tx = false
						o := o
						after = append(after, func() { o.report("tx") })
					}
				}
			}
			ok, l.tx = true, on
			after = append(after, s.interlocks, x.transmit)
		case "rxant":
			r := s.source(v)
			if ok = r != nil; ok {
				l.want = v
				l.use(s.pick(v, l.src))
				if l.src == r && r.connect(v) {
					after = append(after, s.tellAntennas)
				}
				// The panadapter shows what the slice hears.
				if p := l.pan; p.src != l.src {
					p.src, p.want = l.src, l.want
					p.setSpan(p.span)
					p.setCenter(p.center)
					after = append(after, p.report)
				}
			}
			changed = append(changed, "RF_frequency", "ant_list", "nb", "rit_on", "xit_on")
		case "txant", "tx_ant":
			k, ok = "txant", false
			changed = append(changed, "xit_on")
			for _, t := range s.trxs {
				if t.Name == v && !s.txOn.Load() {
					l.trx, ok = t, true
					after = append(after, s.interlocks, x.transmit)
				}
			}
		case "in_use", "index_letter", "client_handle":
			continue
		default:
			// Everything else is acknowledged by echo, as the client expects.
			if off, none := lacking[k]; none {
				if wish := v; off.flash && v != off.value && safe(v) {
					after = append(after, func() {
						x.status("slice %d client_handle=0x%08X %s=%s", l.id, x.handle, off.key, wish)
						x.status("slice %d client_handle=0x%08X %s=%s", l.id, x.handle, off.key, off.value)
					})
				}
				k, v = off.key, off.value
			} else if !slices.Contains(echoed, k) {
				s.strange("slice " + k)
			}
			if safe(k) && safe(v) && len(l.extra) < 128 {
				l.extra[k] = v
				changed = append(changed, k)
			}
			continue
		}
		if !ok {
			code = errBadValue // still report, so the client falls back to the real value
		}
		changed = append(changed, k)
	}
	l.apply()
	if len(changed) > 0 {
		after = append([]func(){func() { l.report(changed...) }}, after...)
	}
	return
}

func (x *session) activate(l *slice) {
	for _, o := range x.s.slices {
		if o.sess == x {
			o.active = o == l
		}
	}
}

func (s *Server) dropSlice(l *slice) {
	l.src.wb.Remove(l.rx.Ch)
	delete(s.slices, l.id)
	s.audioMu.Lock()
	l.ready, l.fifo, l.dax = false, nil, 0
	l.sess.mix = slices.DeleteFunc(l.sess.mix, func(o *slice) bool { return o == l })
	s.audioMu.Unlock()
}

func (s *Server) removeSlice(l *slice) {
	s.dropSlice(l)
	l.sess.status("slice %d in_use=0", l.id)
	l.sess.status("meter %d removed", meterBase+l.id)
	if l.active {
		if r := l.sess.mySlices(); len(r) > 0 {
			r[0].active = true
			r[0].report("active")
		}
	}
}

func threshold(auto bool) string {
	if auto {
		return "auto"
	}
	return "manual"
}

// tellThreshold reports where the automatic AGC threshold is.
func (l *slice) tellThreshold() {
	if t := math.Round(l.rx.AutoAGCT()); l.p.AGCAuto && l.p.AGC != "off" && t > 0 && t != l.p.AGCT {
		l.p.AGCT = t
		l.report("agc_threshold")
	}
}

// report sends a slice's state: the named fields, or all of it.
func (l *slice) report(keys ...string) {
	p := &l.p
	all := [][2]string{
		{"in_use", "1"}, {"pan", fmt.Sprintf("0x%08X", l.pan.id)}, {"index_letter", l.letter()},
		{"RF_frequency", fmt.Sprintf("%.6f", p.Freq/1e6)}, {"mode", p.Mode},
		{"filter_lo", fmt.Sprintf("%.0f", p.Lo)}, {"filter_hi", fmt.Sprintf("%.0f", p.Hi)},
		{"active", fmt.Sprint(b2i(l.active))}, {"tx", fmt.Sprint(b2i(l.tx))},
		{"audio_level", fmt.Sprintf("%.0f", l.level)}, {"audio_pan", fmt.Sprintf("%.0f", l.apan)}, {"audio_mute", fmt.Sprint(b2i(l.mute))},
		{"agc_mode", p.AGC}, {"agc_threshold", fmt.Sprintf("%.0f", p.AGCT)}, {"agc_threshold_mode", threshold(p.AGCAuto)}, {"agc_off_level", fmt.Sprintf("%.0f", p.AGCOff)},
		{"squelch", fmt.Sprint(b2i(p.Squelch))}, {"squelch_level", fmt.Sprintf("%.0f", p.SqLevel)},
		{"nb", fmt.Sprint(b2i(p.NB && l.src.hasNB()))}, {"nb_level", fmt.Sprintf("%.0f", p.NBLevel)},
		{"nr", fmt.Sprint(b2i(p.NR))}, {"nr_level", fmt.Sprintf("%.0f", p.NRLevel)},
		{"anf", fmt.Sprint(b2i(p.ANF))}, {"anf_level", fmt.Sprintf("%.0f", p.ANFLevel)},
		{"rit_on", fmt.Sprint(b2i(l.rit && l.src.hasRIT()))}, {"rit_freq", fmt.Sprintf("%.0f", l.ritHz)},
		{"xit_on", fmt.Sprint(b2i(l.xit && l.canXIT()))}, {"xit_freq", fmt.Sprintf("%.0f", l.xitHz)}, {"dax", fmt.Sprint(l.dax)},
		{"rtty_mark", fmt.Sprintf("%.0f", p.Mark)}, {"rtty_shift", "170"}, {"digu_offset", "1500"}, {"digl_offset", "2210"},
		{"rxant", l.src.antenna()}, {"txant", l.trx.name()}, {"ant_list", l.sess.s.antennas(l.src.antenna())}, {"tx_ant_list", l.sess.s.txAntennas(l.trx)},
		{"step", "100"}, {"step_list", "1,10,50,100,500,1000,2000,3000"}, {"lock", "0"}, {"mode_list", modeList},
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	var b strings.Builder
	for _, e := range all {
		if v, ok := l.extra[e[0]]; ok {
			e[1] = v
		}
		if len(keys) == 0 || want[e[0]] {
			fmt.Fprintf(&b, " %s=%s", e[0], e[1])
			delete(want, e[0])
		}
	}
	for k, v := range l.extra {
		if want[k] || len(keys) == 0 && !strings.Contains(b.String(), " "+k+"=") {
			fmt.Fprintf(&b, " %s=%s", k, v)
		}
	}
	l.sess.status("slice %d client_handle=0x%08X%s", l.id, l.sess.handle, b.String())
}

// ---- meters ----

const (
	meterBase   = 10
	meterStream = 0x46000000
)

func (l *slice) defineMeter() {
	i := meterBase + l.id
	l.sess.status("meter %d.src=SLC#%d.num=%d#%d.nam=LEVEL#%d.unit=dBm#%d.low=-150.0#%d.hi=20.0#%d.desc=Signal strength#", i, i, l.id, i, i, i, i, i)
}

func (x *session) meterLoop() {
	var v vita
	var seq uint8
	t := time.NewTicker(60 * time.Millisecond)
	defer t.Stop()
	for n := 0; ; n++ {
		select {
		case <-x.quit:
			return
		case <-t.C:
		}
		if n%16 == 0 {
			x.s.mu.Lock()
			for _, l := range x.mySlices() {
				l.tellThreshold()
			}
			x.s.mu.Unlock()
		}
		d := x.dest.Load()
		if d == nil || !x.s.online() {
			continue
		}
		x.s.mu.Lock()
		m := x.txMeters()
		for _, l := range x.mySlices() {
			m = append(m, meterVal{meterBase + l.id, l.rx.SMeter()})
		}
		x.s.mu.Unlock()
		// Sent even when empty: the client gives up on a radio whose first UDP
		// packet does not arrive within ten seconds of connecting.
		x.s.udp.WriteToUDP(v.meters(meterStream, seq, m), d)
		seq++
	}
}

// ---- audio ----

func (x *session) stream(f []string) (code int, body string, after []func()) {
	s := x.s
	if len(f) < 2 {
		return
	}
	m := kv(f[2:])
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	k := x.handle & 0xFF << 8
	switch f[1] {
	case "create":
		var id uint32
		st := ""
		switch t := m["type"]; {
		case t == "remote_audio_rx":
			id = 0x04000000 | k | 1
			x.rxStream = id
			s.listeners[x] = true
			st = "type=remote_audio_rx compression=none"
		case t == "dax_rx":
			ch, err := strconv.Atoi(m["dax_channel"])
			if err != nil || ch < 1 || ch > 8 {
				return errBadValue, "", nil
			}
			id = 0x04000000 | k | 0x10 | uint32(ch)
			x.dax[ch] = &daxStream{id: id}
			st = fmt.Sprintf("type=dax_rx dax_channel=%d", ch)
		case t == "remote_audio_tx", t == "dax_tx":
			id = x.txStream() // see txaudio.go
			if t == "dax_tx" {
				id++
			}
			st = "type=" + t
			if t == "dax_tx" {
				x.daxTx = 2
				for o := range s.sessions {
					if o != x && o.daxTx == 2 {
						x.daxTx = 1 // someone else has it; the operator can take it over
					}
				}
				st += fmt.Sprintf(" tx=%d", x.daxTx-1)
			}
		case len(f) > 2 && f[2] == "netcw":
			s.cw.reset()
			return 0, fmt.Sprintf("0x%08X", 0x84000000|k|4), nil
		default: // dax_iq and unknown types
			return errBadValue, "", nil
		}
		return 0, fmt.Sprintf("0x%08X", id), []func(){func() {
			x.status("stream 0x%08X %s client_handle=0x%08X ip=%s", id, st, x.handle, x.peer)
		}}
	case "set":
		if len(f) < 3 {
			return
		}
		v, ok := m["tx"]
		if !ok || hexID(f[2]) != x.txStream()+1 || x.daxTx == 0 {
			return
		}
		tell := func(o *session) func() {
			return func() {
				o.status("stream 0x%08X type=dax_tx tx=%d client_handle=0x%08X ip=%s", o.txStream()+1, o.daxTx-1, o.handle, o.peer)
			}
		}
		if x.daxTx = 1; v == "1" {
			x.daxTx = 2
			for o := range s.sessions { // only one client's stream feeds the transmitter
				if o != x && o.daxTx == 2 {
					o.daxTx = 1
					after = append(after, tell(o))
				}
			}
		}
		return 0, "", append(after, tell(x))
	case "remove":
		if len(f) < 3 {
			return
		}
		id := hexID(f[2])
		if id == x.txStream()+1 {
			x.daxTx = 0
		}
		if id == x.rxStream {
			x.rxStream = 0
			delete(s.listeners, x)
		}
		for c, d := range x.dax {
			if d.id == id {
				delete(x.dax, c)
			}
		}
		return 0, "", []func(){func() { x.status("stream 0x%08X removed", id) }}
	}
	return
}

const audioFrames = 128

// audio takes a block of a slice's demodulated audio, on the ADC clock.
func (l *slice) audio(a []float32) {
	s, x := l.sess.s, l.sess
	if l.tx && s.txOn.Load() {
		clear(a) // no delayed echo of the own signal
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if x.rxStream != 0 {
		if l.fifo = append(l.fifo, a...); len(l.fifo) > 4800 {
			l.fifo = append(l.fifo[:0], l.fifo[len(l.fifo)-960:]...)
		}
	}
	if d := x.dax[l.dax]; d != nil {
		if to := x.dest.Load(); to != nil {
			for ; len(a) >= audioFrames; a = a[audioFrames:] {
				s.udp.WriteToUDP(d.v.audio(d.id, d.seq, a[:audioFrames], a[:audioFrames]), to)
				d.seq++
			}
		}
	}
}

// clockSource is the receiver whose ADC paces a client's audio: that of its
// first slice, or whichever is there. The caller holds audioMu.
func (x *session) clockSource() *Source {
	for _, l := range x.mix {
		if l.src.online() {
			return l.src
		}
	}
	return x.s.firstOnline()
}

// audioTick mixes and sends the clients' speaker audio, paced by an ADC: r has
// delivered that many audio samples more.
func (s *Server) audioTick(r *Source, frames float64) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	for x := range s.listeners {
		if x.clockSource() != r {
			continue
		}
		x.clock += frames
		if x.clock > 2400 { // after a gap: no point in catching up
			x.clock = audioFrames
		}
		for ; x.clock >= audioFrames; x.clock -= audioFrames {
			x.mixOut()
			s.sent += audioFrames
		}
	}
}

var mixL, mixR [audioFrames]float32 // under audioMu
var mixV vita

func (x *session) mixOut() {
	mixL, mixR = [audioFrames]float32{}, [audioFrames]float32{}
	for _, l := range x.mix {
		if !l.ready {
			if len(l.fifo) < x.s.slack*audioFrames { // some blocks of slack
				continue
			}
			l.ready = true
		}
		if len(l.fifo) < audioFrames {
			l.ready = false
			continue
		}
		for i, v := range l.fifo[:audioFrames] {
			mixL[i] += v * l.gl
			mixR[i] += v * l.gr
		}
		l.fifo = l.fifo[:copy(l.fifo, l.fifo[audioFrames:])]
	}
	for i := range mixL {
		mixL[i], mixR[i] = min(max(mixL[i], -1), 1), min(max(mixR[i], -1), 1)
	}
	if d := x.dest.Load(); d != nil {
		x.s.udp.WriteToUDP(mixV.audio(x.rxStream, x.rxSeq, mixL[:], mixR[:]), d)
		x.rxSeq++
	}
}
