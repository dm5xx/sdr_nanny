package rig

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeIcom answers CI-V like the radio, with the echo of a one-wire bus.
type fakeIcom struct {
	ctl           map[string][]byte // controls by command
	at            byte              // antenna tuner
	mu            sync.Mutex
	in, out       []byte
	addr          byte
	hz            int64
	mode, data    byte
	tx, split     byte
	level         int
	menu          map[int]byte
	refuseTX      bool // answers FA to PTT
	keepsTuning   bool // whatever it is told
	deafTX        bool // answers FB but does not transmit
	noSplit, dead bool
	xit, sub      byte
	mute          map[byte]int // commands left without an answer, and how often
	lines         []bool
	log           [][]byte // settings

	scope     bool // the menu allows scope data
	scopeOn   bool
	deafScope bool // starts the output but does not say so
	stream    bool
	span, sm  int64
	lineAt    time.Time
}

func (f *fakeIcom) Read(b []byte) (int, error) {
	for i := 0; i < 20; i++ {
		f.mu.Lock()
		if f.dead {
			f.mu.Unlock()
			return 0, io.ErrClosedPipe
		}
		f.sweep()
		n := copy(b, f.out)
		f.out = f.out[n:]
		f.mu.Unlock()
		if n > 0 {
			return n, nil
		}
		time.Sleep(time.Millisecond)
	}
	return 0, nil
}

func (f *fakeIcom) Close() error { return nil }

func (f *fakeIcom) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dead {
		return 0, io.ErrClosedPipe
	}
	f.out = append(f.out, b...) // echo
	// something the radio broadcasts by itself
	f.out = append(f.out, 0xFE, 0xFE, 0x00, f.addr, 0x00, 0x00, 0x00, 0x10, 0x07, 0x00, 0xFD)
	if b[2] != f.addr {
		return len(b), nil
	}
	c := b[4 : len(b)-1]
	if f.mute[c[0]] > 0 {
		f.mute[c[0]]--
		return len(b), nil
	}
	ans := func(d ...byte) {
		f.out = append(append(append(f.out, 0xFE, 0xFE, civMe, f.addr), d...), 0xFD)
	}
	get := func(n int, d ...byte) bool { // the command alone is a question
		if len(c) == n {
			ans(append(bytes.Clone(c), d...)...)
			return true
		}
		f.log = append(f.log, bytes.Clone(c))
		return false
	}
	switch {
	case c[0] == 0x03:
		get(1, civFreq(f.hz)...)
	case c[0] == 0x04:
		get(1, f.mode, 2)
	case c[0] == 0x05:
		get(0)
		f.hz, _ = parseCivFreq(c[1:])
		ans(0xFB)
	case c[0] == 0x06:
		get(0)
		f.mode = c[1]
		ans(0xFB)
	case c[0] == 0x0F && f.noSplit:
		ans(0xFA)
	case c[0] == 0x0F:
		get(1, f.split)
	case c[0] == 0x21 && c[1] == 0x02:
		get(2, f.xit)
	case c[0] == 0x07 && c[1] == 0xD2 && f.addr != 0x94:
		get(2, f.sub)
	case c[0] == 0x14 && c[1] == 0x0A:
		if !get(2, civLevel(f.level)...) {
			f.level, _ = parseCivLevel(c[2:])
			ans(0xFB)
		}
	case c[0] == 0x14 && c[1] == 0x09:
		get(2, civLevel(170)...) // 700 Hz
	case f.ctl != nil && f.ctl[string(c[:min(len(c), 2)])] != nil:
		if !get(2, f.ctl[string(c[:2])]...) {
			f.ctl[string(c[:2])] = bytes.Clone(c[2:])
			ans(0xFB)
		}
	case c[0] == 0x1C && c[1] == 1:
		if !get(2, f.at) {
			if f.at = c[2]; f.keepsTuning && f.at == 0 {
				f.at = 2
			}
			if f.at == 2 {
				f.tx = 1
			}
			ans(0xFB)
		}
	case c[0] == 0x15 && c[1] == 0x02:
		get(2, civLevel(int(f.sm))...)
	case c[0] == 0x27 && c[1] == 0x10:
		if !get(2, b2b(f.scopeOn)) {
			f.scopeOn = c[2] == 1
			ans(0xFB)
		}
	case c[0] == 0x27 && c[1] == 0x11 && f.scope:
		if !get(2, b2b(f.stream)) {
			if f.stream = c[2] == 1; !f.stream || !f.deafScope {
				ans(0xFB)
			}
		}
	case c[0] == 0x27 && c[1] == 0x15:
		if !get(3, append([]byte{0}, civFreq(f.span)...)...) {
			f.span, _ = parseCivFreq(c[3:])
			ans(0xFB)
		}
	case c[0] == 0x1A && c[1] == 0x06:
		if !get(2, f.data, 2) {
			f.data = c[2]
			ans(0xFB)
		}
	case c[0] == 0x1A && c[1] == 0x05:
		n, _ := parseCivLevel(c[2:4])
		if v, ok := f.menu[n]; ok {
			get(4, v)
		} else {
			ans(0xFA)
		}
	case c[0] == 0x1C && c[1] == 0:
		switch {
		case get(2, f.tx):
		case c[2] == 1 && f.refuseTX:
			ans(0xFA)
		default:
			if c[2] == 0 || !f.deafTX {
				f.tx = c[2]
			}
			ans(0xFB)
		}
	default:
		ans(0xFA)
	}
	return len(b), nil
}

