package sdrplay

import (
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"strings"
	"sync"
	"testing"
	"time"
)

func level(x []int16, f float64) float64 { // dBFS of the real tone at f cycles/sample
	var s complex128
	var w float64
	for n, v := range x {
		h := .5 - .5*math.Cos(2*math.Pi*float64(n)/float64(len(x)))
		s += complex(float64(v)*h, 0) * cmplx.Exp(complex(0, -2*math.Pi*f*float64(n)))
		w += h
	}
	return 20 * math.Log10(2*cmplx.Abs(s)/w/32768+1e-12)
}

func TestReal(t *testing.T) {
	for _, f := range []float64{-3e6, -1.2345e6, 0, 40e3, 1e6, 3e6} {
		var r Real
		var out []int16
		n := 0
		for _, l := range []int{1344, 1, 7, 2000, 1343, 4000} { // odd lengths must not matter
			i, q := make([]int16, l), make([]int16, l)
			for k := range i {
				s, c := math.Sincos(2 * math.Pi * f / Rate * float64(n))
				i[k], q[k] = int16(math.Round(16384*c)), int16(math.Round(16384*s))
				n++
			}
			out = append(out, r.Convert(i, q)...)
		}
		out = out[400:]
		pos := (f + Rate/2) / (2 * Rate)
		want, image := level(out, pos), level(out, .5-pos)
		if math.Abs(want+6.02) > .05 {
			t.Errorf("%.0f Hz: Pegel %.2f dBFS statt -6.02", f, want)
		}
		if f != 0 && image > -80 {
			t.Errorf("%.0f Hz: Spiegel bei %.1f dBFS", f, image)
		}
	}
}

func TestSplit(t *testing.T) {
	for _, l := range [][]int{lnaTable(hwRSP1, false, 7e6), lnaTable(hwRSPduo, false, 7e6), lnaTable(hwRSPduo, true, 7e6), lnaTable(hwRSP2, false, 7e6), lnaTable(hwRSP2, true, 7e6),
		lnaTable(hwRSP1B, false, 50.3e6), lnaTable(hwRSPdx, false, 7e6), lnaTable(hwRSPdx, false, 14e6), lnaTable(hwRSPdx2, false, 50.3e6)} {
		for total := 20; total <= 59+l[len(l)-1]; total++ {
			s, g := split(total, l)
			if g < 20 || g > 59 || abs(l[s]+g-total) > 5 {
				t.Errorf("%v: %d dB -> Stufe %d, %d dB", l, total, s, g)
			}
		}
	}
}

type fake struct {
	mu     sync.Mutex
	list   []found
	freq   []float64
	gains  int
	order  []string // what Freq and Gain were asked for
	closed bool
	refuse int
	set    setup
	quit   chan struct{}
}

func (f *fake) List() ([]found, error) { return f.list, nil }
func (f *fake) Start(_ found, s setup, data func(i, q []int16), event func(bool, float64)) error {
	f.set = s
	event(false, 55)
	go func() {
		for {
			select {
			case <-f.quit:
				return
			case <-time.After(5 * time.Millisecond):
				data(make([]int16, 1344), make([]int16, 1344))
			}
		}
	}()
	return nil
}
func (f *fake) Freq(hz float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse > 0 {
		f.refuse--
		return errors.New("beschäftigt")
	}
	f.freq = append(f.freq, hz)
	f.order = append(f.order, fmt.Sprintf("%.0f MHz", hz/1e6))
	return nil
}
func (f *fake) Gain(st, gr int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gains++
	f.order = append(f.order, fmt.Sprintf("%d/%d", st, gr))
	return nil
}
func (f *fake) Ack()   {}
func (f *fake) Close() { close(f.quit); f.closed = true }

