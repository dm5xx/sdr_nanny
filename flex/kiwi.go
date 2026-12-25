package flex

import (
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"rx888flex/dsp"
)

// A second face of the same receiver: the WebSocket protocol of a KiwiSDR or
// Web-888. AetherSDR treats such a receiver as an extra "RX antenna" that any
// slice can select, next to a real FlexRadio in the same window. So this is how
// RX888 slices and FlexRadio slices mix.
//
// Written against AetherSDR's client (KiwiSdrClient.cpp, KiwiSdrProtocol.cpp):
// stream names, handshake order and frame layouts are the ones it checks for.
const (
	kiwiUsers    = 8
	kiwiRate     = 12000
	kiwiZoomMax  = 14
	kiwiBins     = 1024
	kiwiSndFrame = 512 // samples; this exact frame size carries the S-meter
)

type kiwiState struct {
	mu    sync.Mutex
	snd   [kiwiUsers]string // remote address per audio channel
	wf    [kiwiUsers]bool
	freqs [kiwiUsers]string
}

func (k *kiwiState) take(wf bool, who string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	for i := range k.snd {
		if wf && !k.wf[i] {
			k.wf[i] = true
			return i
		}
		if !wf && k.snd[i] == "" {
			k.snd[i], k.freqs[i] = who, ""
			return i
		}
	}
	return -1
}

func (k *kiwiState) free(wf bool, i int) {
	k.mu.Lock()
	if wf {
		k.wf[i] = false
	} else {
		k.snd[i] = ""
	}
	k.mu.Unlock()
}

func (k *kiwiState) users() (n int, list []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for i, a := range k.snd {
		if a != "" {
			n++
			list = append(list, strings.TrimSpace(a+" (als Web-888) "+k.freqs[i]))
		}
	}
	return
}

// KiwiHandler serves /status and the SND and W/F streams.
func (s *Server) KiwiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/status":
			n, _ := s.kiwi.users()
			st, off := "active", "no"
			if !s.hf().online() {
				st, off = "offline", "yes"
			}
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprintf(w, "status=%s\noffline=%s\nname=%s\nsdr_hw=RX888 mk2 (rx888flex)\nusers=%d\nusers_max=%d\npreempt=0\n"+
				"bands=0-%.0f\nsw_version=rx888flex\nrx_chans=%d\nwf_chans=%d\nzoom_max=%d\nwf_fft_size=%d\naudio_rate=%d\n",
				st, off, s.cfg.Name, n, kiwiUsers, s.hf().FS/2, kiwiUsers, kiwiUsers, kiwiZoomMax, kiwiBins, kiwiRate)
		case strings.HasSuffix(p, "/SND"), strings.HasSuffix(p, "/W/F"):
			c, err := wsUpgrade(w, r)
			if err != nil {
				return
			}
			defer c.c.Close()
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			if strings.HasSuffix(p, "/SND") {
				s.kiwiSound(c, host)
			} else {
				s.kiwiWaterfall(c)
			}
		default:
			http.NotFound(w, r)
		}
	})
}

func kiwiMsg(c *wsConn, f string, a ...any) error {
	return c.write(2, []byte("MSG "+fmt.Sprintf(f, a...)))
}

// kiwiSet parses "SET a=1 b=2" into its fields; ok is false for anything else.
func kiwiSet(m []byte) (map[string]string, bool) {
	f := strings.Fields(string(m))
	if len(f) < 2 || f[0] != "SET" {
		return nil, false
	}
	kv := map[string]string{}
	for _, t := range f[1:] {
		k, v, _ := strings.Cut(t, "=")
		kv[k] = v
	}
	return kv, true
}

// kiwiAuth waits for the client's auth line and admits it.
func (s *Server) kiwiAuth(c *wsConn, wf bool, who string) (int, bool) {
	for {
		m, err := c.read(10 * time.Second)
		if err != nil {
			return 0, false
		}
		if kv, ok := kiwiSet(m); ok {
			if _, auth := kv["auth"]; auth {
				break
			}
		}
	}
	if !s.hf().online() {
		kiwiMsg(c, "down=1")
		return 0, false
	}
	ch := s.kiwi.take(wf, who)
	if ch < 0 {
		kiwiMsg(c, "too_busy=%d", kiwiUsers)
		return 0, false
	}
	kiwiMsg(c, "badp=0")
	return ch, true
}