type fakeLine struct{ f *fakeIcom }

func (f *fakeIcom) Line(bool) keyLine { return fakeLine{f} }
func (l fakeLine) Set(down bool) error {
	l.f.mu.Lock()
	l.f.lines = append(l.f.lines, down)
	l.f.mu.Unlock()
	return nil
}
func (l fakeLine) Close() error { return nil }

func (f *fakeIcom) with(g func()) { f.mu.Lock(); defer f.mu.Unlock(); g() }

type bench struct {
	*testing.T
	f *fakeIcom
	r *Icom

	mu    sync.Mutex
	hz    float64
	mode  string
	keyed []bool
	end   func()
}

func startIcom(t *testing.T, m IcomModel, prep func(*fakeIcom, *Icom)) *bench {
	t.Parallel()
	f := &fakeIcom{addr: m.Addr, hz: 7100000, level: 128, menu: map[int]byte{}}
	for n, v := range map[int]byte{m.usbSend: 0, m.usbKey: 1, m.modOff: m.modUSB, m.modData: m.modUSB, m.timeOut: 1} {
		if n != 0 {
			f.menu[n] = v
		}
	}
	b := &bench{T: t, f: f}
	b.r = &Icom{Model: m, Port: "test", TX: true, CW: "DTR", WantUSB: true, open: func(string, int) (civPort, error) { return f, nil },
		Changed: func(hz float64, mode string) { b.mu.Lock(); b.hz, b.mode = hz, mode; b.mu.Unlock() },
		Keyed:   func(on bool) { b.mu.Lock(); b.keyed = append(b.keyed, on); b.mu.Unlock() }}
	if prep != nil {
		prep(f, b.r)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { b.r.Run(stop); close(done) }()
	var once sync.Once
	b.end = func() { once.Do(func() { close(stop); <-done }) }
	t.Cleanup(b.end)
	b.wait("verbunden", b.r.Online)
	b.r.Follow(7100000, "LSB") // as the server does with a slice at the radio's place
	return b
}

func (b *bench) wait(what string, ok func() bool) {
	b.Helper()
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	b.Fatalf("nicht eingetreten: %s", what)
}

func (b *bench) radio(what string, ok func(f *fakeIcom) bool) {
	b.Helper()
	b.wait(what, func() bool { b.f.mu.Lock(); defer b.f.mu.Unlock(); return ok(b.f) })
}

func (b *bench) keyedOff() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.keyed) > 0 && !b.keyed[len(b.keyed)-1]
}

