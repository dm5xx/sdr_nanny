package flex

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rx888flex/dsp"
)

func TestParseRemotes(t *testing.T) {
	l, err := ParseRemotes(" varberg@http://a.example:8073/ , b.example ,", "RX888")
	if err != nil || len(l) != 2 || l[0].Name != "VARBERG" || l[0].URL != "http://a.example:8073" || l[1].Name != "KIWI2" || l[1].URL != "http://b.example" {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []string{"RX888@a.example", "A@b.example,a@c.example", "Å@b.example", "A@ftp://b", "A@", "KEINE@a.example",
		strings.Repeat("a.example,", 9), "X@http://user:pw@host"} {
		if _, err := ParseRemotes(bad, "RX888"); err == nil {
			t.Errorf("%q wird angenommen", bad)
		}
	}
}

func TestKiwiTune(t *testing.T) {
	for want, p := range map[string]dsp.RxParams{
		"SET mod=usb low_cut=100 high_cut=2900 freq=14074.000":  {Mode: "USB", Freq: 14.074e6, Lo: 100, Hi: 2900},
		"SET mod=lsb low_cut=-2900 high_cut=-100 freq=7100.000": {Mode: "LSB", Freq: 7.1e6, Lo: -2900, Hi: -100},
		"SET mod=cw low_cut=400 high_cut=800 freq=7029.400":     {Mode: "CW", Freq: 7.03e6, Lo: -200, Hi: 200},
		// the mark, on the dial, is heard at 2125 Hz
		"SET mod=lsb low_cut=-2410 high_cut=-2010 freq=14087.125": {Mode: "RTTY", Freq: 14.085e6, Mark: 2125, Lo: -285, Hi: 115},
		"SET mod=nbfm low_cut=-6000 high_cut=6000 freq=29600.000": {Mode: "FM", Freq: 29.6e6, Lo: -8000, Hi: 8000},
	} {
		if m := kiwiTune(p, 0); m != want {
			t.Errorf("%s: %s", p.Mode, m)
		}
	}
}

// fakeKiwi sends a tone of 1 kHz and a carrier on 7.1 MHz.
type fakeKiwi struct {
	mu     sync.Mutex
	got    []string
	conns  atomic.Int32
	visits atomic.Int32
	status atomic.Value // string
	refuse atomic.Value // string
}

func (f *fakeKiwi) said(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.got {
		if strings.HasPrefix(g, p) {
			return true
		}
	}
	return false
}

func (f *fakeKiwi) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/status" {
		fmt.Fprint(w, f.status.Load())
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/ws/kiwi/") {
		http.NotFound(w, r)
		return
	}
	c, err := wsUpgrade(w, r)
	if err != nil {
		return
	}
	defer c.c.Close()
	f.conns.Add(1)
	defer f.conns.Add(-1)
	f.visits.Add(1)
	if m, _ := f.refuse.Load().(string); m != "" {
		kiwiMsg(c, "%s", m)
		time.Sleep(200 * time.Millisecond)
		return
	}
	var zoom, start atomic.Uint32
	quit := make(chan struct{})
	defer close(quit)
	every := func(d time.Duration, f func()) {
		for {
			select {
			case <-quit:
				return
			case <-time.After(d):
				f()
			}
		}
	}
	if strings.HasSuffix(r.URL.Path, "/SND") {
		kiwiMsg(c, "center_freq=15000000 bandwidth=30000000 adc_clk_nom=66666600")
		kiwiMsg(c, "audio_init=0 audio_rate=12000")
	} else {
		kiwiMsg(c, "wf_fft_size=1024 zoom_max=14 wf_cal=-10 wf_setup")
		go every(40*time.Millisecond, func() {
			b := make([]byte, 16+1024)
			copy(b, "W/F")
			binary.LittleEndian.PutUint32(b[4:], start.Load())
			binary.LittleEndian.PutUint32(b[8:], zoom.Load())
			lo := float64(start.Load()) / (1024 << 14) * 30e6
			for i := range b[16:] {
				b[16+i] = 145 // -120 dBm after wf_cal
			}
			if k := int((7.1e6 - lo) / (30e6 / float64(uint(1)<<zoom.Load())) * 1024); k >= 0 && k < 1024 {
				b[16+k] = 205 // -60 dBm
			}
			c.write(2, b)
		})
	}
	n := 0
	for {
		m, err := c.read(20 * time.Second)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, string(m))
		f.mu.Unlock()
		kv, _ := kiwiSet(m)
		if strings.HasPrefix(string(m), "SET AR ") {
			kiwiMsg(c, "sample_rate=12000.000000")
			go every(42667*time.Microsecond, func() {
				b := make([]byte, 10+1024)
				copy(b, "SND")
				binary.BigEndian.PutUint16(b[8:], 540) // -73 dBm
				for i := range 512 {
					binary.BigEndian.PutUint16(b[10+2*i:], uint16(int16(8000*math.Sin(2*math.Pi*1000*float64(n)/12000))))
					n++
				}
				c.write(2, b)
			})
		}
		if z, err := strconv.Atoi(kv["zoom"]); err == nil {
			s, _ := strconv.Atoi(kv["start"])
			zoom.Store(uint32(z))
			start.Store(uint32(s))
		}
	}
}

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !f(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("wartet vergeblich: " + what)
		}
	}
}

