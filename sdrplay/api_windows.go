package sdrplay

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// Offsets into the structures of sdrplay_api.h 3.15, taken from a C compiler
// (all types have the same size on 64-bit Windows and Linux).
const (
	devSize   = 96
	devHW     = 64
	devTuner  = 68
	devMode   = 72
	devValid  = 76
	devHandle = 88

	parPPM = 0
	parFs  = 8

	rxBW     = 0
	rxIF     = 4
	rxLO     = 8
	rxGR     = 12
	rxLNA    = 16
	rxMinGR  = 20
	rxGain   = 24
	rxRF     = 40
	rxAGC    = 80
	rxAMPort = 128

	rx2BiasT   = 108 // rsp2TunerParams
	rx2AMPort  = 112
	rx2Antenna = 116
	rx2Notch   = 120

	devDxHDR     = 52 // rspDxParams, in the device parameters
	devDxBiasT   = 53
	devDxAntenna = 56
	devDxNotch   = 60
	devDxDAB     = 61

	updGr     = 0x00008000
	updFrf    = 0x00020000
	updAMPort = 0x10000000
)

type lib struct {
	h    *syscall.DLL
	proc map[string]*syscall.Proc
}

type winAPI struct {
	l        *lib
	opened   bool
	locked   bool
	selected bool
	running  bool
	devs     []byte
	dev      []byte // the selected entry of devs
	rx       unsafe.Pointer
	tuner    uintptr
	pin      runtime.Pinner
}

var loaded *lib

func load() (*lib, error) {
	if loaded != nil {
		return loaded, nil
	}
	var h *syscall.DLL
	var err error
	for _, e := range []string{"ProgramW6432", "ProgramFiles"} {
		p := os.Getenv(e)
		if p == "" {
			continue
		}
		if h, err = syscall.LoadDLL(filepath.Join(p, "SDRplay", "API", "x64", "sdrplay_api.dll")); err == nil {
			break
		}
	}
	if h == nil {
		return nil, fmt.Errorf("SDRplay-API nicht installiert (sdrplay.com, „API 3.15“): %v", err)
	}
	l := &lib{h: h, proc: map[string]*syscall.Proc{}}
	for _, n := range []string{"Open", "Close", "LockDeviceApi", "UnlockDeviceApi", "GetDevices", "SelectDevice", "ReleaseDevice",
		"GetDeviceParams", "Init", "Uninit", "Update", "GetErrorString"} {
		if l.proc[n], err = h.FindProc("sdrplay_api_" + n); err != nil {
			return nil, err
		}
	}
	loaded = l
	return l, nil
}

func (a *winAPI) call(n string, args ...uintptr) error {
	r, _, _ := a.l.proc[n].Call(args...)
	if e := uint32(r); e != 0 {
		msg := ""
		if p, _, _ := a.l.proc["GetErrorString"].Call(uintptr(e)); p != 0 {
			for b := *(*unsafe.Pointer)(unsafe.Pointer(&p)); len(msg) < 200 && *(*byte)(b) != 0; b = unsafe.Add(b, 1) {
				msg += string(rune(*(*byte)(b)))
			}
		}
		return fmt.Errorf("sdrplay_api_%s: %s (%d)", n, msg, e)
	}
	return nil
}

func openAPI() (api, error) {
	l, err := load()
	if err != nil {
		return nil, err
	}
	a := &winAPI{l: l}
	if err := a.call("Open"); err != nil {
		return nil, fmt.Errorf("%w – läuft der Dienst „SDRplay API Service“?", err)
	}
	a.opened = true
	return a, nil
}

func (a *winAPI) List() ([]found, error) {
	if err := a.call("LockDeviceApi"); err != nil {
		return nil, err
	}
	a.locked = true
	const n = 16
	// 8-byte aligned, and in place for as long as the device is selected
	mem := make([]uint64, n*devSize/8)
	a.pin.Pin(&mem[0])
	a.devs = unsafe.Slice((*byte)(unsafe.Pointer(&mem[0])), n*devSize)
	var cnt uint32
	if err := a.call("GetDevices", uintptr(unsafe.Pointer(&mem[0])), uintptr(unsafe.Pointer(&cnt)), n); err != nil {
		return nil, err
	}
	var out []found
	for i := range int(min(cnt, n)) {
		d := a.devs[i*devSize:][:devSize]
		s, _, _ := bytes.Cut(d[:64], []byte{0})
		// an RSPduo in use by someone else offers only the slave mode
		free := d[devValid] != 0 && (d[devHW] != hwRSPduo || *u32(d, devMode)&1 != 0)
		out = append(out, found{hw: d[devHW], serial: string(s), free: free, index: i})
	}
	return out, nil
}

func u32(b []byte, o int) *uint32 { return (*uint32)(unsafe.Pointer(&b[o])) }

func (a *winAPI) handle() uintptr { return *(*uintptr)(unsafe.Pointer(&a.dev[devHandle])) }

type sinks struct {
	data  func(i, q []int16)
	event func(bool, float64)
}

// The API calls back on its own thread; there is one device per process.
var active atomic.Pointer[sinks]
var overload atomic.Bool

var streamCB = syscall.NewCallback(func(xi, xq *int16, _ unsafe.Pointer, n, reset, _ uintptr) uintptr {
	if s := active.Load(); s != nil && uint32(n) > 0 {
		s.data(unsafe.Slice(xi, uint32(n)), unsafe.Slice(xq, uint32(n)))
	}
	return 0
})