func TestCivCodes(t *testing.T) {
	if d := civFreq(14250123); !bytes.Equal(d, []byte{0x23, 0x01, 0x25, 0x14, 0x00}) {
		t.Errorf("Frequenz % X", d)
	}
	if hz, ok := parseCivFreq([]byte{0x23, 0x01, 0x25, 0x14, 0x00}); !ok || hz != 14250123 {
		t.Error(hz, ok)
	}
	if _, ok := parseCivFreq([]byte{0x2A, 1, 2, 3, 0}); ok {
		t.Error("keine BCD-Ziffer angenommen")
	}
	if d := civLevel(255); !bytes.Equal(d, []byte{2, 0x55}) {
		t.Errorf("Pegel % X", d)
	}
}

func TestIcomFollows(t *testing.T) {
	for _, m := range IcomModels {
		t.Run(m.Name, func(t *testing.T) {
			b := startIcom(t, m, nil)
			b.wait("Stand des Geräts gemeldet", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.hz == 7100000 && b.mode == "LSB" })
			b.r.Follow(14074000, "DIGU")
			b.radio("Digimode", func(f *fakeIcom) bool { return f.hz == 14074000 && f.mode == 1 && f.data == 1 })
			b.r.Follow(14200000, "USB")
			b.radio("Datenmodus wieder aus", func(f *fakeIcom) bool { return f.hz == 14200000 && f.mode == 1 && f.data == 0 })
			b.r.Follow(14200000, "NFM")
			b.radio("FM", func(f *fakeIcom) bool { return f.mode == 5 })
			time.Sleep(500 * time.Millisecond)
			if _, mode, _ := b.r.Dial(); mode != "NFM" {
				t.Errorf("aus NFM wurde %s", mode)
			}
			b.f.with(func() { b.f.hz, b.f.mode = 3573000, 3 })
			b.wait("Drehknopf", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.hz == 3573000 && b.mode == "CW" })
			b.r.SetPower(100)
			b.radio("Leistung", func(f *fakeIcom) bool { return f.level == 255 })
			b.wait("Leistung gelesen", func() bool { return b.r.Power() == 100 })
			if h := b.r.Hints(); len(h) != 0 {
				t.Error(h)
			}
		})
	}
}

// A session that ends during a TUNE leaves the power as it was.
func TestIcomPowerAfter(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.PowerAfter(80)
	b.r.SetPower(10)
	b.radio("abgesenkt", func(f *fakeIcom) bool { return f.level == 26 })
	b.end()
	b.radio("zurückgestellt", func(f *fakeIcom) bool { return f.level == 204 && f.tx == 0 })
}

func TestIcomPowerOwed(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.PowerAfter(80)
	b.r.SetPower(10)
	b.radio("abgesenkt", func(f *fakeIcom) bool { return f.level == 26 })
	b.f.with(func() { b.f.dead = true })
	b.wait("weg", func() bool { return !b.r.Online() })
	b.r.SetPower(80)
	b.r.PowerAfter(0)
	b.f.with(func() { b.f.dead = false })
	b.radio("zurückgestellt", func(f *fakeIcom) bool { return f.level == 204 })
}

// The end by the time limit is told once: a second one would free an antenna tuner started in between.
func TestIcomTunerAfterLimit(t *testing.T) {
	var ends atomic.Int32
	b := startIcom(t, IcomModels[0], func(_ *fakeIcom, r *Icom) {
		r.TXLimit = 600 * time.Millisecond
		r.Keyed = func(on bool) {
			if !on && ends.Add(1) == 1 {
				r.AntennaTuner(true)
			}
		}
	})
	b.r.PTT(true)
	b.radio("Tuner arbeitet", func(f *fakeIcom) bool { return f.at == 2 })
	time.Sleep(time.Second)
	if n := ends.Load(); n != 1 {
		t.Errorf("%d-mal Ende gemeldet, während der Tuner sendet", n)
	}
	b.f.with(func() { b.f.at, b.f.tx = 1, 0 })
	b.wait("fertig", func() bool { return ends.Load() == 2 })
}