const freeKiwi = "status=active\noffline=no\nusers=1\nusers_max=4\next_api=4\nsw_version=KiwiSDR_v1.902\n"

// TestRemote: a receiver on the internet as an antenna of the radio.
func TestRemote(t *testing.T) {
	t.Parallel()
	f := &fakeKiwi{}
	f.status.Store(freeKiwi)
	web := httptest.NewServer(f)
	defer web.Close()
	s := New(Config{Name: "T", Model: "FLEX-6700", MaxSlices: 4})
	s.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer s.udp.Close()
	rig := &dialRig{hz: 21e6, mode: "USB"}
	tr := s.AddTRX("FTDX10", true)
	tr.SetRig(rig)
	wide := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	wide.SetOnline(true)
	l, err := ParseRemotes("FERN@" + web.URL)
	if err != nil {
		t.Fatal(err)
	}
	k := l[0]
	d := s.AddRemote(k)
	stop, done := make(chan struct{}), make(chan struct{})
	go d.Play(k.Pull, stop)
	go func() { k.Run(stop); close(done) }()
	until(t, "Antenne erscheint", d.online)
	time.Sleep(300 * time.Millisecond)
	if f.visits.Load() != 0 {
		t.Fatal("belegt einen Platz, obwohl niemand zuhört")
	}
	if s.firstOnline() != wide || s.txAntennas(nil) != noTX || s.hf() != wide {
		t.Fatal("der ferne Empfänger drängt sich vor")
	}

	x := &session{s: s, dax: map[int]*daxStream{}, rxStream: 1, pitch: 600, out: make(chan string, 10000)}
	s.mu.Lock()
	s.sessions[x] = true
	tr.up = true
	s.pans[0] = &pan{sess: x, center: 7.1e6, span: 2e5, src: d, want: "FERN"}
	for _, ant := range []string{"RX888", "FERN", "FERN"} {
		if c, _, _ := x.slice([]string{"slice", "create", "freq=7.099", "mode=USB", "rxant=" + ant}); c != 0 {
			t.Fatalf("Slice: %x", c)
		}
	}
	tx, a, b := s.slices[0], s.slices[1], s.slices[2]
	s.mu.Unlock()
	if hz := freq(s, a); tx.trx != tr || hz != 7.099e6 {
		t.Fatalf("Slice beginnt auf %.0f", hz)
	}
	ticker := make(chan struct{})
	go func() { // housekeeping
		for {
			select {
			case <-ticker:
				return
			case <-time.After(200 * time.Millisecond):
				s.tickTRX()
			}
		}
	}()
	defer close(ticker)
	until(t, "Abstimmung", func() bool { return f.said("SET mod=usb low_cut=100 high_cut=2900 freq=7099.000") })
	loud := func(l *slice) (m float32) {
		s.audioMu.Lock()
		defer s.audioMu.Unlock()
		for _, v := range l.fifo {
			m = max(m, v)
		}
		l.fifo = nil
		return
	}
	until(t, "Ton", func() bool { return loud(a) > .05 })
	until(t, "S-Meter", func() bool { return math.Abs(a.rx.SMeter()+73) < 1 })
	db := make([]float32, 1000)
	width := func() float64 { k.mu.Lock(); defer k.mu.Unlock(); return k.hi - k.lo }
	until(t, "Spektrum", func() bool {
		k.Spectrum(7.1e6, 2e5, db)
		return math.Abs(float64(db[500]+60)) < 1 && math.Abs(float64(db[100]+120)) < 1 && width() < 5e5
	})
	if hz, _, _ := rig.Dial(); hz != 21e6 {
		t.Errorf("der FTDX10 wurde verstellt: %.0f", hz)
	}

	// One receiver, one frequency: the active slice is heard, the other is silent.
	s.mu.Lock()
	x.activate(b)
	x.slice([]string{"slice", "tune", "2", "7.050000"})
	s.mu.Unlock()
	until(t, "Wechsel", func() bool { return f.said("SET mod=usb low_cut=100 high_cut=2900 freq=7050.000") })
	loud(a)
	loud(b)
	until(t, "Ton des aktiven Slice", func() bool { return loud(b) > .05 })
	time.Sleep(200 * time.Millisecond)
	loud(a)
	time.Sleep(200 * time.Millisecond)
	if v := loud(a); v > .001 {
		t.Errorf("der andere Slice hört %.3f", v)
	}
	s.txOn.Store(true)
	time.Sleep(300 * time.Millisecond)
	loud(b)
	time.Sleep(200 * time.Millisecond)
	if v := loud(b); v > .001 {
		t.Errorf("beim Senden zu hören: %.3f", v)
	}
	s.txOn.Store(false)

	// Nobody listens: the place is given back.
	s.mu.Lock()
	a.use(wide)
	b.use(wide)
	s.mu.Unlock()
	until(t, "Verbindung endet", func() bool { return f.conns.Load() == 0 })
	if !d.online() {
		t.Error("die Antenne ist verschwunden")
	}
	close(stop)
	<-done
}

