package rx888

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// Vendor requests of the SDDC / ringof firmware family.
const (
	cmdStart      = 0xAA
	cmdStop       = 0xAB
	cmdTest       = 0xAC
	cmdGPIO       = 0xAD
	cmdReset      = 0xB1
	cmdStartADC   = 0xB2
	cmdSetArg     = 0xB6
	cmdTunerStby  = 0xB8
	cmdFX3Memory  = 0xA0 // boot ROM: read/write RAM, jump
	argAttenuator = 10
	argVGA        = 11

	gpioDither = 1 << 6
	gpioBiasHF = 1 << 8
)

// FullScaleDBm is the antenna level that just fills the ADC at 0 dB net gain
// (value measured by the ka9q-radio project).
const FullScaleDBm = 1.4

// Net gain range offered to the operator, dB.
const (
	GainMin = -30
	GainMax = 34
)

// Device is one RX888 mk2 with automatic (re)connection.
type Device struct {
	Rate     uint32
	Firmware []byte
	Dither   bool
	BiasTee  bool

	mu   sync.Mutex
	usb  usbDev
	want float64

	Net     atomic.Uint64 // actual net gain in dB, float64 bits
	Samples atomic.Int64
	state   atomic.Value // string
}

func (d *Device) State() string {
	s, _ := d.state.Load().(string)
	return s
}

func (d *Device) say(f string, a ...any) {
	s := fmt.Sprintf(f, a...)
	if d.State() != s {
		d.state.Store(s)
		log.Print("[rx888] ", s)
	}
}

