package flex

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// OWRX presents a remote OpenWebRX receiver in the KiwiSDR/Web-888 protocol, so
// AetherSDR can use it like those: as an RX antenna for a slice.
//
// The OpenWebRX side follows its server and web client (owrx/connection.py,
// htdocs/openwebrx.js, htdocs/lib/AudioEngine.js). An OpenWebRX receiver only
// covers the band of the profile its operator selected; this gateway never
// switches profiles, because that would change the band for everyone there.
type OWRX struct {
	URL string // e.g. http://host:8073
	mu  sync.Mutex
	ses map[string]*owrxSess
}

func (g *OWRX) wsURL() string {
	u := strings.TrimRight(g.URL, "/")
	if !strings.Contains(u, "://") {
		u = "http://" + u
	}
	return u + "/ws/"
}

// owrxSess is one connection to the OpenWebRX server, shared by the audio and
// the waterfall socket of one AetherSDR receiver.
type owrxSess struct {
	c    *wsConn
	refs int
	dead chan struct{}

	mu       sync.Mutex
	center   float64
	rate     float64
	fftComp  string
	audComp  string
	fft      []float32 // dB, low to high
	fftN     int       // counts spectra
	audio    func([]int16)
	smeter   atomic.Uint64
	codec    imaCodec
	started  bool
	lastFreq float64
	lastSet  map[string]any
}

func (g *OWRX) get(key string) (*owrxSess, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s := g.ses[key]; s != nil {
		s.refs++
		return s, nil
	}
	c, err := wsDial(g.wsURL())
	if err != nil {
		return nil, err
	}
	s := &owrxSess{c: c, refs: 1, dead: make(chan struct{})}
	s.smeter.Store(math.Float64bits(-127))
	if g.ses == nil {
		g.ses = map[string]*owrxSess{}
	}
	g.ses[key] = s
	c.write(1, []byte("SERVER DE CLIENT client=rx888flex type=receiver"))
	s.sendJSON(map[string]any{"type": "connectionproperties", "params": map[string]any{"output_rate": kiwiRate, "hd_output_rate": 48000}})
	go func() {
		defer close(s.dead)
		defer c.c.Close()
		for {
			m, err := c.read(20 * time.Second)
			if err != nil {
				return
			}
			s.handle(m, c.text)
		}
	}()
	return s, nil
}

func (g *OWRX) put(key string, s *owrxSess) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s.refs--; s.refs == 0 {
		s.c.c.Close()
		if g.ses[key] == s {
			delete(g.ses, key)
		}
	}
}

func (s *owrxSess) sendJSON(v any) {
	b, _ := json.Marshal(v)
	s.c.write(1, b)
}

func (s *owrxSess) handle(m []byte, text bool) {
	if text {
		var j struct {
			Type  string
			Value json.RawMessage
		}
		if json.Unmarshal(m, &j) != nil {
			return // the "CLIENT DE SERVER" greeting
		}
		switch j.Type {
		case "config":
			var c struct {
				Center   *float64 `json:"center_freq"`
				Rate     *float64 `json:"samp_rate"`
				FFTComp  *string  `json:"fft_compression"`
				AudioCmp *string  `json:"audio_compression"`
			}
			if json.Unmarshal(j.Value, &c) != nil {
				return
			}
			s.mu.Lock()
			if c.Center != nil {
				s.center = *c.Center
			}
			if c.Rate != nil {
				s.rate = *c.Rate
			}
			if c.FFTComp != nil {
				s.fftComp = *c.FFTComp
			}
			if c.AudioCmp != nil {
				s.audComp = *c.AudioCmp
			}
			s.mu.Unlock()
			s.retune()
		case "smeter":
			var v float64
			if json.Unmarshal(j.Value, &v) == nil && v > 0 {
				s.smeter.Store(math.Float64bits(10 * math.Log10(v)))
			}
		}
		return
	}
	if len(m) < 2 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch p := m[1:]; m[0] {
	case 1: // spectrum
		var f []float32
		if s.fftComp == "adpcm" {
			var c imaCodec
			const pad = 10
			if 2*len(p) <= pad {
				return
			}
			f = make([]float32, 0, 2*len(p)-pad)
			for i, b := range p {
				for k, n := range [2]byte{b & 15, b >> 4} {
					if v := c.nibble(n); 2*i+k >= pad {
						f = append(f, float32(v)/100)
					}
				}
			}
		} else {
			f = make([]float32, len(p)/4)
			for i := range f {
				f[i] = math.Float32frombits(binary.LittleEndian.Uint32(p[4*i:]))
			}
		}
		s.fft, s.fftN = f, s.fftN+1
	case 2: // audio at the rate we asked for
		if s.audio == nil {
			return
		}
		var a []int16
		if s.audComp == "adpcm" {
			a = s.codec.withSync(p)
		} else {
			a = make([]int16, len(p)/2)
			for i := range a {
				a[i] = int16(binary.LittleEndian.Uint16(p[2*i:]))
			}
		}
		s.audio(a)
	}
}

