package rig

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeYaesu answers CAT like the FTDX10.
type fakeYaesu struct {
	ctl  map[string]string // answers of the controls; nil: the radio refuses them
	ac   int               // antenna tuner
	mu   sync.Mutex
	out  []byte
	hz   int64
	mode string
	tx   int
	slow time.Duration // a new frequency shows up only after this
	next int64
	at   time.Time
	deaf bool // ignores a new frequency
	noTX bool // takes TX1 but does not transmit
	miss int  // so many TX0 get lost
	log  []string
	mute bool // says nothing about its controls
	ids  int  // sessions
	dead bool // the link is lost
	pc   string
	rm   [2]int // PO and SWR meter; rmNo: "?" = refused, "-" = silent
	rmNo string
	rms  int                  // times asked
	alc  int                  // -1 = silent
	lag  time.Duration        // until an answer arrives
	when map[string]time.Time // last command of each kind: FA, TX0, TX1, PC, AC002

	keepsTuning bool // whatever it is told

	st, ft, clar string            // split, transmitting VFO, clarifier as in IF; "" = off, "?" = refused, "-" = silent
	ex           map[string]string // menu; nil: silent
}

func (f *fakeYaesu) Close() error { return nil }

func (f *fakeYaesu) Read(b []byte) (int, error) {
	f.mu.Lock()
	lag := f.lag
	f.mu.Unlock()
	time.Sleep(lag)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dead {
		return 0, io.ErrClosedPipe
	}
	n := copy(b, f.out)
	f.out = f.out[n:]
	return n, nil
}

func (f *fakeYaesu) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dead {
		return 0, io.ErrClosedPipe
	}
	if f.next != 0 && time.Now().After(f.at) {
		f.hz, f.next = f.next, 0
	}
	c := strings.TrimSuffix(string(b), ";")
	if f.when == nil {
		f.when = map[string]time.Time{}
	}
	switch {
	case len(c) > 2 && (c[:2] == "FA" || c[:2] == "PC"):
		f.when[c[:2]] = time.Now()
	case c == "TX0" || c == "TX1" || c == "AC002":
		f.when[c] = time.Now()
	}
	ans := func(s string) { f.out = append(f.out, (c + s + ";")...) }
	switch {
	case c == "FA":
		ans(fmt.Sprintf("%09d", f.hz))
	case c == "ST" || c == "FT" || c == "IF":
		v := map[string]string{"ST": f.st, "FT": f.ft, "IF": f.clar}[c]
		switch {
		case v == "?":
			f.out = append(f.out, "?;"...)
		case v == "-":
		case c == "IF":
			if v == "" {
				v = "+000000"
			}
			ans(fmt.Sprintf("001%09d%s%s00000", f.hz, v, f.mode))
		case v == "":
			ans("0")
		default:
			ans(v)
		}
	case f.ex != nil && len(c) == 8 && c[:2] == "EX":
		if v := f.ex[c[2:]]; v != "" {
			ans(v)
		} else {
			f.out = append(f.out, "?;"...)
		}
	case f.ex != nil && len(c) == 9 && c[:2] == "EX":
		f.ex[c[2:8]] = c[8:]
		f.log = append(f.log, c)
	case c == "MD0":
		ans(f.mode)
	case c == "TX":
		ans(fmt.Sprint(f.tx))
	case c == "RM4":
		if f.alc >= 0 {
			ans(fmt.Sprintf("%03d000", f.alc))
		}
	case c == "RM5" || c == "RM6":
		f.rms++
		switch f.rmNo {
		case "":
			ans(fmt.Sprintf("%03d000", f.rm[c[2]-'5']))
		case "?":
			f.out = append(f.out, "?;"...)
		}
	case c == "PC":
		if f.pc != "" {
			ans(f.pc)
		} else {
			ans("050")
		}
	case c == "ID":
		f.ids++
		ans("0761")
	case f.ctl != nil && f.ctl[c] != "":
		ans(f.ctl[c])
	case c == "AC":
		ans(fmt.Sprintf("00%d", f.ac))
	case f.ctl != nil && (strings.HasPrefix(c, "MG") || strings.HasPrefix(c, "PL")):
		f.ctl[c[:2]] = c[2:]
	case f.ctl != nil && (strings.HasPrefix(c, "PR0") || strings.HasPrefix(c, "ML")):
		f.ctl[c[:3]] = c[3:]
	case c == "MG" || c == "PL" || c == "PR0" || c == "ML0" || c == "ML1":
		if !f.mute {
			f.out = append(f.out, "?;"...)
		}
	case strings.HasPrefix(c, "PC"):
		f.pc = c[2:]
	case strings.HasPrefix(c, "AC"):
		if f.ac = int(c[4] - '0'); f.keepsTuning && f.ac == 0 {
			f.ac = 2
		}
		if f.ac == 2 {
			f.tx = 2
		}
		f.log = append(f.log, fmt.Sprintf("%s %d %s", c, f.hz, f.mode))
	case strings.HasPrefix(c, "FA"):
		if !f.deaf {
			fmt.Sscanf(c[2:], "%d", &f.next)
			f.at = time.Now().Add(f.slow)
		}
	case strings.HasPrefix(c, "MD0"):
		f.mode = c[3:]
	case c == "TX0" || c == "TX1":
		switch {
		case c == "TX0" && f.keepsTuning && f.tx == 2:
		case c == "TX0" && f.miss > 0 && f.tx == 1:
			f.miss--
		case c == "TX0" || !f.noTX:
			f.tx = int(c[2] - '0')
		}
		f.log = append(f.log, fmt.Sprintf("%s %d %s", c, f.hz, f.mode))
	}
	return len(b), nil
}

