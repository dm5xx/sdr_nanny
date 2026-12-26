// Package airspyhf drives the Airspy HF+ and the Airspy HF+ Discovery through
// the maker's library (app/airspyhf, built as airspyhf.dll).
package airspyhf

import (
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rx888flex/dsp"
)

const (
	Rate = 768000 // complex; both models offer it
	Out  = 7.68e6 // of the real stream handed on
	// The makers promise 660 kHz free of aliases at this rate.
	use, show = 300e3, 330e3
	maxHz     = 31e6
)

// Model tells the two apart. Either is driven the same way.
type Model struct {
	Key, Name, Antenna string
	board              uint32 // airspyhf_board_id
}

var Models = []Model{
	{"airspyhf", "Airspy HF+", "AIRSPYHF", 1},
	{"discovery", "Airspy HF+ Discovery", "DISCOVERY", 2},
}

type sample struct{ re, im float32 }

// api is the maker's library with one device.
type api interface {
	List() ([]uint64, error)
	Open(serial uint64) (board uint32, err error)
	Start(rate uint32, data func(x []sample, dropped uint64)) error
	Freq(hz float64) error
	Gain(att int, lna bool) error // att in steps of 6 dB
	Close()                       // stops, too; may be called twice
}

// Device is one receiver. Run looks for it until it is there.
type Device struct {
	Model  Model
	Serial uint64 // 0 = any
	PPM    float64

	mu    sync.Mutex
	state string
	freq  float64
	gain  int
	wake  chan struct{}
	last  atomic.Int64 // when samples last arrived, unix ms
	open  func() (api, error)

	// Other models that are in use, too: this one leaves theirs alone.
	Others []Model
}

// ParseSerial reads the hexadecimal number printed by the maker's tools; empty is any.
func ParseSerial(s string) (uint64, error) {
	s = strings.TrimPrefix(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "AIRSPYHF SN:"), "0X")
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(s, 16, 64)
	if err != nil {
		return 0, fmt.Errorf("%q ist keine Seriennummer (hexadezimal, z. B. 3B528D80DD1B15E3)", s)
	}
	return v, nil
}

func New(m Model, serial uint64, ppm float64) *Device {
	return &Device{Model: m, Serial: serial, PPM: ppm, state: "nicht verbunden", freq: 14.1e6, wake: make(chan struct{}, 1), open: openAPI}
}

// taken keeps two devices of this program apart.
var taken struct {
	sync.Mutex
	serials map[uint64]bool
}

func (d *Device) say(f string, a ...any) {
	m := fmt.Sprintf(f, a...)
	d.mu.Lock()
	news := m != d.state
	d.state = m
	d.mu.Unlock()
	if news {
		log.Printf("[%s] %s", d.Model.Key, m)
	}
}

func (d *Device) State() string { d.mu.Lock(); defer d.mu.Unlock(); return d.state }

func (d *Device) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// SetCenter moves the tuner; it returns at once.
func (d *Device) SetCenter(hz float64) { d.mu.Lock(); d.freq = hz; d.mu.Unlock(); d.kick() }

func (d *Device) Window() (float64, float64, float64, float64) { return use, show, 0, show }
func (d *Device) MaxHz() float64                               { return maxHz }

// The gain slider works the attenuator (8 steps of 6 dB) and, above 0, the
// preamplifier. The automatic of the device stays off: it would change the
// levels without telling.
func (d *Device) GainRange() (int, int) { return -48, 6 }
func (d *Device) AutoMax() int          { return 6 }

// FullScaleDBm is not calibrated; "trim" corrects it.
func (d *Device) FullScaleDBm() float64 { return 0 }

// split turns the slider into settings of the device.
func split(gain int) (att int, lna bool) {
	return min(max(int(math.Round(float64(-gain)/6)), 0), 8), gain >= 3
}

// NetGain: the device itself takes the preamplifier out of the samples again.
func (d *Device) NetGain() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	att, _ := split(d.gain)
	return -6 * float64(att)
}

func (d *Device) SetGain(db float64) error {
	d.mu.Lock()
	d.gain = int(math.Round(db))
	d.mu.Unlock()
	d.kick()
	return nil
}