func TestIcomControls(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.f.with(func() {
		b.f.ctl = map[string][]byte{"\x14\x0B": civLevel(128), "\x16\x44": {1}, "\x14\x0E": civLevel(191), "\x16\x45": {0}, "\x14\x15": civLevel(0)}
	})
	b.wait("gelesen", func() bool {
		c := b.r.Controls()
		return len(c) == 5 && c["miclevel"] == 50 && c["speech_processor_enable"] == 1 && c["speech_processor_level"] == 2
	})
	b.r.SetControl("mon", 1)
	b.r.SetControl("miclevel", 100)
	b.r.SetControl("speech_processor_level", 0)
	b.radio("gesetzt", func(f *fakeIcom) bool {
		return f.ctl["\x16\x45"][0] == 1 && bytes.Equal(f.ctl["\x14\x0B"], civLevel(255)) && bytes.Equal(f.ctl["\x14\x0E"], civLevel(64)) && f.tx == 0
	})
}

func TestIcomTuner(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.Follow(7100000, "LSB")
	b.r.AntennaTuner(true)
	b.radio("Tuner arbeitet", func(f *fakeIcom) bool { return f.at == 2 })
	time.Sleep(time.Second)
	b.f.with(func() { b.f.at, b.f.tx = 1, 0 })
	b.wait("fertig", func() bool { b.r.mu.Lock(); defer b.r.mu.Unlock(); return !b.r.tx })
	b.f.with(func() { b.f.split = 1 })
	b.r.AntennaTuner(true)
	time.Sleep(time.Second)
	b.f.with(func() {
		if b.f.at != 1 {
			t.Error("Tuner trotz Split gestartet")
		}
	})
}

func TestIcomKeys(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.Follow(14200000, "USB")
	if !b.r.PTT(true) {
		t.Fatal("PTT abgelehnt")
	}
	b.radio("sendet auf der neuen Frequenz", func(f *fakeIcom) bool { return f.tx == 1 && f.hz == 14200000 })
	b.r.Follow(14300000, "USB")
	time.Sleep(500 * time.Millisecond)
	b.radio("beim Senden nicht verstimmt", func(f *fakeIcom) bool { return f.hz == 14200000 })
	b.r.PTT(false)
	b.radio("Empfang", func(f *fakeIcom) bool { return f.tx == 0 })
	b.wait("gemeldet", b.keyedOff)
	b.radio("Frequenz nachgeholt", func(f *fakeIcom) bool { return f.hz == 14300000 })
	b.r.Key(true)
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	b.end()
	b.radio("Programmende: Empfang, Taste los", func(f *fakeIcom) bool { return f.tx == 0 && !f.lines[len(f.lines)-1] })
}

func TestIcomLimit(t *testing.T) {
	b := startIcom(t, IcomModels[0], func(_ *fakeIcom, r *Icom) { r.TXLimit = 600 * time.Millisecond })
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	b.radio("Zeitgrenze", func(f *fakeIcom) bool { return f.tx == 0 })
	time.Sleep(500 * time.Millisecond)
	b.radio("bleibt auf Empfang", func(f *fakeIcom) bool { return f.tx == 0 })
	b.r.PTT(true)
	b.radio("danach geht es wieder", func(f *fakeIcom) bool { return f.tx == 1 })
}

func TestIcomDoesNotTransmit(t *testing.T) {
	for name, prep := range map[string]func(*fakeIcom, *Icom){
		"abgelehnt": func(f *fakeIcom, _ *Icom) { f.refuseTX = true },
		"taub":      func(f *fakeIcom, _ *Icom) { f.deafTX = true },
	} {
		t.Run(name, func(t *testing.T) {
			b := startIcom(t, IcomModels[0], prep)
			b.r.PTT(true)
			b.wait("Abbruch gemeldet", b.keyedOff)
			b.f.with(func() { b.f.refuseTX, b.f.deafTX = false, false })
			time.Sleep(500 * time.Millisecond)
			b.radio("kein verspätetes Senden", func(f *fakeIcom) bool { return f.tx == 0 })
			b.r.PTT(true)
			b.radio("neuer Druck sendet", func(f *fakeIcom) bool { return f.tx == 1 })
		})
	}
}