func (f *fakeYaesu) with(g func()) { f.mu.Lock(); defer f.mu.Unlock(); g() }

// startYaesu runs the driver; events are "7100000 LSB", "true" and "false".
func startYaesu(t *testing.T, f *fakeYaesu) (*FTDX10, func(string, func() bool), func() []string) {
	t.Parallel()
	var mu sync.Mutex
	var ev []string
	add := func(s string) { mu.Lock(); ev = append(ev, s); mu.Unlock() }
	r := &FTDX10{Port: "test", open: func(string, int) (io.ReadWriteCloser, error) { return f, nil },
		Changed: func(hz float64, mode string) { add(fmt.Sprintf("%.0f %s", hz, mode)) },
		Keyed:   func(on bool) { add(fmt.Sprint(on)) }}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { r.Run(stop); close(done) }()
	t.Cleanup(func() { close(stop); <-done })
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatalf("nicht eingetreten: %s", what)
	}
	events := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), ev...) }
	wait("verbunden", func() bool { return len(events()) > 0 })
	r.Follow(7100000, "LSB") // as the server does with a slice at the radio's place
	return r, wait, events
}

func (f *fakeYaesu) keyed() (l []string) {
	f.with(func() {
		for _, s := range f.log {
			if strings.HasPrefix(s, "TX1") {
				l = append(l, s)
			}
		}
	})
	return
}

func TestFTDX10Controls(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", ctl: map[string]string{"MG": "040", "PR0": "2", "PL": "060", "ML0": "001"}} // ML1 is refused
	r, wait, _ := startYaesu(t, f)
	wait("gelesen", func() bool {
		c := r.Controls()
		return len(c) == 4 && c["miclevel"] == 40 && c["speech_processor_enable"] == 1 && c["speech_processor_level"] == 1 && c["mon"] == 1
	})
	r.SetControl("speech_processor_enable", 0)
	r.SetControl("speech_processor_level", 2)
	r.SetControl("miclevel", 300)
	r.SetControl("mon_gain_sb", 50) // the radio has none: nothing happens
	wait("gesetzt", func() bool {
		var ok bool
		f.with(func() { ok = f.ctl["PR0"] == "1" && f.ctl["PL"] == "075" && f.ctl["MG"] == "100" && f.ctl["ML1"] == "" })
		return ok
	})
	f.with(func() { f.ctl["MG"] = "020" }) // turned at the radio
	wait("vom Gerät übernommen", func() bool { return r.Controls()["miclevel"] == 20 })
	if len(f.keyed()) != 0 {
		t.Error("ein Regler hat gesendet")
	}
}

// A radio that says nothing about a control must not lose the connection.
func TestFTDX10SilentControls(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", mute: true}
	r, wait, _ := startYaesu(t, f)
	wait("alle Regler gefragt", func() bool {
		r.controls.mu.Lock()
		defer r.controls.mu.Unlock()
		return r.next >= 5
	})
	if !r.PTT(true) {
		t.Fatal("PTT abgelehnt")
	}
	wait("gesendet", func() bool { return len(f.keyed()) == 1 })
	r.PTT(false)
	f.with(func() {
		if f.ids != 1 {
			t.Errorf("%d Verbindungen statt einer", f.ids)
		}
	})
}

