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
	hwRSPdx  = 4
	hwRSP1B  = 6
	hwRSPdx2 = 7
)

var models = map[byte]string{hwRSP1: "RSP1", hwRSP1A: "RSP1A", hwRSPduo: "RSPduo", hwRSP1B: "RSP1B", hwRSP2: "RSP2", hwRSPdx: "RSPdx", hwRSPdx2: "RSPdx-R2"}

// lnaTable is the attenuation of each LNA state at hz, below 60 MHz, in dB (API specification 3.15, chapter 5).
func lnaTable(hw byte, hiZ bool, hz float64) []int {
	switch {
	case hw == hwRSPdx || hw == hwRSPdx2:
		switch {
		case hz < 12e6:
			return []int{0, 3, 6, 9, 12, 15, 24, 27, 30, 33, 36, 39, 42, 45, 48, 51, 54, 57, 60}
		case hz < 50e6:
			return []int{0, 3, 6, 9, 12, 15, 18, 24, 27, 30, 33, 36, 39, 42, 45, 48, 51, 54, 57, 60}
		}
		return []int{0, 3, 6, 9, 12, 20, 23, 26, 29, 32, 35, 38, 44, 47, 50, 53, 56, 59, 62, 65, 68, 71, 74, 77, 80}
	case hw == hwRSP1B && hz >= 50e6:
		return []int{0, 6, 12, 18, 20, 26, 32, 38, 57, 62}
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
	portB   bool // RSP2 and RSPdx: one tuner with several sockets
	portC   bool // RSPdx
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

// Device is one RSP. Want chooses it: auto, duo, rsp1, rsp2, dx or a serial number.
type Device struct {
	Want, Ant string // Ant: A, B, HiZ (RSPduo and RSP2) or C (RSPdx)
	PPM       float64

	mu    sync.Mutex
	state string
	freq  float64
	gain  int   // slider value: 60 minus the total gain reduction
	lna   []int // the table in use
	net   atomic.Uint64
	wake  chan struct{}
	last  atomic.Int64 // when samples last arrived, unix ms
	open  func() (api, error)
}

func New(want, ant string, ppm float64) (*Device, error) {
	d := &Device{Want: strings.ToLower(want), Ant: strings.ToLower(ant), PPM: ppm, freq: 14.35e6, gain: 10,
		lna: lnaTable(hwRSPduo, false, 14.35e6), wake: make(chan struct{}, 1), open: openAPI, state: "nicht verbunden"}
	switch d.Ant {
	case "a", "b", "c", "hiz":
	default:
		return nil, fmt.Errorf("sdrplay-ant = %q: möglich sind A, B, C und HiZ", ant)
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
			d.Want == "duo" && f.hw == hwRSPduo || d.Want == "rsp2pro" && f.hw == hwRSP2 || d.Want == "dx" && (f.hw == hwRSPdx || f.hw == hwRSPdx2) || d.Want == "rsp1" && (f.hw == hwRSP1A || f.hw == hwRSP1B)
		if !ok {
			continue
		}
		switch f.hw {
		case hwRSP1, hwRSP1A, hwRSP1B, hwRSP2, hwRSPduo, hwRSPdx, hwRSPdx2:
		default:
			unfit = cmp.Or(unfit, fmt.Errorf("SDRplay-Gerät mit der Kennung %d ist unbekannt", f.hw))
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
	dx := f.hw == hwRSPdx || f.hw == hwRSPdx2
	switch {
	case dx && d.Ant == "hiz":
		return fmt.Errorf("%s hat keinen Hi-Z-Eingang: bitte A, B oder C wählen", models[f.hw])
	case d.Ant == "c" && (f.hw == hwRSPduo || f.hw == hwRSP2):
		return fmt.Errorf("%s hat keinen Eingang C: bitte A, B oder HiZ wählen", models[f.hw])
	}
	switch f.hw {
	case hwRSPdx, hwRSPdx2:
		s.portB, s.portC = d.Ant == "b", d.Ant == "c"
	case hwRSPduo:
		s.hiZ = d.Ant == "hiz"
		if d.Ant == "b" {
			s.tuner = 2
		}
	case hwRSP2:
		s.hiZ, s.portB = d.Ant == "hiz", d.Ant == "b"
	}
	d.mu.Lock()
	s.freq = d.freq
	d.lna = lnaTable(f.hw, s.hiZ, s.freq)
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
	case hwRSP2, hwRSPdx, hwRSPdx2:
		ant = map[string]string{"a": ", Eingang A", "b": ", Eingang B", "c": ", Eingang C", "hiz": ", Hi-Z-Eingang"}[d.Ant]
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
		level := func(lna []int) bool {
			st, gr := split(60-wg, lna)
			if err := a.Gain(st, gr); err != nil {
				log.Printf("[sdrplay] Verstärkung: %v", err)
				return false
			}
			d.mu.Lock()
			d.lna = lna
			d.mu.Unlock()
			gain = wg
			return true
		}
		// Another band can have other LNA states. A state has to exist on both sides of the change.
		next := lnaTable(f.hw, s.hiZ, wf)
		if len(next) < len(lna) {
			if !level(next) {
				continue
			}
			lna = next
		}
		if wf != freq {
			if err := a.Freq(wf); err != nil {
				log.Printf("[sdrplay] Abstimmen: %v", err)
			} else {
				freq = wf
			}
		}
		if freq != wf { // still on the old band
			next = lna
		}
		if wg != gain || len(next) != len(lna) {
			level(next)
		}
	}
}