func TestDevice(t *testing.T) {
	f := &fake{list: []found{{hwRSP1A, "1111", true, 0}, {hwRSPduo, "2222", true, 1}}, quit: make(chan struct{}), refuse: 1}
	d, _ := New("duo", "HiZ", 0)
	d.open = func() (api, error) { return f, nil }
	d.SetCenter(7.35e6)
	stop, done := make(chan struct{}), make(chan struct{})
	var n int
	go func() { d.Run(func(x []int16) { n += len(x) }, func(bool) {}, stop); close(done) }()
	time.Sleep(200 * time.Millisecond)
	d.SetCenter(14.35e6) // refused once, then retried
	d.SetGain(-5)
	time.Sleep(900 * time.Millisecond)
	close(stop)
	<-done
	if !f.set.hiZ || f.set.freq != 7.35e6 || len(f.freq) != 1 || f.freq[0] != 14.35e6 || f.gains != 1 || !f.closed || n == 0 || d.NetGain() != 55 {
		t.Errorf("%+v n=%d net=%v", f, n, d.NetGain())
	}
	for ant, want := range map[string]setup{"A": {tuner: 1}, "B": {tuner: 1, portB: true}, "HiZ": {tuner: 1, hiZ: true}} {
		f := &fake{list: []found{{hwRSP1, "1", true, 0}, {hwRSP2, "3333", true, 1}}, quit: make(chan struct{})}
		d, _ := New("RSP2pro", ant, 0)
		d.open = func() (api, error) { return f, nil }
		stop, done := make(chan struct{}), make(chan struct{})
		go func() { d.Run(func([]int16) {}, func(bool) {}, stop); close(done) }()
		time.Sleep(50 * time.Millisecond)
		close(stop)
		<-done
		if f.set.tuner != want.tuner || f.set.portB != want.portB || f.set.hiZ != want.hiZ {
			t.Errorf("RSP2 %s: %+v", ant, f.set)
		}
	}
	d.Want = "auto" // the first ones cannot be used: take the next
	if g, err := d.pick([]found{{99, "4", true, 0}, {hwRSP1, "1", false, 1}, {hwRSP2, "2", true, 2}}); err != nil || g.serial != "2" {
		t.Errorf("%+v %v", g, err)
	}
	if _, err := d.pick([]found{{hwRSP1, "1", false, 0}}); err == nil || !strings.Contains(err.Error(), "belegt") {
		t.Error(err)
	}
	for want, ok := range map[string]bool{"rsp2": false, "auto": true, "rsp1": true, "2222": true, "rsp1a": true, "9999": false} {
		d.Want = want
		if _, err := d.pick(f.list); (err == nil) != ok {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// TestBands: the LNA states of an RSPdx depend on the band, and the driver never leaves one set that the band lacks.
func TestBands(t *testing.T) {
	f := &fake{list: []found{{hwRSPdx2, "7", true, 0}}, quit: make(chan struct{})}
	d, _ := New("dx", "C", 0)
	d.open = func() (api, error) { return f, nil }
	d.SetCenter(7.35e6)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { d.Run(func([]int16) {}, func(bool) {}, stop); close(done) }()
	step := func(f func()) { f(); time.Sleep(100 * time.Millisecond) }
	step(func() {})
	step(func() { d.SetCenter(3.75e6) })  // the same table: no change of gain
	step(func() { d.SetCenter(50.35e6) }) // more states: first the band
	step(func() { d.SetCenter(14.35e6) }) // fewer: first the gain
	step(func() { d.SetGain(-40) })
	close(stop)
	<-done
	if !f.set.portC || f.set.portB || f.set.hiZ || strings.Join(f.order, " ") != "4 MHz 50 MHz 3/41 3/41 14 MHz 19/40" {
		t.Errorf("%+v %q", f.set, f.order)
	}
	for hw, ant := range map[byte]string{hwRSPdx: "HiZ", hwRSP2: "C", hwRSPduo: "C"} {
		f := &fake{list: []found{{hw, "1", true, 0}}, quit: make(chan struct{})}
		d, _ := New("auto", ant, 0)
		d.open = func() (api, error) { return f, nil }
		if err := d.session(nil, nil, nil); err == nil || !strings.Contains(err.Error(), "Eingang") {
			t.Errorf("%s an %s: %v", ant, models[hw], err)
		}
	}
}