func freq(s *Server, l *slice) float64 { s.mu.Lock(); defer s.mu.Unlock(); return l.p.Freq }

// TestReturnKeepsDial: an antenna that comes back does not drag the transmitter to its upper end.
func TestReturnKeepsDial(t *testing.T) {
	s := New(Config{MaxSlices: 1})
	rig := &dialRig{hz: 14e6, mode: "USB"}
	tr := s.AddTRX("FTDX10", true)
	tr.SetRig(rig)
	wide := s.AddSource("RX888", 122.88e6, 0, testFE{}, 1)
	wide.SetOnline(true)
	list, _ := ParseRemotes("FERN@http://127.0.0.1:9")
	d := s.AddRemote(list[0])
	d.SetOnline(true)
	x := &session{s: s, dax: map[int]*daxStream{}, rxStream: 1, pitch: 600, out: make(chan string, 10000)}
	s.sessions[x] = true
	tr.up = true
	s.pans[0] = &pan{sess: x, center: 14e6, span: 2e5, src: d, want: "FERN"}
	x.slice([]string{"slice", "create", "freq=14", "mode=USB", "rxant=FERN"})
	l := s.slices[0]
	d.SetOnline(false)
	if l.src != wide {
		t.Fatal("weicht nicht aus")
	}
	if c, _, _ := x.slice([]string{"slice", "tune", "0", "50.150000"}); c != 0 || l.p.Freq != 50.15e6 {
		t.Fatalf("%x, %.0f", c, l.p.Freq)
	}
	s.pans[0].center = 50.15e6
	d.SetOnline(true)
	if s.pans[0].src != wide {
		t.Error("der Panadapter kehrt ohne den Slice zurück")
	}
	if hz, _, _ := rig.Dial(); l.src != wide || l.p.Freq != 50.15e6 || hz != 50.15e6 {
		t.Errorf("Slice auf %.0f, Gerät auf %.0f", l.p.Freq, hz)
	}
	// Its receiver fails: one that reaches the frequency is better than the wanted one.
	other := s.AddSource("ZWEI", 122.88e6, 0, testFE{}, 1)
	other.SetOnline(true)
	wide.SetOnline(false)
	if hz, _, _ := rig.Dial(); l.src != other || s.pans[0].src != other || hz != 50.15e6 {
		t.Errorf("weicht auf %s aus, Gerät auf %.0f", l.src.Name, hz)
	}
	s.pans[0].center = 7.1e6
	x.slice([]string{"slice", "tune", "0", "7.100000"})
	d.SetOnline(false)
	d.SetOnline(true)
	if l.src != d {
		t.Error("kehrt nicht zurück")
	}
}

