package flex

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"rx888flex/dsp"
)

// Remote is a KiwiSDR or Web-888 on the internet, used as a receive antenna. It
// is a Direct receiver whose "radio" has no transmitter and no knobs: it follows
// the slice that Server.leader names.
//
// Every connection takes one of the few places its operator offers. So there is
// one only while a slice listens, and none at all where the operator has closed
// the receiver to other programs (ext_api=0 in /status).
//
// Protocol facts: kiwiclient (kiwi/client.py) and AetherSDR (KiwiSdrClient.cpp,
// KiwiSdrProtocol.cpp).
type Remote struct {
	Name, URL string

	src *Source

	mu       sync.Mutex
	text     string    // for the user
	used     time.Time // when a slice last listened
	set      dsp.RxParams
	rit      float64
	tuned    bool
	level    float64
	levelAt  time.Time
	play     dsp.Stretcher
	line     []float32 // the last row of the waterfall, dBm
	lo, hi   float64
	lineAt   time.Time
	band     float64    // Hz the receiver covers, from offset on
	offset   float64    // Hz, for receivers behind a converter
	view     [2]float64 // what the panadapters show, Hz
	next     [2]float64 // the same for the period that began at nextAt
	nextAt   time.Time
	viewedAt time.Time
}

const (
	remotePitch   = 600 // Hz, where a CW carrier is put
	remoteHold    = 0.3 // s of audio held back
	remoteIdle    = 5 * time.Second
	remoteLook    = 2 * time.Minute // between two looks at /status
	remoteRetry   = time.Minute     // after a refusal; doubled up to remoteRetries times
	remoteRetries = 4
	remoteAgent   = "SDR-Nanny"
	maxRemotes    = 8
)