func TestFTDX10Tuner(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1"}
	r, wait, events := startYaesu(t, f)
	count := func(s string) (n int) {
		for _, e := range events() {
			if e == s {
				n++
			}
		}
		return
	}
	r.AntennaTuner(true)
	wait("Tuner arbeitet", func() bool { return count("true") == 1 })
	f.with(func() { f.ac, f.tx = 1, 0 })
	wait("fertig gemeldet", func() bool { return count("false") == 1 })
	f.with(func() { f.hz, f.log = 7150000, nil }) // the dial has been turned away from the slice
	wait("Drehknopf", func() bool { return count("7150000 LSB") == 1 })
	r.AntennaTuner(true)
	wait("abgelehnt", func() bool { return count("false") == 2 })
	f.with(func() {
		if len(f.log) != 0 {
			t.Errorf("Tuner auf fremder Frequenz gestartet: %v", f.log)
		}
	})
	r.AntennaTuner(false)
	wait("Tuner aus", func() bool {
		var ok bool
		f.with(func() { ok = len(f.log) == 1 && strings.HasPrefix(f.log[0], "AC000") })
		return ok
	})
}

func TestFTDX10TunerTakenBack(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1"}
	r, wait, events := startYaesu(t, f)
	r.AntennaTuner(true)
	r.AntennaTuner(false)
	wait("Ende gemeldet", func() bool { return strings.Contains(strings.Join(events(), ","), "false") })
	r.AntennaTuner(false) // only out of the way: nothing to report
	time.Sleep(600 * time.Millisecond)
	if n := strings.Count(strings.Join(events(), ","), "false"); n != 1 {
		t.Errorf("%d-mal gemeldet", n)
	}
	r.AntennaTuner(true)
	wait("Tuner arbeitet", func() bool { return strings.Contains(strings.Join(events(), ","), "true") })
	r.AntennaTuner(false)
	time.Sleep(600 * time.Millisecond)
	if n := strings.Count(strings.Join(events(), ","), "false"); n != 1 {
		t.Error("Ende gemeldet, obwohl das Gerät noch sendet")
	}
	f.with(func() { f.ac, f.tx = 0, 0 })
	wait("Ende", func() bool { return strings.Count(strings.Join(events(), ","), "false") == 2 })
}

// Taken back while the radio is still on its way to the slice, and retuned meanwhile.
func TestFTDX10TunerTakenBackWaiting(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", deaf: true}
	r, wait, events := startYaesu(t, f)
	r.Follow(7200000, "LSB")
	r.AntennaTuner(true)
	time.Sleep(300 * time.Millisecond)
	r.AntennaTuner(false)
	r.Follow(7200000, "USB")
	wait("Ende gemeldet", func() bool { return strings.Contains(strings.Join(events(), ","), "false") })
}

