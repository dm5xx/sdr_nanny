// Package sdrplay drives RSP receivers through SDRplay's API 3 service.
package sdrplay

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Rate is the complex sample rate; with the 6 MHz filter it covers any
// shortwave band whole. Twice that is an even fraction of the RX888's rate.
const Rate = 7.68e6

const (
	hwRSP1   = 1
	hwRSP1A  = 255
	hwRSP2   = 2 // also the RSP2pro
	hwRSPduo = 3
	hwRSP1B  = 6
)

var models = map[byte]string{hwRSP1: "RSP1", hwRSP1A: "RSP1A", hwRSPduo: "RSPduo", hwRSP1B: "RSP1B", hwRSP2: "RSP2", 4: "RSPdx", 7: "RSPdx-R2"}

// lnaTable is the attenuation of each LNA state below 60 MHz, in dB (API specification 3.15, chapter 5).
func lnaTable(hw byte, hiZ bool) []int {
	switch {
	case hw == hwRSP1:
		return []int{0, 24, 19, 43}
	case hiZ:
		return []int{0, 6, 12, 18, 37}
	case hw == hwRSP2:
		return []int{0, 10, 15, 21, 24, 34, 39, 45, 64}
	}
	return []int{0, 6, 12, 18, 37, 42, 61}
}

// split divides a total gain reduction between the LNA and the IF stage,
// keeping the IF stage near its middle.
func split(total int, lna []int) (state, gr int) {
	best := 1 << 30
	for i, l := range lna {
		g := min(max(total-l, 20), 59)
		cost := 100*abs(total-l-g) + abs(g-40)
		if cost < best {
			best, state, gr = cost, i, g
		}
	}
	return
}

func abs(x int) int { return max(x, -x) }

type found struct {
	hw     byte
	serial string
	free   bool
	index  int
}

type setup struct {
	tuner   int  // 1 = A, 2 = B
	portB   bool // RSP2: one tuner with two sockets
	hiZ     bool
	freq    float64
	ppm     float64
	lna, gr int
}

// api is the vendor library.
type api interface {
	List() ([]found, error)
	Start(f found, s setup, data func(i, q []int16), event func(removed bool, gain float64)) error
	Freq(hz float64) error
	Gain(lna, gr int) error
	Ack()   // housekeeping, called now and then
	Close() // stops and releases everything; always called
}

// Device is one RSP. Want chooses it: auto, duo, rsp1, rsp2 or a serial number.
type Device struct {
	Want, Ant string // Ant: A, B or HiZ (RSPduo and RSP2)
	PPM       float64

	mu    sync.Mutex
	state string
	freq  float64
	gain  int // slider value: 60 minus the total gain reduction
	lna   []int
	net   atomic.Uint64
	wake  chan struct{}
	last  atomic.Int64 // when samples last arrived, unix ms
	open  func() (api, error)
}

func New(want, ant string, ppm float64) (*Device, error) {
	d := &Device{Want: strings.ToLower(want), Ant: strings.ToLower(ant), PPM: ppm, freq: 14.35e6, gain: 10,
		lna: lnaTable(hwRSPduo, false), wake: make(chan struct{}, 1), open: openAPI, state: "nicht verbunden"}
	switch d.Ant {
	case "a", "b", "hiz":
	default:
		return nil, fmt.Errorf("sdrplay-ant = %q: möglich sind A, B und HiZ", ant)
	}
	return d, nil
}

func (d *Device) say(f string, a ...any) {
	m := fmt.Sprintf(f, a...)
	d.mu.Lock()
	new := m != d.state
	d.state = m
	d.mu.Unlock()
	if new {
		log.Printf("[sdrplay] %s", m)
	}
}

func (d *Device) State() string { d.mu.Lock(); defer d.mu.Unlock(); return d.state }

// Window of the 6 MHz filter; zero-IF tuners have a DC spike in the middle.
func (d *Device) Window() (use, show, off, least float64) { return 2.995e6, 3.84e6, 250e3, 3.2e6 }

func (d *Device) AutoMax() int { return 20 }

func (d *Device) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// SetCenter moves the tuner; it returns at once.
func (d *Device) SetCenter(hz float64) { d.mu.Lock(); d.freq = hz; d.mu.Unlock(); d.kick() }

func (d *Device) SetGain(db float64) error {
	d.mu.Lock()
	d.gain = int(math.Round(db))
	d.mu.Unlock()
	d.kick()
	return nil
}

func (d *Device) GainRange() (int, int) { return -40, 40 }

// FullScaleDBm: the API's gain value refers full scale to the antenna, but not
// calibrated; "trim" corrects it.
func (d *Device) FullScaleDBm() float64 { return 0 }