// tune sends the demodulator settings; freq is the zero-beat frequency in Hz.
func (s *owrxSess) tune(freq float64, set map[string]any) {
	s.mu.Lock()
	s.lastFreq, s.lastSet = freq, set
	s.mu.Unlock()
	s.retune()
}

// retune (re)sends them relative to the profile's current centre, which the
// receiver's operator or another listener may change at any time.
func (s *owrxSess) retune() {
	s.mu.Lock()
	set, off, ok := s.lastSet, s.lastFreq-s.center, s.rate > 0 && s.lastSet != nil
	start := ok && !s.started
	s.started = s.started || ok
	s.mu.Unlock()
	if !ok {
		return
	}
	p := map[string]any{"offset_freq": math.Round(off), "squelch_level": -150, "secondary_mod": false}
	for k, v := range set {
		p[k] = v
	}
	s.sendJSON(map[string]any{"type": "dspcontrol", "params": p})
	if start {
		s.sendJSON(map[string]any{"type": "dspcontrol", "action": "start"})
	}
}

// band waits until the server has told us which band it is on.
func (s *owrxSess) band() (center, rate float64, ok bool) {
	for i := 0; i < 80; i++ {
		s.mu.Lock()
		center, rate = s.center, s.rate
		s.mu.Unlock()
		if rate > 0 {
			return center, rate, true
		}
		select {
		case <-s.dead:
			return 0, 0, false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return 0, 0, false
}

// imaCodec is OpenWebRX's IMA ADPCM decoder, including its habit of applying a
// new step size one sample late.
type imaCodec struct {
	index, pred, step int
	phase, synced     int
	buf               [4]byte
	bufN, count       int
}

var imaIndex = [16]int{-1, -1, -1, -1, 2, 4, 6, 8, -1, -1, -1, -1, 2, 4, 6, 8}
var imaStep = [89]int{7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31, 34, 37, 41, 45, 50, 55, 60, 66, 73, 80, 88, 97, 107, 118,
	130, 143, 157, 173, 190, 209, 230, 253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658, 724, 796, 876, 963, 1060, 1166, 1282, 1411, 1552,
	1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327, 3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635,
	13899, 15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767}

func (c *imaCodec) nibble(n byte) int16 {
	c.index = min(max(c.index+imaIndex[n], 0), 88)
	d := c.step >> 3
	if n&1 != 0 {
		d += c.step >> 2
	}
	if n&2 != 0 {
		d += c.step >> 1
	}
	if n&4 != 0 {
		d += c.step
	}
	if n&8 != 0 {
		d = -d
	}
	c.pred = min(max(c.pred+d, -32768), 32767)
	c.step = imaStep[c.index]
	return int16(c.pred)
}

// withSync decodes the audio stream, which restarts the codec from a "SYNC"
// marker every 1001 bytes.
func (c *imaCodec) withSync(data []byte) []int16 {
	out := make([]int16, 0, 2*len(data))
	for _, b := range data {
		switch c.phase {
		case 0:
			if b != "SYNC"[c.synced] {
				c.synced = 0
			} else if c.synced++; c.synced == 4 {
				c.bufN, c.phase = 0, 1
			}
		case 1:
			c.buf[c.bufN] = b
			if c.bufN++; c.bufN == 4 {
				c.index = int(int16(binary.LittleEndian.Uint16(c.buf[:])))
				c.pred = int(int16(binary.LittleEndian.Uint16(c.buf[2:])))
				c.index = min(max(c.index, 0), 88)
				c.count, c.phase = 1000, 2
			}
		case 2:
			out = append(out, c.nibble(b&15), c.nibble(b>>4))
			if c.count--; c.count < 0 {
				c.synced, c.phase = 0, 0
			}
		}
	}
	return out
}

// Handler serves the receiver the way a Web-888 would.
func (g *OWRX) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		snd, wf := strings.HasSuffix(p, "/SND"), strings.HasSuffix(p, "/W/F")
		switch {
		case p == "/status":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprintf(w, "status=active\noffline=no\nname=OpenWebRX %s\nsdr_hw=OpenWebRX (über rx888flex)\nusers=0\nusers_max=%d\npreempt=0\nsw_version=rx888flex\naudio_rate=%d\n",
				g.URL, kiwiUsers, kiwiRate)
		case snd || wf:
			c, err := wsUpgrade(w, r)
			if err != nil {
				return
			}
			defer c.c.Close()
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			key := host + strings.TrimSuffix(strings.TrimSuffix(p, "/SND"), "/W/F")
			for { // the client's auth line comes first
				m, err := c.read(10 * time.Second)
				if err != nil {
					return
				}
				if kv, ok := kiwiSet(m); ok {
					if _, auth := kv["auth"]; auth {
						break
					}
				}
			}
			s, err := g.get(key)
			if err != nil {
				log.Printf("[openwebrx] %s: %v", g.URL, err)
				kiwiMsg(c, "down=1")
				return
			}
			defer g.put(key, s)
			go func() { <-s.dead; c.c.Close() }()
			kiwiMsg(c, "badp=0")
			if _, _, ok := s.band(); !ok {
				kiwiMsg(c, "down=1")
				return
			}
			if snd {
				g.sound(c, s)
			} else {
				g.waterfall(c, s)
			}
		default:
			http.NotFound(w, r)
		}
	})
}