// The power from before a TUNE comes back over failed attempts to connect, and at once when the program ends.
func TestFTDX10PowerOwed(t *testing.T) {
	t.Parallel()
	is := func(f *fakeYaesu, w string) func() bool {
		return func() (ok bool) { f.with(func() { ok = f.pc == w }); return }
	}
	until := func(what string, ok func() bool) {
		for end := time.Now().Add(9 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	for i := range 9 {
		f := &fakeYaesu{hz: 7100000, mode: "1"}
		r := &FTDX10{Port: "test", open: func(string, int) (io.ReadWriteCloser, error) { return f, nil }}
		stop, done := make(chan struct{}), make(chan struct{})
		r.Keyed = func(on bool) {
			if !on { // as TRX.Keyed does
				r.SetPower(50)
				r.PowerAfter(0)
				if i > 0 {
					close(stop)
				}
			}
		}
		go func() { r.Run(stop); close(done) }()
		until("verbunden", r.Online)
		r.Follow(7100000, "LSB")
		r.PowerAfter(50)
		r.SetPower(10)
		r.PTT(true)
		until("sendet", func() bool { return is(f, "010")() && len(f.keyed()) == 1 })
		if i > 0 {
			r.PTT(false)
			<-done
			if !is(f, "050")() {
				t.Fatalf("Durchgang %d: Leistung %s hinterlassen", i, f.pc)
			}
			continue
		}
		time.Sleep(300 * time.Millisecond) // seen transmitting
		f.with(func() { f.dead = true })
		until("weg", func() bool { return !r.Online() })
		time.Sleep(4 * time.Second) // one attempt fails
		f.with(func() { f.dead = false })
		until("Leistung nach der Rückkehr", is(f, "050"))
		close(stop)
		<-done
	}
}

func TestFTDX10Power(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1"}
	r, wait, _ := startYaesu(t, f)
	wait("gelesen", func() bool { return r.Power() == 50 })
	if r.SetPower(10); r.Power() != 10 {
		t.Errorf("%d W gleich nach dem Stellen", r.Power())
	}
}

func TestFTDX10TransmitsOnlyOnTheSlice(t *testing.T) {
	for name, set := range map[string]func(*fakeYaesu, *FTDX10){
		"Drehknopf":       func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.hz = 7150000 }) },
		"Betriebsart":     func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.mode = "2" }) },
		"nimmt nichts an": func(f *fakeYaesu, r *FTDX10) { f.with(func() { f.deaf = true }); r.Follow(14200000, "LSB") },
		"Split":           func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.st = "1" }) },
		"VFO-B":           func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.ft = "1" }) },
		"TX CLAR":         func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.clar = "-012001" }) },
		"Slice woanders":  func(_ *fakeYaesu, r *FTDX10) { r.Follow(145e6, "LSB") },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeYaesu{hz: 7100000, mode: "1"}
			r, wait, events := startYaesu(t, f)
			set(f, r)
			if r.PTT(true) {
				wait("Ablehnung gemeldet", func() bool { return strings.Contains(strings.Join(events(), ","), "false") })
			}
			time.Sleep(500 * time.Millisecond)
			if l := f.keyed(); len(l) > 0 {
				t.Fatal("getastet: ", l)
			}
		})
	}
}

func TestFTDX10Keys(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", slow: 250 * time.Millisecond}
	r, wait, events := startYaesu(t, f)
	r.Follow(14200000, "SAM")
	r.PTT(true)
	wait("sendet", func() bool { return len(f.keyed()) == 1 })
	if l := f.keyed(); l[0] != "TX1 14200000 5" {
		t.Fatal(l)
	}
	wait("gemeldet", func() bool { e := events(); return e[len(e)-1] == "true" })

	// Turned while transmitting: reported afterwards, when the server listens again.
	f.with(func() { f.hz = 14250000 })
	time.Sleep(900 * time.Millisecond)
	r.PTT(false)
	wait("Drehknopf", func() bool { e := events(); return e[len(e)-1] == "14250000 AM" })
	if e := events(); e[len(e)-2] != "false" {
		t.Fatal("Reihenfolge: ", e)
	}
	r.Follow(14250000, "AM") // the slice has followed
	r.PTT(true)
	wait("sendet wieder", func() bool { return len(f.keyed()) == 2 })
}

// WSJT-X gives up for good when "transmitting" is not reported within a second of its
// request, network and AetherSDR included.
func TestFTDX10KeysInTime(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", lag: 30 * time.Millisecond}
	r, wait, events := startYaesu(t, f)
	for range 5 {
		began := time.Now()
		r.PTT(true)
		wait("gemeldet", func() bool { e := events(); return e[len(e)-1] == "true" })
		if d := time.Since(began); d > 700*time.Millisecond {
			t.Fatalf("erst nach %v gemeldet", d)
		}
		r.PTT(false)
		wait("Empfang", func() bool { e := events(); return e[len(e)-1] == "false" })
		time.Sleep(130 * time.Millisecond) // another place in the round of questions
	}
}

// The radio answers at once, its relays and its power amplifier need longer.
func TestFTDX10Settles(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1"}
	r, wait, events := startYaesu(t, f)
	gap := func(from, to string) {
		t.Helper()
		f.with(func() {
			if d := f.when[to].Sub(f.when[from]); d < 140*time.Millisecond {
				t.Errorf("%s nur %v nach %s", to, d, from)
			}
		})
	}
	r.Follow(14200000, "USB")
	r.PTT(true)
	wait("sendet", func() bool { e := events(); return e[len(e)-1] == "true" })
	gap("FA", "TX1")
	r.PTT(false)
	wait("Empfang", func() bool { e := events(); return e[len(e)-1] == "false" })
	r.SetPower(90)
	wait("Leistung", func() bool { ok := false; f.with(func() { ok = f.pc == "090" }); return ok })
	gap("TX0", "PC")
	r.Follow(7100000, "LSB")
	r.AntennaTuner(true)
	wait("Tuner", func() bool { ok := false; f.with(func() { _, ok = f.when["AC002"] }); return ok })
	gap("FA", "AC002")
}