var idleCB = syscall.NewCallback(func(_, _, _, _, _, _ uintptr) uintptr { return 0 })

var eventCB = syscall.NewCallback(func(id, _ uintptr, p unsafe.Pointer, _ uintptr) uintptr {
	s := active.Load()
	if s == nil {
		return 0
	}
	switch uint32(id) {
	case 0:
		s.event(false, *(*float64)(unsafe.Add(p, 8)))
	case 1: // has to be acknowledged, but not from inside the callback
		overload.Store(true)
	case 2, 4:
		s.event(true, 0)
	}
	return 0
})

func (a *winAPI) Start(f found, s setup, data func(i, q []int16), event func(bool, float64)) error {
	a.dev = a.devs[f.index*devSize:][:devSize]
	a.tuner = uintptr(s.tuner)
	if f.hw == hwRSPduo {
		*u32(a.dev, devTuner) = uint32(s.tuner)
		*u32(a.dev, devMode) = 1 // single tuner
	}
	if err := a.call("SelectDevice", uintptr(unsafe.Pointer(&a.dev[0]))); err != nil {
		return err
	}
	a.selected = true
	a.call("UnlockDeviceApi")
	a.locked = false
	var par *[3]unsafe.Pointer // device, channel A, channel B
	if err := a.call("GetDeviceParams", a.handle(), uintptr(unsafe.Pointer(&par))); err != nil {
		return err
	}
	if par == nil || par[0] == nil || par[s.tuner] == nil {
		return errors.New("SDRplay-API liefert keine Geräteparameter")
	}
	dev, rx := par[0], par[s.tuner]
	a.rx = rx
	*(*float64)(unsafe.Add(dev, parPPM)) = s.ppm
	*(*float64)(unsafe.Add(dev, parFs)) = Rate
	*(*int32)(unsafe.Add(rx, rxBW)) = 6000
	*(*int32)(unsafe.Add(rx, rxIF)) = 0
	*(*int32)(unsafe.Add(rx, rxLO)) = 1
	*(*int32)(unsafe.Add(rx, rxGR)) = int32(s.gr)
	*(*byte)(unsafe.Add(rx, rxLNA)) = byte(s.lna)
	*(*int32)(unsafe.Add(rx, rxMinGR)) = 20
	*(*float64)(unsafe.Add(rx, rxRF)) = s.freq
	*(*int32)(unsafe.Add(rx, rxAGC)) = 0
	setInput(dev, rx, f.hw, s)
	active.Store(&sinks{data, event})
	cb := [3]uintptr{streamCB, idleCB, eventCB}
	if err := a.call("Init", a.handle(), uintptr(unsafe.Pointer(&cb)), 0); err != nil {
		return err
	}
	a.running = true
	if g := *(*float32)(unsafe.Add(rx, rxGain)); g != 0 {
		event(false, float64(g))
	}
	return nil
}

// setInput chooses the socket. AM port 2 is the 50 ohm side, 1 is Hi-Z.
func setInput(dev, rx unsafe.Pointer, hw byte, s setup) {
	port := int32(0)
	if s.hiZ {
		port = 1
	}
	switch hw {
	case hwRSPdx, hwRSPdx2:
		ant := int32(0) // ANTENNA_A
		if s.portB {
			ant = 1
		} else if s.portC {
			ant = 2
		}
		*(*int32)(unsafe.Add(dev, devDxAntenna)) = ant
		for _, o := range []int{devDxHDR, devDxBiasT, devDxNotch, devDxDAB} { // HDR sees less than 2 MHz; the rest as for the RSP2
			*(*byte)(unsafe.Add(dev, o)) = 0
		}
	case hwRSPduo:
		*(*int32)(unsafe.Add(rx, rxAMPort)) = port
	case hwRSP2:
		*(*int32)(unsafe.Add(rx, rx2AMPort)) = port
		*(*int32)(unsafe.Add(rx, rx2Antenna)) = 5 // ANTENNA_A
		if s.portB {
			*(*int32)(unsafe.Add(rx, rx2Antenna)) = 6
		}
		*(*byte)(unsafe.Add(rx, rx2BiasT)) = 0 // no supply voltage towards a transceiver
		*(*byte)(unsafe.Add(rx, rx2Notch)) = 0 // it would take out the broadcast bands
	}
}

func (a *winAPI) update(why uintptr) error {
	return a.call("Update", a.handle(), a.tuner, why, 0)
}

func (a *winAPI) Freq(hz float64) error {
	*(*float64)(unsafe.Add(a.rx, rxRF)) = hz
	return a.update(updFrf)
}

func (a *winAPI) Gain(lna, gr int) error {
	*(*int32)(unsafe.Add(a.rx, rxGR)) = int32(gr)
	*(*byte)(unsafe.Add(a.rx, rxLNA)) = byte(lna)
	return a.update(updGr)
}

func (a *winAPI) Ack() {
	if overload.Swap(false) {
		a.update(0x04000000)
	}
}

func (a *winAPI) Close() {
	if a.running {
		a.call("Uninit", a.handle())
	}
	active.Store(nil)
	if a.selected {
		if !a.locked {
			a.locked = a.call("LockDeviceApi") == nil
		}
		a.call("ReleaseDevice", uintptr(unsafe.Pointer(&a.dev[0])))
	}
	if a.locked {
		a.call("UnlockDeviceApi")
	}
	if a.opened {
		a.call("Close")
	}
	a.pin.Unpin()
}