func (g *OWRX) sound(c *wsConn, s *owrxSess) {
	out := make(chan []byte, 32)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case b := <-out:
				if c.write(2, b) != nil {
					c.c.Close()
					return
				}
			case <-done:
				return
			}
		}
	}()
	frame := make([]byte, 10, 10+2*kiwiSndFrame)
	seq := uint32(0)
	s.mu.Lock()
	s.audio = func(a []int16) {
		for _, v := range a {
			frame = binary.BigEndian.AppendUint16(frame, uint16(v))
			if len(frame) < cap(frame) {
				continue
			}
			copy(frame, "SND\x00")
			binary.LittleEndian.PutUint32(frame[4:], seq)
			db := math.Float64frombits(s.smeter.Load()) // relative to full scale, not calibrated
			binary.BigEndian.PutUint16(frame[8:], uint16(int16(min(max((db+127)*10, 0), 32767))))
			seq++
			select {
			case out <- append([]byte(nil), frame...):
			default:
			}
			frame = frame[:10]
		}
	}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.audio = nil; s.mu.Unlock() }()

	center, rate, _ := s.band()
	kiwiMsg(c, "audio_init=0 audio_rate=%d", kiwiRate)
	kiwiMsg(c, "center_freq=%.0f bandwidth=%.0f", center, rate)
	for {
		m, err := c.read(30 * time.Second)
		if err != nil {
			return
		}
		kv, ok := kiwiSet(m)
		switch {
		case !ok:
		case strings.HasPrefix(string(m), "SET AR "):
			kiwiMsg(c, "sample_rate=%d.000000", kiwiRate)
		case kv["mod"] != "":
			khz, e1 := strconv.ParseFloat(kv["freq"], 64)
			lo, e2 := strconv.ParseFloat(kv["low_cut"], 64)
			hi, e3 := strconv.ParseFloat(kv["high_cut"], 64)
			if e1 != nil || e2 != nil || e3 != nil || math.IsNaN(khz+lo+hi) {
				continue
			}
			// Kiwi's cw is a sideband mode around a beat frequency, which is what
			// OpenWebRX calls usb; its own cw mode would shift the tone again.
			mod := map[string]string{"usb": "usb", "lsb": "lsb", "cw": "usb", "cwn": "usb", "am": "am", "amn": "am",
				"sam": "sam", "nbfm": "nfm", "nfm": "nfm", "nnfm": "nfm"}[kv["mod"]]
			if mod == "" {
				mod = "usb"
			}
			s.tune(khz*1000, map[string]any{"mod": mod, "low_cut": lo, "high_cut": hi})
		}
	}
}