func (d *Device) NetGain() float64 {
	if g := math.Float64frombits(d.net.Load()); g != 0 {
		return g
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return float64(d.gain) + 40
}

func (d *Device) pick(l []found) (found, error) {
	var names []string
	var unfit error // why the first match cannot be used
	for _, f := range l {
		names = append(names, models[f.hw]+" "+f.serial)
		m := strings.ToLower(models[f.hw])
		ok := d.Want == "auto" || strings.EqualFold(d.Want, f.serial) || d.Want == m ||
			d.Want == "duo" && f.hw == hwRSPduo || d.Want == "rsp2pro" && f.hw == hwRSP2 || d.Want == "rsp1" && (f.hw == hwRSP1A || f.hw == hwRSP1B)
		if !ok {
			continue
		}
		switch f.hw {
		case hwRSP1, hwRSP1A, hwRSP1B, hwRSP2, hwRSPduo:
		default:
			unfit = cmp.Or(unfit, fmt.Errorf("%s wird nicht unterstützt (nur RSP1, RSP1A, RSP1B, RSP2, RSP2pro, RSPduo)", models[f.hw]))
			continue
		}
		if !f.free {
			unfit = cmp.Or(unfit, fmt.Errorf("%s ist von einem anderen Programm belegt", models[f.hw]))
			continue
		}
		return f, nil
	}
	if unfit != nil {
		return found{}, unfit
	}
	if len(l) == 0 {
		return found{}, errors.New("kein freies SDRplay-Gerät gefunden (eingesteckt? von SDRuno oder SDRconnect belegt?)")
	}
	return found{}, fmt.Errorf("sdrplay = %s passt auf keines der Geräte: %s", d.Want, strings.Join(names, ", "))
}

// Run delivers real samples at 2*Rate until stop closes.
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

func (d *Device) session(sink func([]int16), onState func(bool), stop <-chan struct{}) error {
	a, err := d.open()
	if err != nil {
		return err
	}
	defer a.Close()
	l, err := a.List()
	if err != nil {
		return err
	}
	f, err := d.pick(l)
	if err != nil {
		return err
	}
	s := setup{tuner: 1, ppm: d.PPM}
	switch f.hw {
	case hwRSPduo:
		s.hiZ = d.Ant == "hiz"
		if d.Ant == "b" {
			s.tuner = 2
		}
	case hwRSP2:
		s.hiZ, s.portB = d.Ant == "hiz", d.Ant == "b"
	}
	d.mu.Lock()
	d.lna = lnaTable(f.hw, s.hiZ)
	s.freq = d.freq
	gain := d.gain
	s.lna, s.gr = split(60-gain, d.lna)
	d.mu.Unlock()
	d.net.Store(0)
	d.last.Store(time.Now().UnixMilli())
	var conv Real
	gone := make(chan struct{}, 1)
	err = a.Start(f, s, func(i, q []int16) {
		d.last.Store(time.Now().UnixMilli())
		sink(conv.Convert(i, q))
	}, func(removed bool, g float64) {
		if removed {
			select {
			case gone <- struct{}{}:
			default:
			}
		} else {
			d.net.Store(math.Float64bits(g))
		}
	})
	if err != nil {
		return err
	}
	ant := ""
	switch f.hw {
	case hwRSPduo:
		ant = map[string]string{"a": ", Tuner A 50 Ω", "b": ", Tuner B 50 Ω", "hiz": ", Hi-Z-Eingang"}[d.Ant]
	case hwRSP2:
		ant = map[string]string{"a": ", Eingang A", "b": ", Eingang B", "hiz": ", Hi-Z-Eingang"}[d.Ant]
	}
	d.say("%s %s verbunden%s", models[f.hw], f.serial, ant)
	onState(true)
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	freq := s.freq
	for {
		select {
		case <-stop:
			return nil
		case <-gone:
			return errors.New("SDRplay-Gerät wurde abgezogen oder ist ausgefallen")
		case <-t.C:
			a.Ack()
			if time.Now().UnixMilli()-d.last.Load() > 2000 {
				return errors.New("SDRplay liefert keine Daten mehr")
			}
		case <-d.wake:
		}
		// A refused update is tried again at the next tick.
		d.mu.Lock()
		wf, wg, lna := d.freq, d.gain, d.lna
		d.mu.Unlock()
		if wf != freq {
			if err := a.Freq(wf); err != nil {
				log.Printf("[sdrplay] Abstimmen: %v", err)
			} else {
				freq = wf
			}
		}
		if wg != gain {
			st, gr := split(60-wg, lna)
			if err := a.Gain(st, gr); err != nil {
				log.Printf("[sdrplay] Verstärkung: %v", err)
			} else {
				gain = wg
			}
		}
	}
}