func TestIcomEndsItself(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	time.Sleep(300 * time.Millisecond)
	b.f.with(func() { b.f.tx = 0 }) // its own time-out timer
	b.wait("gemeldet", b.keyedOff)
	b.r.PTT(true)
	b.radio("sendet erneut", func(f *fakeIcom) bool { return f.tx == 1 })
}

func TestIcomSplitAndRange(t *testing.T) {
	b := startIcom(t, IcomModels[1], nil)
	b.r.Follow(145e6, "FM")
	if b.r.PTT(true) {
		t.Error("tastet, obwohl der Slice außerhalb liegt")
	}
	b.r.Follow(14200000, "USB")
	b.f.with(func() { b.f.split = 1 })
	b.r.PTT(true) // perhaps before split is known: checked again at the radio
	b.wait("Split gemeldet", func() bool { return strings.Contains(strings.Join(b.r.Hints(), " "), "SPLIT") })
	b.radio("sendet nicht", func(f *fakeIcom) bool { return f.tx == 0 })
	if b.r.PTT(true) {
		t.Error("tastet im Split")
	}
}

func TestIcomHintsAndLoss(t *testing.T) {
	b := startIcom(t, IcomModels[0], func(f *fakeIcom, _ *Icom) {
		f.noSplit = true
		f.menu = map[int]byte{78: 2, 79: 0, 66: 0, 67: 1, 29: 0}
	})
	if h := b.r.Hints(); len(h) != 6 {
		t.Errorf("%d Hinweise: %q", len(h), h)
	}
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	b.f.with(func() { b.f.dead = true })
	b.wait("Kabel ab", func() bool { return !b.r.Online() && b.keyedOff() })
	if b.r.PTT(true) {
		t.Error("tastet ohne Gerät")
	}
	if b.r.Power() != 0 {
		t.Error("Leistung noch bekannt")
	}
}

// The port is lost while transmitting: the next session has to end it first.
func TestIcomReconnectUnkeys(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	b.f.with(func() { b.f.dead = true })
	b.wait("weg", func() bool { return !b.r.Online() })
	b.f.with(func() { b.f.dead = false })
	b.radio("nach dem Wiederverbinden Empfang", func(f *fakeIcom) bool { return f.tx == 0 })
}

func TestIcomStopWhileLost(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	b.f.with(func() { b.f.dead = true })
	b.wait("weg", func() bool { return !b.r.Online() })
	b.f.with(func() { b.f.dead = false })
	b.end()
	b.radio("Empfang beim Beenden", func(f *fakeIcom) bool { return f.tx == 0 })
}

// Whatever makes the radio transmit elsewhere than the slice shows forbids it.
func TestIcomTransmitsOnlyOnTheSlice(t *testing.T) {
	for name, set := range map[string]func(*fakeIcom){
		"Drehknopf":    func(f *fakeIcom) { f.hz = 50100000 }, // the slice did not follow
		"PSK":          func(f *fakeIcom) { f.mode = 0x12 },
		"Delta-TX":     func(f *fakeIcom) { f.xit = 1 },
		"SUB":          func(f *fakeIcom) { f.sub = 1 },
		"Split":        func(f *fakeIcom) { f.split = 1 },
		"Split stumm":  func(f *fakeIcom) { f.split, f.mute = 1, map[byte]int{0x0F: 2} },
		"Split 1x weg": func(f *fakeIcom) { f.split, f.mute = 1, map[byte]int{0x0F: 1} },
	} {
		t.Run(name, func(t *testing.T) {
			b := startIcom(t, IcomModels[1], nil)
			b.f.with(func() { set(b.f) })
			for i := 0; i < 3; i++ {
				b.r.PTT(true)
				time.Sleep(700 * time.Millisecond)
			}
			b.f.with(func() {
				for _, c := range b.f.log {
					if bytes.Equal(c, []byte{0x1C, 0, 1}) {
						t.Fatal("getastet")
					}
				}
			})
		})
	}
}

