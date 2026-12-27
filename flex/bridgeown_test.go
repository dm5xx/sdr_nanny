package flex

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"rx888flex/dsp"
	"rx888flex/sim"
)

// ownPort opens the port for the receivers of s.
func ownPort(t *testing.T, s *Server) *bridgeRig {
	s.cfg.IP = "127.0.0.1"
	x := &bridgeRig{b: &Bridge{Name: "T", Users: 3}}
	s.AddBridge(x.b)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { x.b.Run(stop); close(done) }()
	t.Cleanup(func() { close(stop); <-done })
	until(t, "der Port", func() bool { return x.b.info().Port != 0 })
	return x
}

// page is our own page.
func (x *bridgeRig) page(t *testing.T) *wsConn {
	t.Helper()
	k, err := wsDial(fmt.Sprintf("http://127.0.0.1:%d/ws/", x.b.info().Port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.c.Close() })
	k.write(1, []byte("SERVER DE CLIENT client=sdr-nanny type=receiver"))
	return k
}

// told waits for a JSON message that contains all of p.
func told(t *testing.T, k *wsConn, p ...string) map[string]any {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		m, err := k.read(10 * time.Second)
		if err != nil {
			t.Fatalf("%v: %v", p, err)
		}
		ok := k.text
		for _, w := range p {
			ok = ok && strings.Contains(string(m), w)
		}
		if ok {
			var j map[string]any
			json.Unmarshal(m, &j)
			return j
		}
	}
	t.Fatalf("kommt nicht: %v", p)
	return nil
}

func say(k *wsConn, f string, a ...any) { k.write(1, fmt.Appendf(nil, f, a...)) }

// put gives the test's AetherSDR an active slice with its panadapter.
func put(s *Server, src *Source, id int, hz, center, span float64, mode string) *slice {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.slices {
		o.active = false
	}
	l := &slice{id: id, src: src, active: true, p: dsp.RxParams{Freq: hz, Mode: mode}, pan: &pan{center: center, span: span}, rx: dsp.NewReceiver(src.FS, &src.cal, func([]float32) {})}
	s.slices[id] = l
	return l
}