// A press taken back while the radio is still changing over must not transmit.
func TestFTDX10ReleasedEarly(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", slow: 300 * time.Millisecond}
	r, wait, events := startYaesu(t, f)
	r.Follow(14200000, "LSB")
	r.PTT(true)
	time.Sleep(100 * time.Millisecond)
	r.PTT(false)
	time.Sleep(700 * time.Millisecond)
	// Without this the server takes it for the transmitter and locks out the others.
	wait("Ende gemeldet", func() bool { return strings.Contains(strings.Join(events(), ","), "false") })
	if l := f.keyed(); len(l) > 0 {
		t.Fatal("getastet: ", l)
	}
}

// The radio takes TX1 but does not transmit: the server has to hear of the end
// after an early release as well as with the key held.
func TestFTDX10DoesNotTransmit(t *testing.T) {
	for name, held := range map[string]bool{"kurz": false, "gehalten": true} {
		t.Run(name, func(t *testing.T) {
			f := &fakeYaesu{hz: 7100000, mode: "1", noTX: true}
			r, wait, events := startYaesu(t, f)
			r.PTT(true)
			wait("getastet", func() bool { return len(f.keyed()) == 1 })
			if !held {
				r.PTT(false)
			}
			wait("Ende gemeldet", func() bool { e := events(); return e[len(e)-1] == "false" })
			time.Sleep(300 * time.Millisecond)
			if l := f.keyed(); len(l) != 1 {
				t.Fatal("noch einmal getastet: ", l)
			}
		})
	}
}

func TestFTDX10RepeatsReceive(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", miss: 2}
	r, wait, events := startYaesu(t, f)
	r.PTT(true)
	wait("sendet", func() bool { e := events(); return e[len(e)-1] == "true" })
	r.PTT(false)
	wait("Empfang", func() bool { e := events(); return e[len(e)-1] == "false" })
	f.with(func() {
		if f.tx != 0 {
			t.Fatal("sendet noch")
		}
	})
}

// The operator turns the dial during a transmission, the client changes the mode.
func TestFTDX10DialAndModeAfterTransmission(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1"}
	r, wait, events := startYaesu(t, f)
	r.PTT(true)
	wait("sendet", func() bool { e := events(); return e[len(e)-1] == "true" })
	f.with(func() { f.hz = 7150000 })
	r.Follow(7100000, "USB")
	time.Sleep(300 * time.Millisecond)
	r.PTT(false)
	wait("Drehknopf", func() bool { e := events(); return e[len(e)-1] == "7150000 USB" })
}

// The program ends while transmitting: what the radio did not confirm is not taken for receive.
func TestFTDX10EndsKeyed(t *testing.T) {
	for _, c := range []struct {
		name string
		miss int
		lost bool
		want bool
	}{{"confirmed", 2, false, false}, {"deaf", 1000, false, true}, {"unplugged", 0, true, true}} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeYaesu{hz: 7100000, mode: "1", miss: c.miss, ids: 0}
			var up atomic.Bool
			r := &FTDX10{Port: "test", open: func(string, int) (io.ReadWriteCloser, error) { return f, nil },
				Changed: func(float64, string) { up.Store(true) }}
			stop, done := make(chan struct{}), make(chan struct{})
			go func() { r.Run(stop); close(done) }()
			until := func(ok func() bool) {
				for end := time.Now().Add(4 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("too late")
					}
				}
			}
			until(up.Load)
			r.Follow(7100000, "LSB")
			r.PTT(true)
			until(func() (on bool) { f.with(func() { on = f.tx == 1 }); return })
			f.with(func() { f.dead = c.lost })
			close(stop)
			<-done
			if r.Owed() != c.want {
				t.Error("owed:", r.Owed())
			}
		})
	}
}

