package flex

import (
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"rx888flex/dsp"
)

// A second face of the same receiver: the WebSocket protocol of a KiwiSDR or
// Web-888. AetherSDR treats such a receiver as an extra "RX antenna" that any
// slice can select, next to a real FlexRadio in the same window. So this is how
// slices of our receivers and of a FlexRadio mix. Every receiver with samples has
// a face of its own on its own port. One that sees only a window of the bands says
// it covers all of them and moves the window to whom listens; the rest of the
// waterfall stays empty.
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

// guest is a listener on the Web-888 side; for the window of a tuner it counts like a slice.
type guest struct {
	rx   *dsp.Receiver
	p    dsp.RxParams // Freq is the radio frequency
	at   time.Time    // of the last tuning
	told bool         // the transceiver has heard of it, see follower
	port bool         // on the OpenWebRX port: Bridge moves the radio, and only when such a listener really tunes
}

// follower is the listener a transceiver follows while no slice needs it: who tuned last.
func (r *Source) follower() (best *guest) {
	for g := range r.guests {
		if !g.port && (best == nil || g.at.After(best.at)) {
			best = g
		}
	}
	return
}

// directTune turns the tuning of a Web-888 client, which knows CW as a sideband mode beside the carrier, into dial and mode.
func directTune(p dsp.RxParams, mod string) dsp.RxParams {
	switch mid := (p.Lo + p.Hi) / 2; {
	case mod == "lsb":
		p.Mode = "LSB"
	case strings.HasPrefix(mod, "cw") && mid > 0:
		p.Mode, p.Freq, p.Pitch = "CW", p.Freq+mid, mid
		p.Lo, p.Hi = p.Lo-mid, p.Hi-mid
	}
	return p
}

func (g *guest) tune(r *Source) {
	p := g.p
	p.RF, p.Freq = p.Freq, r.rel(p.Freq)
	if p.RF > r.maxHz() {
		p.Freq = r.FS // beyond the spectrum: silence, not the frequency before
	}
	g.rx.SetParams(p)
}

// kiwiSpan is the width of the bands from 0 Hz as told to clients.
func (r *Source) kiwiSpan() float64 {
	if r.tuner == nil && r.direct == nil {
		return r.FS / 2
	}
	return r.maxHz()
}

// SetWebPort tells the window where this receiver can be reached as a Web-888.
func (r *Source) SetWebPort(port int) { r.webPort.Store(int32(port)) }