// Run streams samples into sink until stop closes, reconnecting as needed.
// onState reports connection changes.
func (d *Device) Run(sink func([]int16), onState func(bool), stop <-chan struct{}) {
	for {
		err := d.session(sink, onState, stop)
		onState(false)
		select {
		case <-stop:
			return
		default:
		}
		if err != nil {
			d.say("%v – neuer Versuch alle 2 s", err)
		}
		select {
		case <-stop:
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (d *Device) open() (usbDev, error) {
	u, err := openUSB(pidApp)
	if err == nil || !errors.Is(err, errNotFound) {
		return u, err
	}
	b, err := openUSB(pidBoot)
	if err != nil {
		return nil, err
	}
	d.say("lade Firmware (%d Byte)", len(d.Firmware))
	err = upload(b, d.Firmware)
	b.Close()
	if err != nil {
		return nil, fmt.Errorf("Firmware-Upload fehlgeschlagen: %w", err)
	}
	// The device drops off the bus and comes back with another product ID.
	for range 40 {
		time.Sleep(200 * time.Millisecond)
		if u, err = openUSB(pidApp); err == nil {
			time.Sleep(200 * time.Millisecond)
			return u, nil
		}
	}
	return nil, fmt.Errorf("Firmware geladen, aber: %w", err)
}

// upload writes an FX3 image ("CY" format) into RAM and starts it.
func upload(u usbDev, img []byte) error {
	secs, entry, err := parseImage(img)
	if err != nil {
		return err
	}
	back := make([]byte, 4096)
	for _, s := range secs {
		for off := 0; off < len(s.data); off += 4096 {
			b := s.data[off:min(off+4096, len(s.data))]
			a := s.addr + uint32(off)
			if err := u.Control(false, cmdFX3Memory, uint16(a), uint16(a>>16), b); err != nil {
				return err
			}
			if err := u.Control(true, cmdFX3Memory, uint16(a), uint16(a>>16), back[:len(b)]); err != nil {
				return err
			}
			if !bytes.Equal(b, back[:len(b)]) {
				return fmt.Errorf("Prüflesen bei %#x fehlgeschlagen", a)
			}
		}
	}
	// The jump often fails to complete because the device is already gone.
	_ = u.Control(false, cmdFX3Memory, uint16(entry), uint16(entry>>16), nil)
	return nil
}

type section struct {
	addr uint32
	data []byte
}

func parseImage(b []byte) (secs []section, entry uint32, err error) {
	bad := errors.New("ungültige Firmware-Datei")
	if len(b) < 16 || b[0] != 'C' || b[1] != 'Y' || b[3] != 0xB0 {
		return nil, 0, bad
	}
	p, sum := 4, uint32(0)
	for {
		if p+8 > len(b) {
			return nil, 0, bad
		}
		n, a := binary.LittleEndian.Uint32(b[p:]), binary.LittleEndian.Uint32(b[p+4:])
		p += 8
		if n == 0 {
			if p+4 > len(b) || binary.LittleEndian.Uint32(b[p:]) != sum {
				return nil, 0, errors.New("Prüfsumme der Firmware-Datei falsch")
			}
			return secs, a, nil
		}
		if uint64(n)*4 > uint64(len(b)-p) {
			return nil, 0, bad
		}
		s := b[p : p+int(n)*4]
		for i := 0; i < len(s); i += 4 {
			sum += binary.LittleEndian.Uint32(s[i:])
		}
		secs = append(secs, section{a, s})
		p += len(s)
	}
}

func cmd32(u usbDev, c uint8, v uint32) error {
	return u.Control(false, c, 0, 0, binary.LittleEndian.AppendUint32(nil, v))
}

func (d *Device) session(sink func([]int16), onState func(bool), stop <-chan struct{}) error {
	u, err := d.open()
	if err != nil {
		return err
	}
	defer u.Close()
	if s := u.Speed(); s > 0 && s < 5000 {
		return fmt.Errorf("RX888 hängt nur an USB 2 (%d Mbit/s) – bitte blaue USB-3-Buchse und USB-3-Kabel benutzen", s)
	}
	_ = cmd32(u, cmdStop, 0) // in case the last program left it running
	info := make([]byte, 4)
	fw := "?"
	if u.Control(true, cmdTest, 0, 0, info) == nil {
		fw = fmt.Sprintf("%d.%d", info[1], info[2])
	}
	var gpio uint32
	if d.Dither {
		gpio |= gpioDither
	}
	if d.BiasTee {
		gpio |= gpioBiasHF
	}
	time.Sleep(5 * time.Millisecond)
	if err := cmd32(u, cmdGPIO, gpio); err != nil {
		return fmt.Errorf("RX888 antwortet nicht: %w", err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := cmd32(u, cmdStartADC, d.Rate); err != nil {
		_ = cmd32(u, cmdReset, 0) // back to the boot ROM; next attempt reloads
		return fmt.Errorf("ADC-Takt lässt sich nicht einstellen: %w", err)
	}
	time.Sleep(5 * time.Millisecond)
	d.mu.Lock()
	d.usb = u
	err = d.applyGain()
	d.mu.Unlock()
	defer func() { d.mu.Lock(); d.usb = nil; d.mu.Unlock() }()
	if err != nil {
		return fmt.Errorf("Verstärkung lässt sich nicht einstellen: %w", err)
	}

	first := true
	var odd []byte // a transfer that ends in half a sample
	start := time.Now()
	err = u.Stream(24, 256<<10, func() error {
		if err := cmd32(u, cmdStart, 0); err != nil {
			_ = cmd32(u, cmdReset, 0)
			return fmt.Errorf("RX888 startet nicht: %w", err)
		}
		_ = cmd32(u, cmdTunerStby, 0) // unknown to newer firmware; harmless
		return nil
	}, func(b []byte) {
		if first {
			first = false
			d.say("verbunden (%s, Firmware %s, %.2f MS/s)", u.Describe(), fw, float64(d.Rate)/1e6)
			onState(true)
		}
		if len(odd) > 0 || len(b)&1 != 0 {
			odd = append(odd, b...)
			b = odd[:len(odd)&^1]
			defer func(n int) { odd = odd[:copy(odd, odd[n:])] }(len(b))
			if len(b) == 0 {
				return
			}
		}
		s := unsafe.Slice((*int16)(unsafe.Pointer(&b[0])), len(b)/2)
		d.Samples.Add(int64(len(s)))
		sink(s)
	}, stop)
	_ = cmd32(u, cmdStop, 0)
	if err != nil && first && time.Since(start) < 5*time.Second {
		_ = cmd32(u, cmdReset, 0) // never delivered anything: start over cleanly
	}
	return err
}

// AD8370 gain codes: 7-bit vernier plus a high-gain bit.
func codeToGain(c int) float64 {
	g := .055744 * float64(c&127)
	if c&128 != 0 {
		g *= 7.079458
	}
	return 20 * math.Log10(g)
}

func gainToCode(db float64) int {
	hi, k := 0, .055744
	if db >= 0 {
		hi, k = 128, k*7.079458
	}
	return min(max(int(math.Round(math.Pow(10, db/20)/k)), 1), 127) | hi
}

// splitGain distributes a net gain: the VGA stays at or above 1.5 dB, where its
// intermodulation is good, and the attenuator does the rest, including the odd
// half decibels the coarse VGA steps leave at low gain.
func splitGain(net float64) (vga int, att int, actual float64) {
	vga = gainToCode(max(net, 1.5))
	for codeToGain(vga) < net-.1 && vga < 255 {
		vga++
	}
	att = min(max(int(math.Round((codeToGain(vga)-net)*2)), 0), 63)
	return vga, att, codeToGain(vga) - float64(att)/2
}

// SetGain sets the net front-end gain in dB; it is remembered across reconnects.
func (d *Device) SetGain(net float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.want = min(max(net, GainMin), GainMax)
	return d.applyGain()
}

func (d *Device) applyGain() error {
	vga, att, actual := splitGain(d.want)
	if d.usb != nil {
		z := []byte{0}
		if err := d.usb.Control(false, cmdSetArg, uint16(att), argAttenuator, z); err != nil {
			return err
		}
		if err := d.usb.Control(false, cmdSetArg, uint16(vga), argVGA, z); err != nil {
			return err
		}
	}
	d.Net.Store(math.Float64bits(actual))
	return nil
}