// yaesuUntilStop runs the driver, waits for ready, does what is given and ends it.
func yaesuUntilStop(t *testing.T, f *fakeYaesu, act func(*FTDX10), ready func() bool) *FTDX10 {
	var up atomic.Bool
	r := &FTDX10{Port: "test", open: func(string, int) (io.ReadWriteCloser, error) { return f, nil },
		Changed: func(float64, string) { up.Store(true) }}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { r.Run(stop); close(done) }()
	until := func(ok func() bool) {
		for end := time.Now().Add(4 * time.Second); !ok() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		}
	}
	until(up.Load)
	r.Follow(7100000, "LSB")
	act(r)
	until(ready)
	close(stop)
	<-done
	return r
}

// The program was killed while transmitting and is started again: the radio still transmits.
func TestFTDX10FoundKeyed(t *testing.T) {
	t.Parallel()
	for miss, want := range map[int]bool{3: false, 1000: true} {
		f := &fakeYaesu{hz: 7100000, mode: "1", tx: 1, miss: miss}
		on := func() (on bool) { f.with(func() { on = f.tx == 1 }); return }
		r := yaesuUntilStop(t, f, func(*FTDX10) {}, func() bool { return !on() })
		if on() != want || r.Owed() != want {
			t.Errorf("%d lost: transmitting %v, owed %v", miss, on(), r.Owed())
		}
	}
}

// A radio that may still transmit does not get its full power back.
func TestFTDX10NoPowerWhileKeyed(t *testing.T) {
	t.Parallel()
	f := &fakeYaesu{hz: 7100000, mode: "1", miss: 1000}
	yaesuUntilStop(t, f, func(r *FTDX10) { r.SetPower(10); r.PowerAfter(100); r.PTT(true) }, func() (on bool) { f.with(func() { on = f.tx == 1 }); return })
	if f.pc == "100" {
		t.Error("full power while keyed")
	}
}

// The program ends while the antenna tuner works.
func TestFTDX10EndsTuning(t *testing.T) {
	t.Parallel()
	for _, deaf := range []bool{false, true} {
		f := &fakeYaesu{hz: 7100000, mode: "1", keepsTuning: deaf}
		r := yaesuUntilStop(t, f, func(r *FTDX10) { r.AntennaTuner(true) }, func() (on bool) { f.with(func() { on = f.tx == 2 }); return })
		if r.Owed() != deaf {
			t.Errorf("deaf %v: owed %v", deaf, r.Owed())
		}
	}
}

// The link breaks while transmitting and comes back: first receive, and only then the full power.
func TestFTDX10BackKeyed(t *testing.T) {
	t.Parallel()
	for miss, want := range map[int]string{2: "100", 1000: "010"} {
		f := &fakeYaesu{hz: 7100000, mode: "1", miss: miss}
		keyed := func() (on bool) { f.with(func() { on = f.tx == 1 }); return }
		early := false
		yaesuUntilStop(t, f, func(r *FTDX10) {
			r.SetPower(10)
			r.PowerAfter(100)
			r.PTT(true)
			for end := time.Now().Add(3 * time.Second); !keyed() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			}
			f.with(func() { f.dead = true })
			time.Sleep(400 * time.Millisecond)
			f.with(func() { f.dead = false })
		}, func() bool {
			f.with(func() { early = early || f.tx == 1 && f.pc == "100" })
			return !keyed() && f.pc == "100"
		})
		if early || f.pc != want {
			t.Errorf("%d lost: power %s, while keyed %v", miss, f.pc, early)
		}
	}
}

// The link breaks while the tuner works, which pauses just when it is back.
func TestFTDX10BackTuning(t *testing.T) {
	t.Parallel()
	f := &fakeYaesu{hz: 7100000, mode: "1"}
	stopped := func() (ok bool) {
		f.with(func() { ok = strings.Contains(strings.Join(f.log, ","), "AC000") })
		return
	}
	yaesuUntilStop(t, f, func(r *FTDX10) {
		r.AntennaTuner(true)
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			on := false
			if f.with(func() { on = f.ac == 2 }); on {
				break
			}
		}
		f.with(func() { f.dead, f.tx = true, 0 })
		time.Sleep(400 * time.Millisecond)
		f.with(func() { f.dead = false })
		for end := time.Now().Add(5 * time.Second); !stopped() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		}
		if !stopped() {
			t.Error("the tuner was not stopped")
		}
	}, func() bool { return true })
}
