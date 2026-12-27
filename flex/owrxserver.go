package flex

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
)

// The server side of OpenWebRX's protocol, for the listeners of a Bridge. The client side is owrx.go. Facts from
// owrx/connection.py, owrx/dsp.py and htdocs/openwebrx.js (AGPL-3.0; nothing copied): the client greets, the server answers
// with JSON messages and binary ones (1 = spectrum, 2 = audio), the client sends "dspcontrol".

//go:embed bridge.html
var bridgePage []byte

// owrxMode is a mode with OpenWebRX's own name and passband.
type owrxMode struct {
	id, name, rx string // rx: the mode of our receiver
	lo, hi       float64
}

// The filter chooses the sideband, and CW is a sideband with its tone at 800 Hz: one demodulator for all three.
var owrxModes = []owrxMode{
	{"usb", "USB", "USB", 300, 3000}, {"lsb", "LSB", "USB", -3000, -300}, {"cw", "CW", "USB", 700, 900},
	{"am", "AM", "AM", -4000, 4000}, {"sam", "SAM", "SAM", -4000, 4000}, {"nfm", "FM", "FM", -4000, 4000},
}

func owrxModeOf(id string) *owrxMode {
	for i := range owrxModes {
		if owrxModes[i].id == id {
			return &owrxModes[i]
		}
	}
	return nil
}

// listener is one client of the OpenWebRX port.
type listener struct {
	b   *Bridge
	c   *wsConn
	who string
	out chan []byte

	changed time.Time // of the audio rate, for command

	level atomic.Uint64 // of the S-meter, dB below full scale, float64 bits

	mu      sync.Mutex
	on      bool // wants audio
	mod     string
	off     float64
	mid     float64 // the middle he has been told
	hears   float64 // where he is by that
	moved   bool    // for radio: he has tuned
	movedAt time.Time
	ours    bool // our own page, which can be moved
	src     *tap // that of rx
	p       dsp.RxParams
	hz      int // audio rate; written by command only
	rx      *dsp.Receiver
	rate    float64 // that of rx
	res     *dsp.Resampler
	pcm     []float32
	codec   imaCodec
	left    int // bytes until the next SYNC
	zero    []complex64
}

const (
	owrxQueue  = 64                     // messages, about 0.5 s
	owrxPeriod = 100 * time.Millisecond // S-meter, and the least time between two places
	owrxHz     = 12000
	owrxGreet  = 5 * time.Second
)

func (b *Bridge) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Write(bridgePage)
	})
	m.HandleFunc("GET /status.json", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		v := b.view
		b.mu.Unlock()
		profiles := []any{}
		if v.ok {
			profiles = append(profiles, map[string]any{"name": v.name, "center_freq": int(v.center), "sample_rate": int(v.rate)})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"receiver": map[string]any{"name": b.Name, "admin": "", "gps": map[string]int{"lat": 0, "lon": 0}, "asl": 0, "location": ""},
			"max_clients": b.Users, "version": owrxVersion, "sdrs": []any{map[string]any{"name": v.name, "type": v.name, "profiles": profiles}}})
	})
	m.HandleFunc("GET /ws/", b.serve)
	return m
}

const owrxVersion = "SDR-Nanny"

func newListener(b *Bridge, c *wsConn, who string) *listener {
	l := &listener{b: b, c: c, who: who, mod: "usb", out: make(chan []byte, owrxQueue), hz: owrxHz, res: dsp.NewResampler(owrxHz),
		p: dsp.RxParams{Mode: "USB", Lo: 300, Hi: 3000, AGC: "med", AGCAuto: true, AGCT: 40}}
	l.level.Store(math.Float64bits(-150))
	return l
}