// Run delivers real samples at Out until stop closes.
func (d *Device) Run(sink func([]int16), onState func(bool), stop <-chan struct{}) {
	for {
		err := d.session(sink, onState, stop)
		onState(false)
		select {
		case <-stop:
			return
		default:
		}
		d.say("%v", err)
		select {
		case <-stop:
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (d *Device) others(board uint32) bool {
	return slices.ContainsFunc(d.Others, func(m Model) bool { return m.board == board })
}

// pick opens the wanted device: the serial number decides, else the model, else
// whichever is free, because old firmware may not tell its model.
func (d *Device) pick(a api) (uint64, error) {
	l, err := a.List()
	if err != nil {
		return 0, err
	}
	taken.Lock()
	defer taken.Unlock()
	if taken.serials == nil {
		taken.serials = map[uint64]bool{}
	}
	var last error
	for _, exact := range []bool{true, false} {
		for _, s := range l {
			if taken.serials[s] || d.Serial != 0 && s != d.Serial {
				continue
			}
			b, err := a.Open(s)
			if err != nil {
				last = err
				continue
			}
			if d.Serial == 0 && b != d.Model.board && (exact || d.others(b)) {
				a.Close()
				continue
			}
			taken.serials[s] = true
			return s, nil
		}
	}
	switch {
	case last != nil:
		return 0, fmt.Errorf("%s lässt sich nicht öffnen – von einem anderen Programm belegt? (%w)", d.Model.Name, last)
	case len(l) > 0 && d.Serial != 0:
		return 0, fmt.Errorf("kein Gerät mit der Seriennummer %016X", d.Serial)
	}
	return 0, fmt.Errorf("%s nicht gefunden: nicht angesteckt, ohne Treiber oder von einem anderen Programm belegt", d.Model.Name)
}

func (d *Device) session(sink func([]int16), onState func(bool), stop <-chan struct{}) error {
	a, err := d.open()
	if err != nil {
		return err
	}
	defer a.Close()
	serial, err := d.pick(a)
	if err != nil {
		return err
	}
	defer func() {
		a.Close() // before another one may take it
		taken.Lock()
		delete(taken.serials, serial)
		taken.Unlock()
	}()
	up := dsp.NewRealUp(Out/Rate, 1)
	var i, q []float32
	d.last.Store(time.Now().UnixMilli())
	var lost atomic.Uint64
	err = a.Start(Rate, func(x []sample, dropped uint64) {
		d.last.Store(time.Now().UnixMilli())
		lost.Add(dropped)
		i, q = i[:0], q[:0]
		for _, s := range x {
			i, q = append(i, s.re*32768), append(q, s.im*32768)
		}
		sink(up.Run(i, q))
	})
	if err != nil {
		return err
	}
	var freq float64
	gain := math.MinInt
	set := func() error {
		d.mu.Lock()
		f, g := d.freq, d.gain
		d.mu.Unlock()
		if f != freq {
			if err := a.Freq(f * (1 + d.PPM*1e-6)); err != nil {
				return err
			}
			freq = f
		}
		if g != gain {
			if err := a.Gain(split(g)); err != nil {
				return err
			}
			gain = g
		}
		return nil
	}
	if err := set(); err != nil {
		return err
	}
	d.say("%s %016X verbunden", d.Model.Name, serial)
	onState(true)
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for n, failed := 0, 0; ; {
		select {
		case <-stop:
			return nil
		case <-t.C:
			if time.Now().UnixMilli()-d.last.Load() > 2000 {
				return errors.New(d.Model.Name + " liefert keine Daten mehr")
			}
			if n++; n%20 == 0 {
				if l := lost.Swap(0); l > 0 {
					log.Printf("[%s] %d Abtastwerte verloren – USB-Buchse, Kabel und Hub prüfen", d.Model.Key, l)
				}
			}
		case <-d.wake:
		}
		if err := set(); err != nil {
			if failed++; failed >= 4 { // the display is wrong as long as the tuner does not follow
				return err
			}
			log.Printf("[%s] %v", d.Model.Key, err) // tried again at the next tick
		} else {
			failed = 0
		}
	}
}