// KiwiHandler serves /status and the SND and W/F streams.
func (r *Source) KiwiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		p := q.URL.Path
		switch {
		case p == "/status":
			n, _ := r.kiwi.users()
			st, off := "active", "no"
			if !r.online() {
				st, off = "offline", "yes"
			}
			name := r.s.cfg.Name
			if r.tuner != nil || r.direct != nil {
				name += " " + r.Name
			}
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprintf(w, "status=%s\noffline=%s\nname=%s\nsdr_hw=%s (rx888flex)\nusers=%d\nusers_max=%d\npreempt=0\n"+
				"bands=0-%.0f\nsw_version=rx888flex\nrx_chans=%d\nwf_chans=%d\nzoom_max=%d\nwf_fft_size=%d\naudio_rate=%d\n",
				st, off, name, r.Name, n, kiwiUsers, r.kiwiSpan(), kiwiUsers, kiwiUsers, kiwiZoomMax, kiwiBins, kiwiRate)
		case strings.HasSuffix(p, "/SND"), strings.HasSuffix(p, "/W/F"):
			c, err := wsUpgrade(w, q)
			if err != nil {
				return
			}
			defer c.c.Close()
			host, _, _ := net.SplitHostPort(q.RemoteAddr)
			if strings.HasSuffix(p, "/SND") {
				r.kiwiSound(c, host)
			} else {
				r.kiwiWaterfall(c)
			}
		default:
			http.NotFound(w, q)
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
func (r *Source) kiwiAuth(c *wsConn, wf bool, who string) (int, bool) {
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
	if !r.online() {
		kiwiMsg(c, "down=1")
		return 0, false
	}
	ch := r.kiwi.take(wf, who)
	if ch < 0 {
		kiwiMsg(c, "too_busy=%d", kiwiUsers)
		return 0, false
	}
	kiwiMsg(c, "badp=0")
	return ch, true
}

func (r *Source) kiwiSound(c *wsConn, who string) {
	ch, ok := r.kiwiAuth(c, false, who)
	if !ok {
		return
	}
	defer r.kiwi.free(false, ch)
	log.Printf("[kiwi] %s hört auf %s (Kanal %d)", who, r.Name, ch)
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

	g := &guest{p: dsp.RxParams{Mode: "USB", Lo: 100, Hi: 2900, AGC: "med", AGCT: 40, AGCOff: 50, SqLevel: 20}}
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
			binary.BigEndian.PutUint16(frame[8:], uint16(int16(min(max((g.rx.SMeter()+127)*10, 0), 32767))))
			seq++
			select {
			case out <- append([]byte(nil), frame...):
			default: // the client is not reading; drop rather than stall the radio
			}
			frame = frame[:10]
		}
	}
	defer func() {
		if g.rx != nil {
			r.s.mu.Lock()
			delete(r.guests, g)
			r.s.mu.Unlock()
			r.wb.Remove(g.rx.Ch)
		}
	}()

	kiwiMsg(c, "audio_init=0 audio_rate=%d", kiwiRate)
	kiwiMsg(c, "center_freq=%.0f bandwidth=%.0f", r.kiwiSpan()/2, r.kiwiSpan())
	p := g.p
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
		tuned := false
		switch {
		case strings.HasPrefix(string(m), "SET AR "):
			kiwiMsg(c, "sample_rate=%d.000000", kiwiRate)
			continue
		case kv["mod"] != "":
			hz, ok := num("freq")
			if hz *= 1000; !ok || hz <= 0 {
				continue
			}
			p.Freq, tuned = hz, true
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
			if r.direct != nil {
				p = directTune(p, kv["mod"])
			}
			r.kiwi.mu.Lock()
			r.kiwi.freqs[ch] = fmt.Sprintf("%.3f kHz %s", hz/1000, kv["mod"])
			r.kiwi.mu.Unlock()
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
		r.s.mu.Lock() // the window may move at the same time
		first := g.rx == nil
		if first {
			g.rx = dsp.NewReceiver(r.FS, &r.cal, audio)
			g.rx.Own = r.s.air.listen(&airTap{})
			r.guests[g] = true
		}
		g.p = p
		if tuned {
			g.at, g.told = time.Now(), false
		}
		if tuned && p.Freq <= r.maxHz() { // another control must not take the window back
			r.follow(p.Freq)
		}
		g.tune(r)
		r.s.mu.Unlock()
		if first {
			r.wb.Add(g.rx.Ch)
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

func (r *Source) kiwiWaterfall(c *wsConn) {
	ch, ok := r.kiwiAuth(c, true, "")
	if !ok {
		return
	}
	defer r.kiwi.free(true, ch)
	bw := r.kiwiSpan()
	hdr := fmt.Sprintf("wf_fft_size=%d wf_fps=20 wf_fps_max=20 zoom_max=%d rx_chans=%d wf_chans=%d wf_chans_real=%d rx_chan=%d center_freq=%.0f bandwidth=%.0f wf_setup",
		kiwiBins, kiwiZoomMax, kiwiUsers, kiwiUsers, kiwiUsers, ch, bw/2, bw)
	kiwiMsg(c, "%s", hdr)

	var mu sync.Mutex
	zoom, start, fps := 0, uint32(0), 20.0
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		z := dsp.NewZoomSpec(r.FS)
		r.wb.Add(z.Ch)
		defer r.wb.Remove(z.Ch)
		db := make([]float32, kiwiBins)
		frame := make([]byte, 16+kiwiBins)
		copy(frame, "W/F")
		seq, floor := uint32(0), byte(125) // -130 dBm until the first row
		var part []float32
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
			if f <= 0 || !r.online() {
				continue
			}
			span := bw / float64(uint(1)<<zm)
			center := float64(st)/float64(uint(kiwiBins)<<kiwiZoomMax)*bw + span/2
			base := 0.0
			a, b := 0, kiwiBins // the pixels that show something
			if r.tuner != nil {
				base = r.baseHz()
				px := func(hz float64) int { return int(min(max(math.Round(((hz-center)/span+.5)*kiwiBins), 0), kiwiBins)) }
				a, b = px(base+r.FS/4-r.show), px(base+r.FS/4+r.show)
			}
			at := center - base
			if r.direct != nil {
				for i := range db {
					db[i] = -200
				}
				// The request sets the width of the radio's scope: only ask for what it can show.
				if hz, _, ok := r.trx.rig.Dial(); ok && span <= 2*directSpan && math.Abs(center-hz) < span/2+directSpan {
					r.direct.Spectrum(center, span, db)
				}
				for a < b && db[a] < -199 {
					a++
				}
				for a < b && db[b-1] < -199 {
					b--
				}
			} else if a >= b {
				z.Idle()
			} else if span <= dsp.MaxZoomSpan(r.FS) && a <= kiwiBins/2 && b >= kiwiBins/2 {
				if !z.Render(at, span, db) {
					continue
				}
			} else {
				z.Idle()
				w := span / kiwiBins // only what there is: most of a row can be empty
				if !r.wide.render(at+(float64(a+b)/2-kiwiBins/2)*w, float64(b-a)*w, db[a:b], quit) {
					continue
				}
			}
			cal := r.calDB()
			if r.direct != nil {
				cal = 0 // these are dBm
			}
			row := frame[16:]
			for i := a; i < b; i++ {
				row[i] = byte(min(max(float64(db[i])+cal+255, 0), 255))
			}
			if b-a < kiwiBins {
				// The rest looks like noise: AetherSDR makes its colours from the middle of the row.
				if a < b {
					part = append(part[:0], db[a:b]...)
					slices.Sort(part)
					floor = byte(min(max(float64(part[len(part)/2])+cal+255, 0), 255))
				}
				for i := range row {
					if i < a || i >= b {
						row[i] = floor
					}
				}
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
		span := bw / float64(uint(1)<<zoom)
		center := float64(start)/float64(uint(kiwiBins)<<kiwiZoomMax)*bw + span/2
		mu.Unlock()
		if kv["zoom"] != "" {
			r.look(center, span)
		}
	}
}

// look moves the window to a waterfall, but never away from somebody who listens: clients ask for the whole range
// first and for the place of their slice later.
func (r *Source) look(hz, span float64) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.tuner == nil || span > 2*r.show || len(r.guests) > 0 {
		return
	}
	for _, l := range r.s.slices {
		if l.src == r {
			return
		}
	}
	for _, p := range r.s.pans {
		if p.src == r {
			return
		}
	}
	r.view(hz, span)
}