var remoteName = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{0,15}$`)

// ParseRemotes reads the setting "kiwi": NAME@address, …; without a name the
// receivers are called KIWI1, KIWI2, …
func ParseRemotes(list string, taken ...string) (l []*Remote, err error) {
	seen := map[string]bool{noTX: true}
	for _, t := range taken {
		seen[t] = true
	}
	for _, e := range strings.Split(list, ",") {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		name, addr, ok := strings.Cut(e, "@")
		if !ok {
			name, addr = fmt.Sprintf("KIWI%d", len(l)+1), e
		}
		name = strings.ToUpper(strings.TrimSpace(name))
		if !remoteName.MatchString(name) {
			return nil, fmt.Errorf("kiwi: %q ist kein Antennenname (bis 16 Zeichen: A-Z, 0-9, - und _)", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("kiwi: Der Antennenname %s ist schon vergeben", name)
		}
		seen[name] = true
		if addr = strings.TrimSpace(addr); !strings.Contains(addr, "://") {
			addr = "http://" + addr
		}
		u, e2 := url.Parse(addr)
		if e2 != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return nil, fmt.Errorf("kiwi: %q ist keine Adresse (Schreibweise: NAME@http://rechner:8073)", addr)
		}
		l = append(l, &Remote{Name: name, URL: u.Scheme + "://" + u.Host, text: "wird geprüft …", level: -140, band: 30e6})
	}
	if len(l) > maxRemotes {
		return nil, fmt.Errorf("kiwi: höchstens %d Empfänger", maxRemotes)
	}
	return l, nil
}

// AddRemote attaches the receiver before Run, as an antenna with k's name.
func (s *Server) AddRemote(k *Remote) *Source {
	t := &TRX{Name: k.Name, s: s, remote: true}
	t.SetRig(k)
	k.play.Target = remoteHold
	k.src = s.AddDirect(t, k)
	return k.src
}

// FrontEnd and Direct.

func (k *Remote) SetGain(float64) error { return nil }
func (k *Remote) NetGain() float64      { return 0 }
func (k *Remote) GainRange() (int, int) { return 0, 0 }
func (k *Remote) FullScaleDBm() float64 { return -65 } // as for the sound of a transceiver, see rig.IcomRX
func (k *Remote) State() string         { k.mu.Lock(); defer k.mu.Unlock(); return k.text }
func (k *Remote) MaxHz() float64        { k.mu.Lock(); defer k.mu.Unlock(); return k.offset + k.band }
func (k *Remote) Span() float64         { k.mu.Lock(); defer k.mu.Unlock(); return min(k.band, maxPan) }
func (k *Remote) Pitch() float64        { return remotePitch }

func (k *Remote) Level() float64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	if time.Since(k.levelAt) > 2*time.Second {
		return -140
	}
	return k.level
}

// Spectrum draws the last row, and notes what the panadapters want to see.
func (k *Remote) Spectrum(c, span float64, out []float32) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := time.Now()
	lo, hi := c-span/2, c+span/2
	if now.Sub(k.nextAt) > 400*time.Millisecond { // several panadapters share one waterfall
		k.view, k.next, k.nextAt = k.next, [2]float64{lo, hi}, now
		if now.Sub(k.viewedAt) > time.Second {
			k.view = k.next
		}
	} else {
		k.next = [2]float64{min(k.next[0], lo), max(k.next[1], hi)}
	}
	k.view = [2]float64{min(k.view[0], lo), max(k.view[1], hi)}
	k.viewedAt = now
	if now.Sub(k.lineAt) > 3*time.Second {
		for i := range out {
			out[i] = -200
		}
		return
	}
	dsp.Plot(len(k.line), func(i int) float64 { return float64(k.line[i]) }, k.lo, k.hi, c, span, out)
}

// Rig: there is nothing to key, and nothing to turn by hand.

func (k *Remote) PTT(bool) bool   { return false }
func (k *Remote) Key(bool) bool   { return false }
func (k *Remote) Online() bool    { return k.src.online() }
func (k *Remote) Power() int      { return 0 }
func (k *Remote) SetPower(int)    {}
func (k *Remote) Hints() []string { return nil }

func (k *Remote) Dial() (float64, string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.set.Freq, k.set.Mode, k.tuned
}

// Follow is not used: Listen also brings the filter.
func (k *Remote) Follow(float64, string) {}

// Listen takes the settings of the slice that leads.
func (k *Remote) Listen(p dsp.RxParams, rit float64) {
	k.mu.Lock()
	k.set, k.rit, k.tuned, k.used = p, rit, true, time.Now()
	k.mu.Unlock()
}

func (k *Remote) wanted() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return time.Since(k.used) < remoteIdle
}

func (k *Remote) say(f string, a ...any) {
	t := fmt.Sprintf(f, a...)
	k.mu.Lock()
	old := k.text
	k.text = t
	k.mu.Unlock()
	if t != old {
		log.Printf("[%s] %s", k.Name, t)
	}
}

// connected is the state while listening, with a hint where nothing can be heard.
func (k *Remote) connected() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if hz := k.set.Freq; hz < k.offset || hz > k.offset+k.band {
		return fmt.Sprintf("verbunden, hört aber nur von %.0f bis %.0f MHz", k.offset/1e6, (k.offset+k.band)/1e6)
	}
	return "verbunden"
}

// command is the line that tunes the receiver.
func (k *Remote) command() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return kiwiTune(k.set, k.rit-k.offset)
}

// kiwiTune translates a slice. "freq" is the zero-beat frequency and the cuts
// are relative to it. dsp.heard is the other end of this.
func kiwiTune(p dsp.RxParams, shift float64) string {
	mod, hz, lo, hi := "usb", p.Freq+shift, p.Lo, p.Hi
	switch p.Mode {
	case "LSB", "DIGL":
		mod = "lsb"
	case "CW":
		mod, hz, lo, hi = "cw", hz-remotePitch, lo+remotePitch, hi+remotePitch
	case "RTTY": // the dial is the mark, heard on lower sideband
		mod, hz, lo, hi = "lsb", hz+p.Mark, lo-p.Mark, hi-p.Mark
	case "AM":
		mod = "am"
	case "SAM":
		mod = "sam"
	case "FM", "NFM", "DFM":
		mod, lo, hi = "nbfm", max(lo, -6000), min(hi, 6000)
	}
	hz = max(hz, 0) // below a converter
	return fmt.Sprintf("SET mod=%s low_cut=%.0f high_cut=%.0f freq=%.3f", mod, lo, hi, hz/1000)
}

// errRemote is a refusal by the receiver: asking again at once would be rude.
type errRemote string

func (e errRemote) Error() string { return string(e) }

// Coming back at once would get round these two limits of the operator.
const (
	errIdle  = errRemote("hat die Verbindung wegen Untätigkeit beendet")
	errQuota = errRemote("die tägliche Hörzeit ist aufgebraucht")
)

// rest is the time to stay away after an error, refused times in a row.
func rest(err error, refused int) time.Duration {
	switch {
	case errors.Is(err, errIdle):
		return 30 * time.Minute
	case errors.Is(err, errQuota):
		return 6 * time.Hour
	}
	return remoteRetry << min(refused, remoteRetries)
}

var remoteHTTP = &http.Client{Timeout: 10 * time.Second}

// plain says in few German words what the network reports; other errors stay.
func plain(err error) error {
	var (
		dns     *net.DNSError
		op      *net.OpError
		timeout interface{ Timeout() bool }
	)
	switch {
	case errors.As(err, &dns):
		return errors.New("Name nicht gefunden")
	case errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("keine Antwort")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errors.New("von der Gegenseite getrennt")
	case errors.As(err, &op):
		return errors.New("keine Verbindung")
	}
	return err
}

// look asks for /status. It returns where the receiver really is (its address
// may be redirected) and whether it is a Web-888.
func (k *Remote) look() (base string, web888 bool, err error) {
	r, err := http.NewRequest("GET", k.URL+"/status", nil)
	if err != nil {
		return "", false, err
	}
	r.Header.Set("User-Agent", remoteAgent)
	a, err := remoteHTTP.Do(r)
	if err != nil {
		return "", false, fmt.Errorf("nicht erreichbar: %w", plain(err))
	}
	defer a.Body.Close()
	if a.StatusCode != 200 {
		return "", false, fmt.Errorf("nicht erreichbar (HTTP %d)", a.StatusCode)
	}
	v := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(a.Body, 64<<10))
	for sc.Scan() {
		if key, x, ok := strings.Cut(sc.Text(), "="); ok {
			v[key] = strings.TrimSpace(x)
		}
	}
	n := func(key string) int { i, _ := strconv.Atoi(v[key]); return i }
	// "bands=0-64000000": known before the first visit. With a converter it is not a width.
	if a, b, _ := strings.Cut(v["bands"], "-"); a == "0" {
		if hi, err := strconv.ParseFloat(b, 64); err == nil && hi >= 1e6 && hi <= 200e6 {
			k.mu.Lock()
			k.band = hi
			k.mu.Unlock()
		}
	}
	switch {
	case v["users_max"] == "":
		err = errRemote("dort antwortet kein KiwiSDR oder Web-888")
	case v["offline"] == "yes" || v["status"] == "offline":
		err = errRemote("vom Betreiber abgeschaltet")
	case v["ext_api"] == "0":
		err = errRemote("der Betreiber erlaubt nur den Browser")
	case n("users") >= n("users_max"):
		err = errRemote(fmt.Sprintf("belegt (%s von %s Plätzen)", v["users"], v["users_max"]))
	}
	return a.Request.URL.Scheme + "://" + a.Request.URL.Host, strings.HasPrefix(v["sw_version"], "Web888"), err
}

// Run keeps the receiver available until stop closes.
func (k *Remote) Run(stop <-chan struct{}) {
	pause := func(d time.Duration) bool {
		select {
		case <-stop:
			return false
		case <-time.After(d):
			return true
		}
	}
	refused, broken := 0, 0
	for {
		base, web888, err := k.look()
		if err == nil {
			k.src.SetOnline(true)
			k.say("frei, verbindet beim Zuhören")
			for t := time.Now(); !k.wanted() && time.Since(t) < remoteLook; {
				if !pause(100 * time.Millisecond) {
					return
				}
			}
			if !k.wanted() {
				continue
			}
			began := time.Now()
			if err = k.session(base, web888, stop); time.Since(began) > time.Minute {
				refused, broken = 0, 0
			}
			select {
			case <-stop:
				return
			default:
			}
			if err == nil {
				continue
			}
		}
		// A short break in the line is no reason to send the slices elsewhere.
		var no errRemote
		if broken++; !errors.As(err, &no) && broken <= 3 && k.src.online() {
			k.say("Verbindung unterbrochen: %v", plain(err))
			if !pause(2 * time.Second) {
				return
			}
			continue
		}
		wait := rest(err, refused)
		if t := plain(err).Error(); wait > remoteRetry<<remoteRetries {
			k.say("%s; neuer Versuch um %s", t, time.Now().Add(wait).Format("15:04"))
		} else {
			k.say("%s", t)
		}
		k.src.SetOnline(false)
		broken = 0
		if !pause(wait) {
			return
		}
		refused++
	}
}

// session is one visit. It returns nil once nobody listens any more.
func (k *Remote) session(base string, web888 bool, stop <-chan struct{}) error {
	path := "/ws/kiwi/"
	if web888 {
		path = "/kiwi/"
	}
	path = base + path + strconv.FormatInt(time.Now().UnixMilli(), 10)
	k.say("verbindet …")
	c, err := wsDial(path + "/SND")
	if err != nil {
		return err
	}
	defer c.c.Close()
	hello(c)
	c.write(1, []byte("SET compression=0"))

	ended := make(chan error, 1)
	ready := make(chan struct{})
	go func() { ended <- k.sound(c, ready) }()
	done := make(chan struct{})
	defer close(done)

	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	var last string
	var alive time.Time
	picture := false
	began := time.Now()
	for {
		select {
		case <-stop:
			return nil
		case err := <-ended:
			return err
		case <-ready:
			ready = nil
			k.say("verbunden")
			for _, m := range []string{"SET squelch=0 max=0", "SET genattn=0", "SET gen=0 mix=-1",
				"SET agc=1 hang=0 thresh=-100 slope=6 decay=1000 manGain=50"} {
				c.write(1, []byte(m))
			}
		case <-t.C:
		}
		if !k.wanted() {
			return nil
		}
		if time.Since(alive) > 5*time.Second {
			alive = time.Now()
			if err := c.write(1, []byte("SET keepalive")); err != nil {
				return err
			}
		}
		if ready != nil { // not there yet
			if time.Since(began) > 15*time.Second {
				return errRemote("antwortet nicht")
			}
			continue
		}
		if m := k.command(); m != last {
			last = m
			if err := c.write(1, []byte(m)); err != nil {
				return err
			}
		}
		k.say("%s", k.connected())
		if !picture && k.watched() {
			picture = true
			go k.pictures(path+"/W/F", done)
		}
	}
}

func hello(c *wsConn) {
	c.write(1, []byte("SET auth t=kiwi p=#"))
	c.write(1, []byte("SET ident_user="+remoteAgent))
}

// kiwiFields calls f for every "name=value" of a MSG.
func kiwiFields(m []byte, f func(name, value string) error) error {
	for _, t := range strings.Fields(string(m[3:])) {
		name, v, _ := strings.Cut(t, "=")
		if err := f(name, v); err != nil {
			return err
		}
	}
	return nil
}

// common handles what both connections may hear.
func (k *Remote) common(name, v string) error {
	n, _ := strconv.ParseFloat(v, 64)
	switch name {
	case "too_busy":
		return errRemote("belegt")
	case "badp":
		switch v {
		case "0":
		case "5":
			return errRemote("erlaubt nur eine Verbindung je Internetanschluss")
		default:
			return errRemote("verlangt ein Kennwort, oder alle freien Plätze sind belegt")
		}
	case "down":
		return errRemote("vom Betreiber abgeschaltet")
	case "ip_limit":
		return errQuota
	case "inactivity_timeout":
		return errIdle
	case "redirect":
		return errRemote("verweist auf eine andere Adresse")
	case "bandwidth":
		if n >= 1e6 && n <= 200e6 {
			k.mu.Lock()
			k.band = n
			k.mu.Unlock()
		}
	case "freq_offset": // kHz
		if !math.IsNaN(n) && n >= 0 && n < 1e8 {
			k.mu.Lock()
			k.offset = n * 1000
			k.mu.Unlock()
		}
	}
	return nil
}

func (k *Remote) sound(c *wsConn, ready chan<- struct{}) error {
	open := false
	for {
		m, err := c.read(15 * time.Second)
		if err != nil {
			return err
		}
		if len(m) < 4 {
			continue
		}
		switch string(m[:3]) {
		case "MSG":
			err := kiwiFields(m, func(name, v string) error {
				switch name {
				case "audio_rate":
					if r, err := strconv.Atoi(v); err == nil {
						c.write(1, []byte(fmt.Sprintf("SET AR OK in=%d out=%d", r, dsp.AudioRate)))
					}
				case "sample_rate":
					r, err := strconv.ParseFloat(v, 64)
					if err != nil || !(r >= 6000 && r <= 100000) {
						return errRemote("meldet eine unbrauchbare Abtastrate")
					}
					k.mu.Lock()
					k.play.SetRate(r)
					k.mu.Unlock()
					if !open {
						open = true
						close(ready)
					}
				}
				return k.common(name, v)
			})
			if err != nil {
				return err
			}
		case "SND": // flags, sequence number, S-meter, samples
			const stereo, compressed, little = 0x08, 0x10, 0x80
			if len(m) < 12 || m[3]&(stereo|compressed) != 0 {
				continue
			}
			var order binary.ByteOrder = binary.BigEndian
			if m[3]&little != 0 {
				order = binary.LittleEndian
			}
			x := make([]float32, (len(m)-10)/2)
			for i := range x {
				x[i] = float32(int16(order.Uint16(m[10+2*i:]))) / 32768
			}
			k.mu.Lock()
			k.level, k.levelAt = float64(binary.BigEndian.Uint16(m[8:]))/10-127, time.Now()
			k.play.Push(x)
			k.mu.Unlock()
		}
	}
}

func (k *Remote) watched() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return time.Since(k.viewedAt) < 2*time.Second
}

// pictures runs the waterfall beside the audio. Receivers have fewer places for
// it, so failing here must not end the audio.
func (k *Remote) pictures(url string, done <-chan struct{}) {
	for wait := 3 * time.Second; ; wait = min(2*wait, 30*time.Second) {
		err := k.waterfall(url, done)
		select {
		case <-done:
			return
		default:
		}
		if err != nil {
			log.Printf("[%s] kein Wasserfall: %v", k.Name, plain(err))
		}
		var no errRemote
		if errors.As(err, &no) { // refused: not again during this visit
			return
		}
		select {
		case <-done:
			return
		case <-time.After(wait):
		}
	}
}

func (k *Remote) waterfall(url string, done <-chan struct{}) error {
	c, err := wsDial(url)
	if err != nil {
		return err
	}
	defer c.c.Close()
	hello(c)
	var mu sync.Mutex
	zoomMax, cal, last := kiwiZoomMax, 0.0, ""
	over := make(chan struct{})
	defer close(over)
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		var alive time.Time
		for {
			select {
			case <-done:
				c.c.Close()
				return
			case <-over:
				return
			case <-t.C:
			}
			if time.Since(alive) > 5*time.Second {
				alive = time.Now()
				c.write(1, []byte("SET keepalive"))
			}
			mu.Lock()
			zm := zoomMax
			l := last
			mu.Unlock()
			if m := k.zoom(zm); m != l && l != "" {
				mu.Lock()
				last = m
				mu.Unlock()
				c.write(1, []byte(m))
			}
		}
	}()
	begin := func() {
		m := k.zoom(zoomMax)
		mu.Lock()
		last = m
		mu.Unlock()
		for _, m := range []string{"SET wf_comp=0", "SET send_dB=1", m, "SET maxdb=0 mindb=-160", "SET interp=13", "SET window_func=2", "SET wf_speed=3"} {
			c.write(1, []byte(m))
		}
	}
	begin()
	for {
		m, err := c.read(30 * time.Second)
		if err != nil {
			return err
		}
		if len(m) < 4 {
			continue
		}
		switch string(m[:3]) {
		case "MSG":
			again := false
			err := kiwiFields(m, func(name, v string) error {
				switch name {
				case "zoom_max":
					if z, err := strconv.Atoi(v); err == nil && z >= 1 && z <= 20 {
						mu.Lock()
						zoomMax = z
						mu.Unlock()
					}
				case "wf_cal":
					if v, err := strconv.ParseFloat(v, 64); err == nil && math.Abs(v) < 100 {
						cal = v
					}
				case "wf_setup":
					again = true // a Web-888 forgets what came before this
				}
				return k.common(name, v)
			})
			if err != nil {
				return err
			}
			if again {
				begin()
			}
		case "W/F": // start of the row, its zoom, sequence number, one byte per point
			if len(m) != 16+kiwiBins {
				continue
			}
			z := int(binary.LittleEndian.Uint16(m[8:]))
			if z > zoomMax {
				continue
			}
			at := float64(binary.LittleEndian.Uint32(m[4:])) / float64(uint(kiwiBins)<<zoomMax)
			l := make([]float32, kiwiBins)
			for i, b := range m[16:] {
				l[i] = float32(float64(b) - 255 + cal)
			}
			k.mu.Lock()
			k.lo = k.offset + at*k.band
			k.hi = k.lo + k.band/float64(uint(1)<<z)
			k.line, k.lineAt = l, time.Now()
			k.mu.Unlock()
		}
	}
}

// zoom is the command for the narrowest row that shows all panadapters.
func (k *Remote) zoom(zoomMax int) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	full := float64(uint(kiwiBins) << zoomMax)
	lo := min(max((k.view[0]-k.offset)/k.band, 0), 1)
	hi := min(max((k.view[1]-k.offset)/k.band, lo), 1)
	z := 0
	for z < zoomMax && (hi-lo)*float64(uint(2)<<z) <= 1 {
		z++
	}
	w := 1 / float64(uint(1)<<z)
	start := min(max((lo+hi-w)/2, 0), 1-w)
	return fmt.Sprintf("SET zoom=%d start=%.0f", z, math.Round(start*full))
}

// Pull is the clocked end of the audio.
func (k *Remote) Pull(out []float32) { k.mu.Lock(); k.play.Pull(out); k.mu.Unlock() }