func (s *Server) kiwiSound(c *wsConn, who string) {
	ch, ok := s.kiwiAuth(c, false, who)
	if !ok {
		return
	}
	defer s.kiwi.free(false, ch)
	log.Printf("[kiwi] %s verbunden (Kanal %d)", who, ch)
	defer log.Printf("[kiwi] %s getrennt", who)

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

	var rx *dsp.Receiver
	var half halfBand
	frame := make([]byte, 10, 10+2*kiwiSndFrame)
	seq := uint32(0)
	audio := func(a []float32) { // on the DSP goroutine: must not block
		for i := 0; i+1 < len(a); i += 2 {
			v := half.step(a[i], a[i+1]) * 3 * 32767
			frame = binary.BigEndian.AppendUint16(frame, uint16(int16(min(max(v, -32767), 32767))))
			if len(frame) < cap(frame) {
				continue
			}
			copy(frame, "SND")
			frame[3] = 0
			binary.LittleEndian.PutUint32(frame[4:], seq)
			binary.BigEndian.PutUint16(frame[8:], uint16(int16(min(max((rx.SMeter()+127)*10, 0), 32767))))
			seq++
			select {
			case out <- append([]byte(nil), frame...):
			default: // the client is not reading; drop rather than stall the radio
			}
			frame = frame[:10]
		}
	}
	defer func() {
		if rx != nil {
			s.hf().wb.Remove(rx.Ch)
		}
	}()

	kiwiMsg(c, "audio_init=0 audio_rate=%d", kiwiRate)
	kiwiMsg(c, "center_freq=%.0f bandwidth=%.0f", s.hf().FS/4, s.hf().FS/2)
	p := dsp.RxParams{Mode: "USB", Lo: 100, Hi: 2900, AGC: "med", AGCT: 40, AGCOff: 50, SqLevel: 20}
	for {
		m, err := c.read(30 * time.Second) // the client sends a keepalive every few seconds
		if err != nil {
			return
		}
		kv, ok := kiwiSet(m)
		if !ok {
			continue
		}
		num := func(k string) (float64, bool) {
			v, err := strconv.ParseFloat(kv[k], 64)
			return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
		}
		switch {
		case strings.HasPrefix(string(m), "SET AR "):
			kiwiMsg(c, "sample_rate=%d.000000", kiwiRate)
			continue
		case kv["mod"] != "":
			hz, ok := num("freq")
			if hz *= 1000; !ok || hz < 0 || hz > s.hf().maxHz() {
				continue
			}
			p.Freq = hz
			lo, a := num("low_cut")
			hi, b := num("high_cut")
			if a && b && lo < hi {
				p.Lo, p.Hi = max(lo, -kiwiRate/2), min(hi, kiwiRate/2)
			}
			// "freq" is the zero-beat frequency and the cuts are relative to it, so
			// the sideband modes and CW are all the same demodulator here.
			switch kv["mod"] {
			case "am", "amn", "amw":
				p.Mode = "AM"
			case "sam", "sal", "sau", "sas", "qam":
				p.Mode = "SAM"
			case "nbfm", "nfm", "nnfm":
				p.Mode = "FM"
			default:
				p.Mode = "USB"
			}
			s.kiwi.mu.Lock()
			s.kiwi.freqs[ch] = fmt.Sprintf("%.3f kHz %s", hz/1000, kv["mod"])
			s.kiwi.mu.Unlock()
		case kv["agc"] != "":
			if kv["agc"] == "0" {
				p.AGC = "off"
				if g, ok := num("manGain"); ok {
					p.AGCOff = min(max(g, 0), 100)
				}
			} else {
				d, _ := num("decay")
				switch {
				case d <= 400:
					p.AGC = "fast"
				case d <= 1500:
					p.AGC = "med"
				default:
					p.AGC = "slow"
				}
				if t, ok := num("thresh"); ok { // dBm below which gain stops rising
					p.AGCT = min(max(-60-t, 0), 100)
				}
			}
		case kv["squelch"] != "":
			// Kiwi counts dB above its own noise estimate; here it is dB above
			// -120 dBm, which is close on a quiet band.
			n, _ := num("squelch")
			p.Squelch, p.SqLevel = n > 0, min(max(20+n, 0), 100)
		default:
			continue
		}
		if p.Freq == 0 {
			continue
		}
		if rx == nil {
			rx = dsp.NewReceiver(s.hf().FS, &s.hf().cal, audio)
			rx.SetParams(p)
			s.hf().wb.Add(rx.Ch)
		} else {
			rx.SetParams(p)
		}
	}
}