func TestRest(t *testing.T) {
	if rest(errIdle, 0) < 20*time.Minute || rest(fmt.Errorf("x: %w", errQuota), 0) < time.Hour || rest(io.EOF, 0) != time.Minute || rest(io.EOF, 99) != 16*time.Minute {
		t.Error("kommt zu früh zurück")
	}
}

// TestPicturesRefused: sound without a waterfall, and only one attempt.
func TestPicturesRefused(t *testing.T) {
	t.Parallel()
	f := &fakeKiwi{}
	f.refuse.Store("too_busy=2")
	web := httptest.NewServer(f)
	defer web.Close()
	k := &Remote{Name: "X", band: 30e6}
	done := make(chan struct{})
	time.AfterFunc(6*time.Second, func() { close(done) })
	k.pictures(web.URL+"/ws/kiwi/1/W/F", done)
	if n := f.visits.Load(); n != 1 {
		t.Errorf("%d Versuche", n)
	}
}

func TestHugeHandshake(t *testing.T) {
	t.Parallel()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		b.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
		for i := range 200000 {
			if _, err := fmt.Fprintf(b, "X-%d: %s\r\n", i, strings.Repeat("x", 40)); err != nil {
				return
			}
		}
		b.WriteString("\r\n")
		b.Flush()
	}))
	defer web.Close()
	if _, err := wsDial(web.URL); err == nil {
		t.Error("nimmt 10 MB Kopfzeilen an")
	}
}

// TestRemoteRefused: no knocking where the operator does not want us.
func TestRemoteRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ status, refuse, text string }{
		"nur Browser": {strings.Replace(freeKiwi, "ext_api=4", "ext_api=0", 1), "", "nur den Browser"},
		"voll":        {strings.Replace(freeKiwi, "users=1", "users=4", 1), "", "belegt (4 von 4"},
		"fremd":       {"<html>", "", "kein KiwiSDR"},
		"Kennwort":    {freeKiwi, "badp=1", "Kennwort"},
		"zu viele":    {freeKiwi, "too_busy=4", "belegt"},
		"untätig":     {freeKiwi, "inactivity_timeout=30", "neuer Versuch um"},
		"Hörzeit":     {freeKiwi, "ip_limit=60", "neuer Versuch um"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fakeKiwi{}
			f.status.Store(c.status)
			f.refuse.Store(c.refuse)
			web := httptest.NewServer(f)
			defer web.Close()
			s := New(Config{MaxSlices: 1})
			l, _ := ParseRemotes(web.URL)
			k := l[0]
			d := s.AddRemote(k)
			k.Listen(dsp.RxParams{Freq: 7.1e6, Mode: "USB", Lo: 100, Hi: 2900}, 0)
			stop, done := make(chan struct{}), make(chan struct{})
			go func() { k.Run(stop); close(done) }()
			until(t, c.text, func() bool { return strings.Contains(k.State(), c.text) })
			for range 10 {
				k.Listen(dsp.RxParams{Freq: 7.1e6, Mode: "USB", Lo: 100, Hi: 2900}, 0)
				time.Sleep(100 * time.Millisecond)
			}
			if n := f.visits.Load(); d.online() || n > 1 || c.refuse == "" && n != 0 {
				t.Errorf("da: %v, %d Besuche", d.online(), n)
			}
			close(stop)
			<-done
		})
	}
}