// TestOwnTuner: listeners follow AetherSDR; without it they choose the band.
func TestOwnTuner(t *testing.T) {
	s := New(Config{Name: "T", MaxSlices: 4})
	d := &sim.IQ{Rate: 768e3, Use: 300e3, Show: 330e3}
	r := s.AddSource("AIRSPYHF", 7.68e6, 0, d, 1)
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() { d.RunReal(7.68e6)(r.Sink, r.SetOnline, stop); close(ended) }()
	defer func() { close(stop); <-ended }()
	until(t, "Empfang", r.online)
	x := ownPort(t, s)
	lo := func() float64 { s.mu.Lock(); defer s.mu.Unlock(); return r.lo() }

	e := x.listen(t)
	if c, rate, ok := e.band(); !ok || math.Abs(c-lo()) > 1 || rate != 240e3 {
		t.Fatalf("%.0f %.0f %v, Fenster %.0f", c, rate, ok, lo())
	}
	k := x.page(t)
	told(t, k, `"profiles"`, "nanny|40m", "nanny|6m")
	say(k, `{"type":"selectprofile","params":{"profile":"nanny|40m"}}`)
	until(t, "40 m", func() bool { return e.at() == 7.1e6 })
	if math.Abs(lo()-7.1e6) > 300e3 {
		t.Errorf("Fenster bei %.0f", lo())
	}
	e.tune(7.073e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	level := func() float64 { return math.Float64frombits(e.smeter.Load()) }
	until(t, "der Träger auf 7,074 MHz mit -75 dBm", func() bool { return math.Abs(level()+75) < 3 })
	until(t, "1000 Hz", e.hears(1000))

	// AetherSDR takes over: the listeners go along and must not move the window any more.
	s.mu.Lock()
	r.follow(14.1e6)
	s.mu.Unlock()
	put(s, r, 0, 14.07e6, 14.1e6, 200e3, "USB")
	until(t, "20 m", func() bool { return e.at() == 14.1e6 })
	told(t, k, `"profiles"`, "panadapter")
	at := lo()
	say(k, `{"type":"selectprofile","params":{"profile":"nanny|40m"}}`)
	time.Sleep(300 * time.Millisecond)
	if lo() != at || e.at() != 14.1e6 {
		t.Errorf("ein Hörer verstellt AetherSDR: %.0f %.0f", lo(), e.at())
	}
	e.tune(14.073e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	until(t, "-73 dBm", func() bool { return math.Abs(level()+73) < 3 })

	// AetherSDR leaves: it stays there, and the bands come back.
	s.mu.Lock()
	delete(s.slices, 0)
	s.mu.Unlock()
	told(t, k, `"profiles"`, "nanny|40m")
	if lo() != at {
		t.Error("das Fenster wandert von allein")
	}
}

// TestOwnSection: what is shown of panadapters of any width.
func TestOwnSection(t *testing.T) {
	s := New(Config{Name: "T"})
	wide := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	c, rate, _ := wide.section(spot{hz: 7.05e6, center: 7.1e6, span: 200e3}, 0, 0)
	if c != 7.1e6 || rate != 240e3 {
		t.Errorf("%.0f %.0f", c, rate)
	}
	c, rate, _ = wide.section(spot{hz: 7.05e6, center: 15e6, span: 14e6 * 2}, 0, 0)
	if c != 7.05e6 || rate != 960e3 {
		t.Errorf("breit: %.0f %.0f", c, rate)
	}
	if c, _, _ = wide.section(spot{hz: 7.2e6, center: 15e6, span: 14e6 * 2}, c, rate); c != 7.05e6 {
		t.Errorf("wandert bei jeder Abstimmung: %.0f", c)
	}
	if c, _, _ = wide.section(spot{hz: 14.2e6, center: 15e6, span: 14e6 * 2}, c, rate); c != 14.2e6 {
		t.Errorf("bleibt zurück: %.0f", c)
	}
}

// TestOwnActive: the port shows the receiver of the slice selected or tuned last, and nothing of one that sees everything
// while no AetherSDR is there.
func TestOwnActive(t *testing.T) {
	s, _, d, _, _ := directPair(t)
	b := &Bridge{Name: "T", Users: 1}
	s.AddBridge(b)
	wide := s.source("RX888")
	a := put(s, wide, 0, 14.1e6, 14.1e6, 1e5, "USB")
	if p, ok := b.spot(); !ok || p.src != wide || !p.led {
		t.Errorf("%+v", p)
	}
	put(s, d, 1, 7.1e6, 7.1e6, 1e5, "LSB")
	if p, ok := b.spot(); !ok || p.src != d {
		t.Errorf("der andere Slice: %+v", p)
	}
	s.mu.Lock()
	a.active = true // of a second AetherSDR
	s.mu.Unlock()
	if p, _ := b.spot(); p.src != wide {
		t.Error("nicht der zuletzt gewählte")
	}
	s.mu.Lock()
	s.slices[1].p.Freq = 7.2e6
	s.mu.Unlock()
	if p, _ := b.spot(); p.src != d {
		t.Error("nicht der zuletzt abgestimmte")
	}
	if p, _ := b.spot(); p.src != d {
		t.Error("bleibt nicht dabei")
	}
	s.mu.Lock()
	clear(s.slices)
	s.mu.Unlock()
	if p, _ := b.spot(); p.src != wide || !p.led {
		t.Errorf("ein Panadapter ohne Slice: %+v", p)
	}
	b.last = d
	delete(s.pans, 0)
	if p, ok := b.spot(); !ok || p.src != d || !p.free {
		t.Errorf("ohne AetherSDR: %+v", p)
	}
	d.SetOnline(false)
	if p, ok := b.spot(); ok {
		t.Errorf("der RX888 ohne AetherSDR: %+v", p)
	}
}

// freePair is directPair with nobody looking.
func freePair(t *testing.T) (*Server, *session, *Source, *dialRig, *pan) {
	s, x, d, _, icom := directPair(t)
	p := s.pans[0]
	delete(s.pans, 0)
	stop, done := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(stop); <-done })
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				s.tickTRX()
			}
		}
	}()
	return s, x, d, icom, p
}