func (g *OWRX) waterfall(c *wsConn, s *owrxSess) {
	var mu sync.Mutex
	zoom, start, on := 0, 0.0, true
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		frame := make([]byte, 16+kiwiBins)
		copy(frame, "W/F")
		seq, seen := uint32(0), 0
		var center, rate float64
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
			}
			s.mu.Lock()
			f, n, ce, ra := s.fft, s.fftN, s.center, s.rate
			s.mu.Unlock()
			if ce != center || ra != rate { // also the first time round
				center, rate = ce, ra
				kiwiMsg(c, "wf_fft_size=%d wf_fps=10 wf_fps_max=10 zoom_max=%d rx_chans=%d wf_chans=%d wf_chans_real=%d rx_chan=0 center_freq=%.0f bandwidth=%.0f wf_setup",
					kiwiBins, kiwiZoomMax, kiwiUsers, kiwiUsers, kiwiUsers, center, rate)
			}
			mu.Lock()
			zm, st, run := zoom, start, on
			mu.Unlock()
			if n == seen || len(f) == 0 || !run {
				continue
			}
			seen = n
			// The requested window, in spectrum bins.
			first := st / float64(uint(kiwiBins)<<kiwiZoomMax) * float64(len(f))
			step := float64(len(f)) / float64(uint(1)<<zm) / kiwiBins
			for i := 0; i < kiwiBins; i++ {
				a, b := int(first+float64(i)*step), int(first+float64(i+1)*step)
				v := float32(-255)
				for k := a; k <= b && k < len(f); k++ { // strongest bin: carriers survive zooming out
					if k >= 0 && (k < b || k == a) {
						v = max(v, f[k])
					}
				}
				frame[16+i] = byte(min(max(v+255, 0), 255))
			}
			frame[3] = byte(seq)
			binary.LittleEndian.PutUint32(frame[4:], uint32(st))
			binary.LittleEndian.PutUint32(frame[8:], uint32(zm))
			binary.LittleEndian.PutUint32(frame[12:], seq)
			seq++
			if c.write(2, frame) != nil {
				c.c.Close()
				return
			}
		}
	}()
	for {
		m, err := c.read(30 * time.Second)
		if err != nil {
			return
		}
		kv, ok := kiwiSet(m)
		if !ok {
			continue
		}
		mu.Lock()
		if v, err := strconv.Atoi(kv["zoom"]); err == nil {
			zoom = min(max(v, 0), kiwiZoomMax)
			if st, err := strconv.ParseFloat(kv["start"], 64); err == nil {
				start = min(max(st, 0), float64(uint(kiwiBins)<<kiwiZoomMax)-1)
			}
		}
		if v, err := strconv.Atoi(kv["wf_speed"]); err == nil {
			on = v > 0
		}
		mu.Unlock()
	}
}