func (b *Bridge) serve(w http.ResponseWriter, r *http.Request) {
	if o := r.Header.Get("Origin"); o != "" { // a foreign web page must not listen through somebody's browser
		if u, err := url.Parse(o); err != nil || !strings.EqualFold(u.Host, r.Host) {
			http.Error(w, "fremde Herkunft", http.StatusForbidden)
			return
		}
	}
	c, err := wsUpgrade(w, r)
	if err != nil {
		return
	}
	defer c.c.Close()
	late := time.AfterFunc(owrxGreet, func() { c.c.Close() }) // read alone would wait on as long as pings come
	defer late.Stop()
	m, err := c.read(owrxGreet)
	if err != nil || !strings.HasPrefix(string(m), "SERVER DE CLIENT") || !strings.Contains(string(m)+" ", " type=receiver ") {
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	late.Stop()
	l := newListener(b, c, host)
	l.ours = strings.Contains(string(m), " client=sdr-nanny ")
	b.mu.Lock()
	full := len(b.users) >= b.Users
	if !full {
		b.users[l] = true
	}
	b.mu.Unlock()
	c.write(1, []byte("CLIENT DE SERVER server=openwebrx version="+owrxVersion))
	if full {
		l.tell(map[string]any{"type": "backoff", "reason": "Too many clients"})
		return
	}
	log.Printf("[openwebrx-port] %s hört zu", host)
	done := make(chan struct{})
	defer func() {
		close(done)
		b.mu.Lock()
		delete(b.users, l)
		b.mu.Unlock()
		log.Printf("[openwebrx-port] %s getrennt", host)
	}()
	select {
	case b.wake <- struct{}{}:
	default:
	}
	go l.write(done)
	for {
		m, err := c.read(30 * time.Second) // a client may have nothing to say: write pings it
		if err != nil {
			return
		}
		l.command(m)
	}
}

func (l *listener) tell(v any) error {
	m, _ := json.Marshal(v)
	return l.c.write(1, m)
}

func (l *listener) value(kind string, v any) error {
	return l.tell(map[string]any{"type": kind, "value": v})
}

// write is the only one that sends after the greeting.
func (l *listener) write(done <-chan struct{}) {
	defer l.c.c.Close() // ends the reader, too
	modes := []any{}
	for _, m := range owrxModes {
		modes = append(modes, map[string]any{"modulation": m.id, "name": m.name, "type": "analog", "requirements": []string{}, "squelch": true,
			"bandpass": map[string]any{"low_cut": m.lo, "high_cut": m.hi}})
	}
	details := func(name string) {
		l.value("receiver_details", map[string]any{"receiver_name": strings.TrimSpace(l.b.Name + " " + name), "receiver_location": "", "receiver_asl": 0,
			"receiver_gps": map[string]int{"lat": 0, "lon": 0}, "locator": "", "photo_title": "", "photo_desc": ""})
	}
	details("")
	l.value("config", map[string]any{"waterfall_colors": []string{"#000000", "#0b2a5b", "#1f7a8c", "#e0c341", "#d1431f", "#ffffff"},
		"waterfall_auto_levels": map[string]int{"min": 3, "max": 10}, "waterfall_auto_min_range": 50, "fft_size": iqFFT, "fft_compression": "adpcm",
		"audio_compression": "adpcm", "max_clients": l.b.Users, "tuning_precision": 2})
	l.value("features", map[string]bool{"core": true}) // while this is empty, OpenWebRX's own client never starts the audio
	l.value("modes", modes)

	var sent bridgeView
	why, name, users, begun := "", "", -1, false
	t := time.NewTicker(owrxPeriod)
	defer t.Stop()
	at := time.Now()
	for {
		l.b.mu.Lock()
		v, n := l.b.view, len(l.b.users)
		l.b.mu.Unlock()
		var err error
		if v.ok && v.name != name {
			name = v.name
			details(name)
		}
		if v.ok && (v.free != sent.free || v.max != sent.max || v.name != sent.name || !sent.ok) {
			l.value("profiles", v.profiles())
		}
		switch {
		case v.ok && !sent.ok: // also after a pause: the client has stopped everything then
			mode, off := startAt(v)
			move := v.dial && l.ours
			if !begun || move { // before he can answer
				begun = true
				l.at(mode, off, v.center)
			} else {
				l.middle(v.center)
			}
			err = l.value("config", map[string]any{"waterfall_levels": map[string]int{"min": -120, "max": -40}, "waterfall_auto_level_default_mode": true,
				"samp_rate": int(v.rate), "center_freq": int(v.center), "start_mod": mode, "start_freq": int(v.center) + off, "start_offset_freq": off,
				"initial_squelch_level": -150, "squelch_auto_margin": 10, "sdr_id": "nanny", "profile_id": "panadapter", "level_unit": v.unit(), "move": move})
			for _, k := range []string{"dial_frequencies", "bookmarks"} {
				l.value(k, []string{})
			}
			sent, why = v, ""
		case v.ok && (v.center != sent.center || v.rate != sent.rate || v.dbm != sent.dbm):
			l.middle(v.center)
			err = l.value("config", map[string]any{"samp_rate": int(v.rate), "center_freq": int(v.center), "level_unit": v.unit()})
			sent = v
		case v.ok:
			sent = v
		case !v.ok && v.why != "" && (v.why != why || sent.ok):
			err = l.value("sdr_error", v.why)
			sent, why = v, v.why
		}
		if v.ok && v.dial {
			if mode, off, ok := l.moveTo(v); ok { // only our own page knows "move"
				err = l.value("config", map[string]any{"start_mod": mode, "start_offset_freq": off, "move": true})
			}
		}
		if n != users {
			l.value("clients", n)
			users = n
		}
		if v.ok {
			err = l.value("smeter", math.Pow(10, math.Float64frombits(l.level.Load())/10))
		}
		if time.Since(at) > 10*time.Second {
			at = time.Now()
			err = l.c.write(9, nil)
		}
		for tick := false; !tick && err == nil; {
			select {
			case <-done:
				return
			case m := <-l.out:
				err = l.c.write(2, m)
			case <-t.C:
				tick = true
			}
		}
		if err != nil {
			return
		}
	}
}

func (v bridgeView) unit() string {
	if v.dbm {
		return "dBm"
	}
	return "dBFS"
}

// profiles are what OpenWebRX lets a listener choose from: the panadapter, or the bands if nobody else has the receiver.
func (v bridgeView) profiles() []any {
	l := []any{map[string]string{"id": "nanny|panadapter", "name": v.name}}
	for _, b := range owrxBands {
		if v.free && b.mid <= v.max {
			l = append(l, map[string]string{"id": "nanny|" + b.id, "name": v.name + " " + b.name})
		}
	}
	return l
}

// choose moves the receiver to a band, if the listeners may.
func (b *Bridge) choose(id string, l *listener) {
	for i := range owrxBands {
		if owrxBands[i].id != id {
			continue
		}
		b.mu.Lock()
		if b.view.ok && b.view.free {
			b.ask = &bandWish{&owrxBands[i], l}
		}
		b.mu.Unlock()
	}
}

// at notes where the client has been told to begin.
func (l *listener) at(mode string, off int, center float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.mid, l.hears = center, center+float64(off)
	o := owrxModeOf(mode)
	l.mod, l.off, l.p.Mode, l.p.Lo, l.p.Hi = mode, float64(off), o.rx, o.lo, o.hi
	l.apply()
}

// middle notes the new middle. A client either keeps its distance from it or sends one that keeps its frequency: neither is tuning.
func (l *listener) middle(center float64) {
	l.mu.Lock()
	l.mid = center
	l.mu.Unlock()
}

// moveTo is where the dial of a transceiver has gone, if the listener's own is elsewhere and he has not just turned it.
func (l *listener) moveTo(v bridgeView) (mode string, off int, ok bool) {
	mode, off = startAt(v)
	l.mu.Lock()
	ok = l.ours && (l.mod != mode || math.Abs(l.off-float64(off)) > directEar) && (!v.free || time.Since(l.movedAt) > ownSettle)
	l.mu.Unlock()
	if ok {
		l.at(mode, off, v.center)
	}
	return
}

// startAt is where a listener begins: at the slice selected in AetherSDR, if it is in sight.
func startAt(v bridgeView) (mode string, off int) {
	if o := v.freq - v.center; v.freq > 0 && math.Abs(o) < v.rate/2 {
		off = int(o)
	}
	switch v.mode {
	case "LSB", "DIGL":
		return "lsb", off
	case "CW":
		return "cw", off - 800
	case "AM":
		return "am", off
	case "SAM":
		return "sam", off
	case "FM", "NFM", "DFM":
		return "nfm", off
	}
	if v.mode == "" && v.center < 10e6 {
		return "lsb", off
	}
	return "usb", off
}

// command takes what the client says. Anything can come here.
func (l *listener) command(m []byte) {
	var j struct {
		Type, Action string
		Params       map[string]any
	}
	if json.Unmarshal(m, &j) != nil {
		return
	}
	num := func(k string) (float64, bool) {
		v, ok := j.Params[k].(float64)
		return v, ok && math.Abs(v) < 1e9
	}
	switch j.Type {
	case "selectprofile": // the bands, while no AetherSDR leads
		id, _ := j.Params["profile"].(string)
		l.b.choose(strings.TrimPrefix(id, "nanny|"), l)
	case "connectionproperties":
		// Making the filter takes longer than a packet of the radio lasts: here, not where all others wait for it.
		if v, ok := num("output_rate"); ok && v >= 8000 && v <= 48000 && int(v) != l.hz && time.Since(l.changed) > time.Second {
			res := dsp.NewResampler(math.Trunc(v))
			l.changed = time.Now()
			l.mu.Lock()
			l.hz, l.res = int(v), res
			l.mu.Unlock()
		}
	case "dspcontrol":
		l.mu.Lock()
		defer l.mu.Unlock()
		if j.Action == "start" {
			l.on = true
		}
		if len(j.Params) == 0 {
			return
		}
		mod, off := l.mod, l.off
		if id, ok := j.Params["mod"].(string); ok {
			if o := owrxModeOf(id); o != nil {
				l.mod = id
				l.p.Mode, l.p.Lo, l.p.Hi = o.rx, o.lo, o.hi
			}
		}
		lo, hi := l.p.Lo, l.p.Hi
		if v, ok := num("low_cut"); ok {
			lo = v
		}
		if v, ok := num("high_cut"); ok {
			hi = v
		}
		if lo < hi {
			l.p.Lo, l.p.Hi = lo, hi
		}
		if v, ok := num("offset_freq"); ok {
			l.off = v
		}
		hears := l.mid + l.off
		if l.mod != mod || l.off != off && math.Abs(hears-l.hears) > 1 {
			l.moved, l.movedAt = true, time.Now()
		}
		l.hears = hears
		if v, ok := num("squelch_level"); ok {
			l.p.Squelch, l.p.SqLevel = v > -150, v+140
		}
		l.apply()
	}
}

// apply hands the settings to the receiver, if there is one yet.
func (l *listener) apply() {
	if l.rx != nil {
		l.p.Freq = l.off
		l.rx.SetParams(l.p)
	}
}

// feed takes the next n samples of the radio, nil for silence. It is called by one goroutine, for all listeners.
func (l *listener) feed(from *tap, x []complex64, n int, rate, center float64, tx bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.moved, l.movedAt = false, time.Time{} // of no concern to a transceiver that may come next
	if !l.on {
		return
	}
	if l.rx == nil || l.rate != rate || l.src != from {
		l.rate, l.src = rate, from
		l.rx = dsp.NewIQReceiver(rate, from.cal, l.audio)
		l.rx.Pause = from.pause
		if l.b.s != nil {
			l.rx.Own = l.b.s.air.listen(&airTap{})
		}
		l.p.RF = center + l.off
		l.apply()
	} else if rf := center + l.off; rf != l.p.RF {
		l.p.RF = rf
		l.apply()
	}
	if x == nil || tx || math.Abs(l.off) > rate/2 {
		if len(l.zero) < n {
			l.zero = make([]complex64, n)
		}
		x = l.zero[:n]
	}
	l.rx.WriteIQ(x)
	l.level.Store(math.Float64bits(l.rx.SMeter()))
}

// audio is called by the receiver, within feed.
func (l *listener) audio(a []float32) {
	if len(l.out) > cap(l.out)-4 {
		return // the client does not read. Left out before the codec, the rest stays intact
	}
	l.pcm = l.res.Run(a, l.pcm)
	m := append(make([]byte, 0, len(l.pcm)/2+16), 2)
	i := 0
	for ; i+1 < len(l.pcm); i += 2 {
		if l.left == 0 {
			m = append(m, "SYNC"...)
			m = binary.LittleEndian.AppendUint16(m, uint16(l.codec.index))
			m = binary.LittleEndian.AppendUint16(m, uint16(l.codec.pred))
			l.left = 1001
		}
		l.left--
		m = append(m, l.codec.code(loud(l.pcm[i]))|l.codec.code(loud(l.pcm[i+1]))<<4)
	}
	l.pcm = l.pcm[:copy(l.pcm, l.pcm[i:])]
	if len(m) > 1 {
		l.out <- m // there is room: nobody else puts anything in
	}
}

func loud(v float32) int { return int(min(max(v*3*32767, -32767), 32767)) }

// look sends a row of the waterfall, unless the client lags behind.
func (l *listener) look(m []byte) {
	if len(l.out) < cap(l.out)/2 {
		l.out <- m
	}
}

// packSpectrum compresses a row: 0.01 dB as audio, after ten values for the codec to find the level.
func packSpectrum(row []float32) []byte {
	const pad = 10
	var c imaCodec
	val := func(i int) int { return int(min(max(row[max(i-pad, 0)]*100, -32767), 32767)) }
	m := append(make([]byte, 0, 1+(len(row)+pad)/2), 1)
	for i := 0; i+1 < len(row)+pad; i += 2 {
		m = append(m, c.code(val(i))|c.code(val(i+1))<<4)
	}
	return m
}

// code is the way back of nibble: the step that comes nearest to v.
func (c *imaCodec) code(v int) (n byte) {
	d, s := v-c.pred, c.step
	if d < 0 {
		n, d = 8, -d
	}
	for b := byte(4); b > 0; b >>= 1 {
		if d >= s {
			n |= b
			d -= s
		}
		s >>= 1
	}
	c.nibble(n)
	return n
}