// TestOwnTransceiver: one frequency for all. The last to tune has the radio, unless AetherSDR uses it.
func TestOwnTransceiver(t *testing.T) {
	s, sess, d, icom, pan := freePair(t)
	x := ownPort(t, s)
	stop := make(chan struct{})
	defer close(stop)
	ph := 0.0
	go d.Play(func(a []float32) {
		for i := range a {
			a[i] = float32(.1 * math.Sin(ph))
			ph += 2 * math.Pi * 1000 / dsp.AudioRate
		}
	}, stop)
	dial := func() (float64, string) { hz, m, _ := icom.Dial(); return hz, m }

	e := x.listen(t)
	if c, _, ok := e.band(); !ok || c != 7.1e6 {
		t.Fatal(c)
	}
	k := x.page(t)
	j := told(t, k, "start_mod")["value"].(map[string]any)
	if j["start_mod"] != "lsb" || j["start_offset_freq"] != 0. || j["level_unit"] != "dBm" {
		t.Errorf("%v", j)
	}
	say(k, `{"type":"dspcontrol","params":{"mod":"lsb","low_cut":-3000,"high_cut":-300,"offset_freq":0}}`)
	time.Sleep(300 * time.Millisecond)
	if hz, m := dial(); hz != 7.1e6 || m != "LSB" {
		t.Errorf("nur zuhören verstellt das Gerät: %.0f %s", hz, m)
	}
	e.tune(7.12e6, map[string]any{"mod": "lsb", "low_cut": -3000, "high_cut": -300})
	until(t, "7,12 MHz", func() bool { hz, _ := dial(); return hz == 7.12e6 })
	until(t, "1000 Hz", e.hears(1000))
	if v := told(t, k, `"move"`)["value"].(map[string]any); v["start_offset_freq"] != 20e3 { // the others see where it went
		t.Errorf("%v", v)
	}
	say(k, `{"type":"selectprofile","params":{"profile":"nanny|20m"}}`)
	until(t, "20 m", func() bool { hz, _ := dial(); return hz == 14.195e6 && e.at() == 14.175e6 })

	s.mu.Lock()
	s.pans[0] = pan
	sess.slice([]string{"slice", "create", "freq=14.195", "mode=USB", "rxant=IC7300"}) // AetherSDR has it now
	s.mu.Unlock()
	until(t, "die Mitte", func() bool { return e.at() == 21e6 }) // where the transmitter of the new slice stands
	at, _ := dial()
	say(k, `{"type":"dspcontrol","params":{"mod":"usb","offset_freq":-7000}}`)
	told(t, k, `"move"`)
	time.Sleep(300 * time.Millisecond)
	if hz, _ := dial(); hz != at {
		t.Errorf("ein Hörer verstellt AetherSDR: %.0f", hz)
	}
	e.c.c.Close()
	k.c.Close()
	until(t, "keine Gäste", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(d.guests) == 0 })
}