// halfBand halves the sample rate: 24 kHz in, 12 kHz out, flat to 5 kHz.
type halfBand struct {
	z [23]float32
}

var halfTaps = func() [23]float32 {
	var t [23]float32
	var sum float64
	for i := range t {
		x := float64(i - 11)
		v := .5
		if x != 0 {
			v = math.Sin(math.Pi*x/2) / (math.Pi * x)
		}
		v *= .54 + .46*math.Cos(math.Pi*x/11.5)
		t[i] = float32(v)
		sum += v
	}
	for i := range t {
		t[i] /= float32(sum)
	}
	return t
}()

func (h *halfBand) step(a, b float32) float32 {
	copy(h.z[:], h.z[2:])
	h.z[21], h.z[22] = a, b
	var s float32
	for i, t := range halfTaps {
		s += t * h.z[i]
	}
	return s
}

func (s *Server) kiwiWaterfall(c *wsConn) {
	ch, ok := s.kiwiAuth(c, true, "")
	if !ok {
		return
	}
	defer s.kiwi.free(true, ch)
	bw := s.hf().FS / 2
	hdr := fmt.Sprintf("wf_fft_size=%d wf_fps=20 wf_fps_max=20 zoom_max=%d rx_chans=%d wf_chans=%d wf_chans_real=%d rx_chan=%d center_freq=%.0f bandwidth=%.0f wf_setup",
		kiwiBins, kiwiZoomMax, kiwiUsers, kiwiUsers, kiwiUsers, ch, bw/2, bw)
	kiwiMsg(c, "%s", hdr)

	var mu sync.Mutex
	zoom, start, fps := 0, uint32(0), 20.0
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		z := dsp.NewZoomSpec(s.hf().FS)
		s.hf().wb.Add(z.Ch)
		defer s.hf().wb.Remove(z.Ch)
		db := make([]float32, kiwiBins)
		frame := make([]byte, 16+kiwiBins)
		copy(frame, "W/F")
		seq := uint32(0)
		for {
			mu.Lock()
			zm, st, f := zoom, start, fps
			mu.Unlock()
			d := time.Second
			if f > 0 {
				d = time.Duration(float64(time.Second) / f)
			}
			select {
			case <-quit:
				return
			case <-time.After(d):
			}
			if f <= 0 || !s.hf().online() {
				continue
			}
			span := bw / float64(uint(1)<<zm)
			center := float64(st)/float64(uint(kiwiBins)<<kiwiZoomMax)*bw + span/2
			if span <= dsp.MaxZoomSpan(s.hf().FS) {
				if !z.Render(center, span, db) {
					continue
				}
			} else {
				z.Idle()
				if !s.hf().wide.render(center, span, db, quit) {
					continue
				}
			}
			cal := s.hf().calDB()
			for i, v := range db {
				frame[16+i] = byte(min(max(float64(v)+cal+255, 0), 255))
			}
			frame[3] = byte(seq)
			binary.LittleEndian.PutUint32(frame[4:], st)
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
		if v, err := strconv.Atoi(kv["zoom"]); err == nil && kv["zoom"] != "" {
			zoom = min(max(v, 0), kiwiZoomMax)
			full := float64(uint(kiwiBins) << kiwiZoomMax)
			if st, err := strconv.ParseFloat(kv["start"], 64); err == nil {
				start = uint32(min(max(st, 0), full-1))
			} else if cf, err := strconv.ParseFloat(kv["cf"], 64); err == nil { // kHz
				start = uint32(min(max((cf*1000/bw-.5/float64(uint(1)<<zoom))*full, 0), full-1))
			}
		}
		if v, err := strconv.Atoi(kv["wf_speed"]); err == nil && kv["wf_speed"] != "" {
			fps = []float64{0, 1, 5, 13, 20}[min(max(v, 0), 4)]
		}
		mu.Unlock()
	}
}

// hf is the receiver behind the Web-888 interface: a client there expects all
// of shortwave at once.
func (s *Server) hf() *Source {
	for _, r := range s.sources {
		if r.tuner == nil && r.direct == nil {
			return r
		}
	}
	return nil
}

// HasKiwi reports whether there is such a receiver.
func (s *Server) HasKiwi() bool { return s.hf() != nil }
