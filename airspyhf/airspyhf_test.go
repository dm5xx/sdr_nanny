package airspyhf

import (
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

// bus plays the library with some devices plugged in.
type bus struct {
	mu     sync.Mutex
	boards map[uint64]uint32
	open   map[uint64]bool
}

type fake struct {
	b      *bus
	serial uint64
	quit   chan struct{}
	ended  chan struct{} // as in the library: nothing arrives after Close
	mu     sync.Mutex
	hz     float64
	att    int
	lna    bool
}

func (f *fake) List() (l []uint64, _ error) {
	f.b.mu.Lock()
	defer f.b.mu.Unlock()
	for s := uint64(1); s < 10; s++ {
		if _, ok := f.b.boards[s]; ok {
			l = append(l, s)
		}
	}
	return
}
func (f *fake) Open(s uint64) (uint32, error) {
	f.b.mu.Lock()
	defer f.b.mu.Unlock()
	if f.b.open[s] {
		return 0, errors.New("belegt")
	}
	f.b.open[s], f.serial = true, s
	return f.b.boards[s], nil
}
func (f *fake) Start(rate uint32, data func([]sample, uint64)) error {
	quit, ended := make(chan struct{}), make(chan struct{})
	f.quit, f.ended = quit, ended
	go func() { // a carrier 100 kHz above the middle, half of full scale
		defer close(ended)
		x := make([]sample, 4096)
		for n := 0; ; {
			for i := range x {
				s, c := math.Sincos(2 * math.Pi * 100e3 * float64(n%Rate) / Rate)
				x[i] = sample{float32(c / 2), float32(s / 2)}
				n++
			}
			select {
			case <-quit:
				return
			case <-time.After(5 * time.Millisecond):
				data(x, 0)
			}
		}
	}()
	return nil
}
func (f *fake) Freq(hz float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if hz > 20e6 {
		return errors.New("lässt sich nicht abstimmen")
	}
	f.hz = hz
	return nil
}
func (f *fake) Gain(a int, l bool) error {
	f.mu.Lock()
	f.att, f.lna = a, l
	f.mu.Unlock()
	return nil
}
func (f *fake) Close() {
	if f.quit != nil {
		close(f.quit)
		<-f.ended
		f.quit = nil
	}
	f.b.mu.Lock()
	delete(f.b.open, f.serial)
	f.b.mu.Unlock()
	f.serial = 0
}

func run(t *testing.T, d *Device, b *bus) (f *fake, samples func() []int16, end func()) {
	f = &fake{b: b}
	d.open = func() (api, error) { return f, nil }
	var mu sync.Mutex
	var got []int16
	stop, done, on := make(chan struct{}), make(chan struct{}), make(chan bool, 10)
	go func() {
		d.Run(func(x []int16) { mu.Lock(); got = append(got, x...); mu.Unlock() }, func(v bool) { on <- v }, stop)
		close(done)
	}()
	select {
	case <-on:
	case <-time.After(5 * time.Second):
		t.Fatal("meldet sich nicht")
	}
	return f, func() []int16 { mu.Lock(); defer mu.Unlock(); return append([]int16(nil), got...) }, func() { close(stop); <-done }
}

func TestStream(t *testing.T) {
	b := &bus{boards: map[uint64]uint32{1: 1}, open: map[uint64]bool{}}
	d := New(Models[0], 0, 10)
	d.SetCenter(7e6)
	d.SetGain(-13)
	f, samples, end := run(t, d, b)
	time.Sleep(300 * time.Millisecond)
	f.mu.Lock()
	if math.Abs(f.hz-7000070) > .1 || f.att != 2 || f.lna || d.NetGain() != -12 {
		t.Errorf("%.1f Hz, %d Stufen, %v, %.0f dB", f.hz, f.att, f.lna, d.NetGain())
	}
	f.mu.Unlock()
	d.SetGain(6)
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	if f.att != 0 || !f.lna || d.NetGain() != 0 {
		t.Error("Vorverstärker geht nicht an")
	}
	f.mu.Unlock()
	end()
	x := samples()[1000:]
	x = x[:len(x)/768*768]
	level := func(hz float64) float64 {
		var c, s float64
		for i, v := range x {
			a := 2 * math.Pi * hz * float64(i) / Out
			c += float64(v) * math.Cos(a)
			s += float64(v) * math.Sin(a)
		}
		return 20 * math.Log10(2*math.Hypot(c, s)/float64(len(x))/32768+1e-9)
	}
	if v := level(Out/4 + 100e3); math.Abs(v+6) > .3 {
		t.Errorf("Träger bei %.2f dBFS statt -6", v)
	}
	if v := level(Out/4 - 100e3); v > -60 {
		t.Errorf("Spiegel bei %.1f dBFS", v)
	}
	if len(b.open) != 0 {
		t.Error("Gerät bleibt offen")
	}
}

// Both models at once, plugged in the wrong order: each gets its own.
func TestPick(t *testing.T) {
	b := &bus{boards: map[uint64]uint32{1: 2, 2: 1}, open: map[uint64]bool{}}
	h, _, endH := run(t, New(Models[0], 0, 0), b)
	d, _, endD := run(t, New(Models[1], 0, 0), b)
	if h.serial != 2 || d.serial != 1 {
		t.Errorf("HF+ hat %d, Discovery hat %d", h.serial, d.serial)
	}
	third := New(Models[0], 0, 0)
	_, _, end := run(t, third, b)
	time.Sleep(50 * time.Millisecond)
	if !strings.Contains(third.State(), "nicht gefunden") {
		t.Errorf("drittes Gerät: %s", third.State())
	}
	end()
	endH()
	endD()
	// A device that does not tell its model is still good.
	b.boards = map[uint64]uint32{5: 0}
	x := New(Models[1], 0, 0)
	f, _, end := run(t, x, b)
	if f.serial != 5 {
		t.Errorf("unbekanntes Modell: %s", x.State())
	}
	end()
	x = New(Models[1], 7, 0)
	_, _, end = run(t, x, b)
	time.Sleep(50 * time.Millisecond)
	if !strings.Contains(x.State(), "Seriennummer") {
		t.Error(x.State())
	}
	end()
}

// With both switched on and only one there, the other does not take it.
func TestPickLeavesOthers(t *testing.T) {
	b := &bus{boards: map[uint64]uint32{1: 2}, open: map[uint64]bool{}}
	h := New(Models[0], 0, 0)
	h.Others = Models[1:]
	_, _, endH := run(t, h, b)
	time.Sleep(50 * time.Millisecond)
	if !strings.Contains(h.State(), "nicht gefunden") {
		t.Errorf("HF+: %s", h.State())
	}
	d := New(Models[1], 0, 0)
	d.Others = Models[:1]
	f, _, endD := run(t, d, b)
	if f.serial != 1 {
		t.Errorf("Discovery: %s", d.State())
	}
	endH()
	endD()
}

// A tuner that does not follow must not look as if it did.
func TestTuningFails(t *testing.T) {
	b := &bus{boards: map[uint64]uint32{1: 1}, open: map[uint64]bool{}}
	d := New(Models[0], 0, 0)
	_, _, end := run(t, d, b)
	d.SetCenter(25e6)
	for i := 0; !strings.Contains(d.State(), "nicht abstimmen"); i++ {
		if time.Sleep(50 * time.Millisecond); i > 80 {
			t.Fatal(d.State())
		}
	}
	end()
}

func TestParseSerial(t *testing.T) {
	for s, want := range map[string]uint64{"": 0, "0x3B528D80DD1B15E3": 0x3B528D80DD1B15E3, " airspyhf sn:3b52 ": 0x3B52} {
		if v, err := ParseSerial(s); err != nil || v != want {
			t.Errorf("%q: %X %v", s, v, err)
		}
	}
	if _, err := ParseSerial("COM5"); err == nil {
		t.Error("Unsinn angenommen")
	}
}
