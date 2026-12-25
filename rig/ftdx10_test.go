package rig

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeYaesu answers CAT like the FTDX10.
type fakeYaesu struct {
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
}

func (f *fakeYaesu) Close() error { return nil }

func (f *fakeYaesu) Read(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := copy(b, f.out)
	f.out = f.out[n:]
	return n, nil
}

func (f *fakeYaesu) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next != 0 && time.Now().After(f.at) {
		f.hz, f.next = f.next, 0
	}
	c := strings.TrimSuffix(string(b), ";")
	ans := func(s string) { f.out = append(f.out, (c + s + ";")...) }
	switch {
	case c == "FA":
		ans(fmt.Sprintf("%09d", f.hz))
	case c == "MD0":
		ans(f.mode)
	case c == "TX":
		ans(fmt.Sprint(f.tx))
	case c == "PC":
		ans("050")
	case c == "ID":
		ans("0761")
	case strings.HasPrefix(c, "FA"):
		if !f.deaf {
			fmt.Sscanf(c[2:], "%d", &f.next)
			f.at = time.Now().Add(f.slow)
		}
	case strings.HasPrefix(c, "MD0"):
		f.mode = c[3:]
	case c == "TX0" || c == "TX1":
		switch {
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

func TestFTDX10TransmitsOnlyOnTheSlice(t *testing.T) {
	for name, set := range map[string]func(*fakeYaesu, *FTDX10){
		"Drehknopf":       func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.hz = 7150000 }) },
		"Betriebsart":     func(f *fakeYaesu, _ *FTDX10) { f.with(func() { f.mode = "2" }) },
		"nimmt nichts an": func(f *fakeYaesu, r *FTDX10) { f.with(func() { f.deaf = true }); r.Follow(14200000, "LSB") },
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