// stays checks that nothing turns the radio.
func stays(t *testing.T, icom *dialRig, hz float64, mode string) {
	t.Helper()
	for range 40 {
		if h, m, _ := icom.Dial(); h != hz || m != mode {
			t.Fatalf("verstellt: %.0f %s statt %.0f %s", h, m, hz, mode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestListeningMovesNothing: neither who only listens nor who tuned long ago turns a transceiver.
func TestListeningMovesNothing(t *testing.T) {
	usb := map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000}
	s, sess, d, icom, pan := freePair(t)
	x := ownPort(t, s)
	a, b, k := x.listen(t), x.listen(t), x.page(t)
	a.band()
	b.band()
	told(t, k, "start_mod")
	stays(t, icom, 7.1e6, "LSB")
	a.tune(7.11e6, usb)
	until(t, "der erste", func() bool { h, _, _ := icom.Dial(); return h == 7.11e6 })
	b.tune(7.12e6, usb)
	until(t, "der zweite", func() bool { h, _, _ := icom.Dial(); return h == 7.12e6 })
	time.Sleep(ownSettle + 200*time.Millisecond)

	icom.Follow(14.2e6, "DIGU") // the knob; this client sends its old frequency again
	stays(t, icom, 14.2e6, "DIGU")
	b.c.c.Close() // he has it no longer
	stays(t, icom, 14.2e6, "DIGU")

	s.mu.Lock()
	s.pans[0] = pan
	sess.slice([]string{"slice", "create", "freq=7.13", "mode=DIGU", "rxant=IC7300"})
	s.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	icom.Follow(7.13e6, "DIGU")
	time.Sleep(300 * time.Millisecond)
	s.mu.Lock()
	clear(s.slices)
	pan.src = d // the panadapter stays open
	s.mu.Unlock()
	stays(t, icom, 7.13e6, "DIGU")
	say(k, `{"type":"selectprofile","params":{"profile":"nanny|20m"}}`)
	stays(t, icom, 7.13e6, "DIGU")
	s.mu.Lock()
	delete(s.pans, 0)
	s.mu.Unlock()
	stays(t, icom, 7.13e6, "DIGU")

	// The receiver goes and comes back elsewhere: our page has to take the dial over before it speaks.
	d.SetOnline(false)
	told(t, k, "sdr_error")
	icom.Follow(7.14e6, "USB")
	d.SetOnline(true)
	if v := told(t, k, "start_mod", "samp_rate")["value"].(map[string]any); v["move"] != true || v["start_mod"] != "usb" {
		t.Errorf("%v", v)
	}
	stays(t, icom, 7.14e6, "USB")
}

// TestOwnChangeOfReceiver: tuning on one receiver says nothing to the next.
func TestOwnChangeOfReceiver(t *testing.T) {
	l := newListener(&Bridge{}, nil, "")
	l.at("usb", 0, 14e6)
	l.command([]byte(`{"type":"dspcontrol","params":{"mod":"lsb","offset_freq":5000}}`))
	if !l.moved {
		t.Fatal("nicht abgestimmt")
	}
	l.feed(&tap{}, nil, 0, 192e3, 14e6, false)
	if _, _, moved := l.radio(spot{hz: 7.1e6, center: 7.1e6, mode: "DIGU", free: true}); moved {
		t.Error("verstellt das nächste Gerät")
	}
}

// TestOwnCWFilter: a CW filter that is not centred on 800 Hz still hears the dial.
func TestOwnCWFilter(t *testing.T) {
	l := newListener(&Bridge{}, nil, "")
	for _, c := range [][2]float64{{700, 900}, {600, 900}, {-900, -600}} {
		l.at("cw", -800, 7.02e6)
		l.p.Lo, l.p.Hi = c[0], c[1]
		if p, _, _ := l.radio(spot{hz: 7.02e6, center: 7.02e6, mode: "CW", led: true}); p.Freq != 7.02e6 || p.Mode != "CW" {
			t.Errorf("%v: %.0f %s", c, p.Freq, p.Mode)
		}
	}
}

// TestOwnWindowStays: only a listener's choice moves the window of a tuner, not the port by itself.
func TestOwnWindowStays(t *testing.T) {
	s := New(Config{Name: "T"})
	r := s.AddSource("AIRSPYHF", 7.68e6, 0, &sim.IQ{Rate: 768e3, Use: 300e3, Show: 330e3}, 1)
	r.SetOnline(true)
	b := &Bridge{}
	s.AddBridge(b)
	b.spot()
	r.window(7.1e6) // e.g. the waterfall of a Web-888 client
	if p, _ := b.spot(); r.lo() != 7.1e6 || p.center != 7.1e6 || !p.free {
		t.Errorf("Fenster bei %.0f, %+v", r.lo(), p)
	}
	l := put(s, r, 0, 14.1e6, 7.1e6, 2e5, "USB") // left behind by the panadapter
	b.spot()
	delete(s.slices, l.id)
	if b.spot(); r.lo() != 7.1e6 {
		t.Errorf("Fenster bei %.0f", r.lo())
	}
}