// The first answer to PTT gets lost, the repeated command is refused.
func TestIcomLateAnswers(t *testing.T) {
	f := &fakeIcom{addr: 0x94, mute: map[byte]int{0x05: 1}}
	b := &civBus{p: f, addr: 0x94}
	go func() { // the lost FB arrives after all, during the second try
		time.Sleep(520 * time.Millisecond)
		f.with(func() { f.out = append(f.out, 0xFE, 0xFE, civMe, 0x94, 0xFB, 0xFD) })
	}()
	if err := b.set(append([]byte{0x05}, civFreq(7e6)...)...); err != nil {
		t.Fatal(err)
	}
	f.with(func() { f.refuseTX = true })
	if err := b.set(0x1C, 0, 1); err != errRefused {
		t.Errorf("verspätete Antwort für PTT gehalten: %v", err)
	}
}

type badLine struct{}

func (badLine) Set(bool) error { return io.ErrClosedPipe }
func (badLine) Close() error   { return nil }

func TestIcomKeyLineFails(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.kmu.Lock()
	b.r.line = badLine{}
	b.r.kmu.Unlock()
	if b.r.Key(true) || b.r.Key(false) {
		t.Error("defekte Tastleitung nicht gemeldet")
	}
	b.wait("neu geöffnet", func() bool { return b.r.Key(false) })
}

// Turned while transmitting: reported only after the end of the transmission,
// because the server ignores the dial until then.
func TestIcomDialAfterTransmission(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	sending, lost := false, false
	b.r.mu.Lock()
	changed, keyed := b.r.Changed, b.r.Keyed
	b.r.Changed = func(hz float64, mode string) { lost = lost || sending; changed(hz, mode) }
	b.r.Keyed = func(on bool) { sending = on; keyed(on) }
	b.r.mu.Unlock()
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	b.f.with(func() { b.f.hz = 7150000 })
	time.Sleep(300 * time.Millisecond)
	b.r.PTT(false)
	b.wait("Drehknopf", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.hz == 7150000 })
	b.end()
	if lost {
		t.Error("während des Sendens gemeldet, der Server hat es verworfen")
	}
}

// Pressed and released before the session looked: the server has to hear of the
// end, or it takes the radio for the transmitter and locks out the others.
func TestIcomShortPress(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.PTT(true)
	b.r.PTT(false)
	b.wait("Ende gemeldet", b.keyedOff)
}

// Taken but not transmitting, and released before that was noticed.
func TestIcomDeafShortPress(t *testing.T) {
	b := startIcom(t, IcomModels[0], func(f *fakeIcom, _ *Icom) { f.deafTX = true })
	b.r.PTT(true)
	b.radio("getastet", func(f *fakeIcom) bool {
		for _, c := range f.log {
			if bytes.Equal(c, []byte{0x1C, 0, 1}) {
				return true
			}
		}
		return false
	})
	b.r.PTT(false)
	b.wait("Ende gemeldet", b.keyedOff)
}

// The program ends while the antenna tuner works, and the radio goes on.
func TestIcomEndsTuning(t *testing.T) {
	for _, deaf := range []bool{false, true} {
		t.Run(fmt.Sprint(deaf), func(t *testing.T) {
			b := startIcom(t, IcomModels[0], func(f *fakeIcom, r *Icom) { f.keepsTuning = deaf })
			b.r.AntennaTuner(true)
			b.radio("stimmt ab", func(f *fakeIcom) bool { return f.at == 2 })
			b.end()
			if b.r.Owed() != deaf {
				t.Error("owed:", b.r.Owed())
			}
		})
	}
}

// The link breaks while the tuner works, which pauses just when it is back.
func TestIcomBackTuning(t *testing.T) {
	b := startIcom(t, IcomModels[0], nil)
	b.r.AntennaTuner(true)
	b.radio("stimmt ab", func(f *fakeIcom) bool { return f.at == 2 })
	b.f.with(func() { f := b.f; f.dead, f.tx = true, 0 })
	b.wait("getrennt", func() bool { return !b.r.Online() })
	b.f.with(func() { b.f.dead = false })
	b.radio("Tuner angehalten", func(f *fakeIcom) bool { return f.at == 0 })
	b.wait("wieder da", b.r.Online)
}
