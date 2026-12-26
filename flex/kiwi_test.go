package flex

import (
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"rx888flex/dsp"
	"rx888flex/sim"
)

// faceClient is one socket of AetherSDR's Web-888 client.
func faceClient(t *testing.T, url, path string) *wsConn {
	t.Helper()
	c, err := wsDial(url + "/kiwi/1/" + path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.c.Close() })
	c.write(1, []byte("SET auth t=kiwi p=#"))
	return c
}

// frames hands binary frames of a kind to f until it returns true.
func frames(t *testing.T, c *wsConn, kind string, f func([]byte) bool) bool {
	t.Helper()
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
		m, err := c.read(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(string(m), kind) && f(m) {
			return true
		}
	}
	return false
}

// TestTunerAsWeb888: an Airspy sees 660 kHz; its face covers shortwave, follows the listener and keeps to it.
func TestTunerAsWeb888(t *testing.T) {
	s := New(Config{Name: "T", MaxSlices: 4})
	d := &sim.IQ{Rate: 768e3, Use: 300e3, Show: 330e3}
	r := s.AddSource("AIRSPYHF", 7.68e6, 0, d, 1)
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() { d.RunReal(7.68e6)(r.Sink, r.SetOnline, stop); close(ended) }()
	defer func() { close(stop); <-ended }()
	for i := 0; !r.online(); i++ {
		if i > 100 {
			t.Fatal("kein Empfang")
		}
		time.Sleep(20 * time.Millisecond)
	}
	h := httptest.NewServer(r.KiwiHandler())
	defer h.Close()
	q, err := http.Get(h.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(q.Body)
	q.Body.Close()
	if !strings.Contains(string(b), "status=active") || !strings.Contains(string(b), "name=T AIRSPYHF") || !strings.Contains(string(b), "bands=0-60000000") {
		t.Errorf("%s", b)
	}
	lo := func() float64 { s.mu.Lock(); defer s.mu.Unlock(); return r.lo() }

	snd := faceClient(t, h.URL, "SND")
	hear := func(khz float64, dbm float64) {
		t.Helper()
		snd.write(1, fmt.Appendf(nil, "SET mod=usb low_cut=100 high_cut=2900 freq=%.3f", khz))
		for i := 0; khz < 60000 && (lo() < khz*1e3-300e3 || lo() > khz*1e3+300e3); i++ { // both carriers are about as strong
			if i > 100 {
				t.Fatalf("%.0f kHz: Fenster bleibt bei %.0f", khz, lo())
			}
			time.Sleep(20 * time.Millisecond)
		}
		var got float64
		if !frames(t, snd, "SND", func(m []byte) bool {
			got = float64(binary.BigEndian.Uint16(m[8:]))/10 - 127
			return got > dbm-3 && got < dbm+3
		}) {
			t.Errorf("%.0f kHz: %.0f dBm statt %.0f, Fenster bei %.0f", khz, got, dbm, lo())
		}
	}
	hear(7073, -75)
	hear(14073, -73) // another band: the window goes along
	at := lo()

	wf := faceClient(t, h.URL, "W/F")
	const zoom, unit = 8, 60e6 / float64(kiwiBins<<kiwiZoomMax) // 234 kHz
	span := 60e6 / float64(1<<zoom)
	look := func(hz float64) { wf.write(1, fmt.Appendf(nil, "SET zoom=%d start=%.0f", zoom, (hz-span/2)/unit)) }
	row := func(z uint32, hz float64, ok func(bins []byte) bool) bool {
		start := uint32((hz-span/2)/unit + .5)
		return frames(t, wf, "W/F", func(m []byte) bool {
			st := binary.LittleEndian.Uint32(m[4:])
			return binary.LittleEndian.Uint32(m[8:]) == z && (z == 0 || st+2 > start && st < start+2) && ok(m[16:])
		})
	}
	// The first row shows everything: only the window has something, and it stays where it is.
	if !row(0, 0, func(b []byte) bool { return b[20] > 60 && b[20] == b[1000] && b[240] > b[20]+30 }) {
		t.Error("Übersicht falsch")
	}
	look(14.074e6)
	if !row(zoom, 14.074e6, func(b []byte) bool {
		best := 0
		for i, v := range b {
			if v > b[best] {
				best = i
			}
		}
		return best > 509 && best < 515 && int(b[best])-255 > -77 && int(b[best])-255 < -70
	}) {
		t.Error("Träger auf 14,074 MHz nicht in der Mitte")
	}
	look(7.1e6) // looking elsewhere does not take the receiver from whom listens
	if !row(zoom, 7.1e6, func(b []byte) bool { return b[0] > 60 && b[0] == b[512] && b[0] == b[1023] }) || lo() != at {
		t.Errorf("Fenster wandert zum Wasserfall: %.0f statt %.0f", lo(), at)
	}

	late := faceClient(t, h.URL, "SND") // the last one to tune has the window; other controls of the first do not take it back
	late.write(1, []byte("SET mod=usb low_cut=100 high_cut=2900 freq=7073.000"))
	for i := 0; lo() == at; i++ {
		if i > 100 {
			t.Fatal("folgt dem zweiten Hörer nicht")
		}
		time.Sleep(20 * time.Millisecond)
	}
	second := lo()
	snd.write(1, []byte("SET squelch=0 param=0.00"))
	snd.write(1, []byte("SET agc=1 hang=0 thresh=-100 slope=6 decay=1000 manGain=50"))
	time.Sleep(200 * time.Millisecond)
	if lo() != second {
		t.Error("Squelch oder AGC holt das Fenster zurück")
	}
	hear(14073, -73)
	hear(70000, -127) // beyond the receiver: silence instead of the frequency before
	if lo() != at {
		t.Error("das Fenster folgt über die Grenze des Empfängers")
	}

	late.c.Close()
	snd.c.Close()
	for i := 0; ; i++ {
		s.mu.Lock()
		n := len(r.guests)
		s.mu.Unlock()
		if n == 0 {
			break
		}
		if i > 100 {
			t.Fatal("der Hörer bleibt")
		}
		time.Sleep(20 * time.Millisecond)
	}
	look(7.15e6)
	if !row(zoom, 7.15e6, func(b []byte) bool { return int(b[512])-255 > -80 || int(b[511])-255 > -80 }) {
		t.Error("ohne Hörer folgt das Fenster dem Wasserfall nicht")
	}
}

// TestTransceiverAsWeb888: its dial follows who listens, as long as none of our slices has it.
func TestTransceiverAsWeb888(t *testing.T) {
	s, _, d, _, icom := directPair(t)
	h := httptest.NewServer(d.KiwiHandler())
	defer h.Close()
	tick := func() (float64, string) {
		s.tickTRX()
		hz, m, _ := icom.Dial()
		return hz, m
	}
	snd := faceClient(t, h.URL, "SND")
	for _, c := range []struct {
		set  string
		hz   float64
		mode string
	}{
		{"mod=lsb low_cut=-2900 high_cut=-100 freq=7090.000", 7.09e6, "LSB"},
		{"mod=usb low_cut=100 high_cut=2900 freq=14200.000", 14.2e6, "USB"},
		{"mod=cw low_cut=400 high_cut=800 freq=14019.400", 14.02e6, "CW"},
	} {
		snd.write(1, []byte("SET "+c.set))
		until(t, c.set, func() bool { hz, m := tick(); return hz == c.hz && m == c.mode })
	}
	level := func(want float64) bool {
		stop := make(chan struct{})
		defer close(stop)
		go d.Play(func(a []float32) { clear(a) }, stop)
		return frames(t, snd, "SND", func(m []byte) bool {
			got := float64(binary.BigEndian.Uint16(m[8:]))/10 - 127
			return got > want-3 && got < want+3
		})
	}
	if !level(-73) {
		t.Error("kein Signal vom Transceiver")
	}
	icom.Follow(21e6, "USB") // somebody turned the knob: the listener must not hear another frequency
	if !level(-127) {
		t.Error("hört neben seiner Frequenz")
	}

	s.mu.Lock()
	l := &slice{}
	d.trx.led = l // a slice has the radio
	g := d.follower()
	if g == nil || !g.told {
		t.Fatal("kein Hörer")
	}
	s.mu.Unlock()
	wf := faceClient(t, h.URL, "W/F")
	wf.write(1, []byte("SET zoom=9 cf=21000"))
	if !frames(t, wf, "W/F", func(m []byte) bool { return binary.LittleEndian.Uint32(m[8:]) == 9 && m[16] == 255 && m[1039] == 255 }) {
		t.Error("kein Wasserfall vom Transceiver") // the test's scope shows 0 dBm everywhere
	}
}

// TestListenerBefore: when the last to tune leaves, the transceiver goes back to the one before.
func TestListenerBefore(t *testing.T) {
	s, _, d, _, icom := directPair(t)
	a := &guest{p: dsp.RxParams{Freq: 7.1e6, Mode: "LSB"}, at: time.Now()}
	b := &guest{p: dsp.RxParams{Freq: 14.2e6, Mode: "USB"}, at: time.Now().Add(time.Second)}
	at := func(want float64) {
		t.Helper()
		s.tickTRX()
		if hz, _, _ := icom.Dial(); hz != want {
			t.Errorf("%.0f statt %.0f", hz, want)
		}
	}
	d.guests[a] = true
	at(7.1e6)
	d.guests[b] = true
	at(14.2e6)
	delete(d.guests, b)
	at(7.1e6)
	delete(d.guests, a)
}
