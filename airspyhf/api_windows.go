package airspyhf

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// The library is airspyhf 1.8.2 (app/airspyhf/airspyhf.h).

var names = []string{"list_devices", "open_sn", "close", "start", "stop", "set_freq", "set_samplerate", "set_hf_agc", "set_hf_att", "set_hf_lna",
	"board_partid_serialno_read"}

type lib map[string]*syscall.Proc

var loaded struct {
	sync.Mutex
	l lib
}

// load looks only beside this program: a DLL from the search path could be anything.
func load() (lib, error) {
	loaded.Lock()
	defer loaded.Unlock()
	if loaded.l != nil {
		return loaded.l, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path, err := syscall.UTF16PtrFromString(filepath.Join(filepath.Dir(exe), "airspyhf.dll"))
	if err != nil {
		return nil, err
	}
	h, _, err := pLoadLibraryEx.Call(uintptr(unsafe.Pointer(path)), 0, 0x100|0x800) // its folder and System32
	if h == 0 {
		return nil, fmt.Errorf("airspyhf.dll neben dem Programm fehlt oder lässt sich nicht laden: %w", err)
	}
	d := &syscall.DLL{Name: "airspyhf.dll", Handle: syscall.Handle(h)}
	l := lib{}
	for _, n := range names {
		if l[n], err = d.FindProc("airspyhf_" + n); err != nil {
			return nil, err
		}
	}
	loaded.l = l
	return l, nil
}

var pLoadLibraryEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LoadLibraryExW")

type transfer struct {
	device, ctx uintptr
	samples     *sample
	count       int32
	dropped     uint64
}

// One callback for all devices: Windows gives out only a limited number, and never takes one back.
var sinks struct {
	sync.RWMutex
	m    map[uintptr]func([]sample, uint64)
	next uintptr
}

var callback = syscall.NewCallbackCDecl(func(t *transfer) uintptr {
	sinks.RLock()
	f := sinks.m[t.ctx]
	sinks.RUnlock()
	if f != nil && t.samples != nil && t.count > 0 {
		f(unsafe.Slice(t.samples, int(t.count)), t.dropped)
	}
	return 0
})

type winAPI struct {
	l       lib
	dev     uintptr
	ctx     uintptr
	running bool
}

func openAPI() (api, error) {
	l, err := load()
	if err != nil {
		return nil, err
	}
	return &winAPI{l: l}, nil
}

// call keeps what the arguments point to alive and in place.
//
//go:uintptrescapes
func (a *winAPI) call(n string, args ...uintptr) error {
	if r, _, _ := a.l[n].Call(args...); int32(r) != 0 {
		return fmt.Errorf("airspyhf_%s meldet Fehler %d", n, int32(r))
	}
	return nil
}

func (a *winAPI) List() ([]uint64, error) {
	var s [16]uint64
	r, _, _ := a.l["list_devices"].Call(uintptr(unsafe.Pointer(&s[0])), uintptr(len(s)))
	n := int32(r)
	if n < 0 {
		return nil, errors.New("die USB-Geräte lassen sich nicht auflisten")
	}
	return s[:min(int(n), len(s))], nil
}

func (a *winAPI) Open(serial uint64) (uint32, error) {
	if err := a.call("open_sn", uintptr(unsafe.Pointer(&a.dev)), uintptr(serial)); err != nil {
		a.dev = 0
		return 0, err
	}
	var id [5]uint32 // board, then the serial number
	if a.call("board_partid_serialno_read", a.dev, uintptr(unsafe.Pointer(&id[0]))) != nil {
		return 0, nil
	}
	return id[0], nil
}

func (a *winAPI) Start(rate uint32, data func([]sample, uint64)) error {
	if err := a.call("set_samplerate", a.dev, uintptr(rate)); err != nil {
		return err
	}
	if err := a.call("set_hf_agc", a.dev, 0); err != nil {
		return err
	}
	sinks.Lock()
	if sinks.m == nil {
		sinks.m = map[uintptr]func([]sample, uint64){}
	}
	sinks.next++
	a.ctx = sinks.next
	sinks.m[a.ctx] = data
	sinks.Unlock()
	a.running = true
	return a.call("start", a.dev, callback, a.ctx)
}

func (a *winAPI) Freq(hz float64) error {
	return a.call("set_freq", a.dev, uintptr(uint32(math.Round(hz))))
}

func (a *winAPI) Gain(att int, lna bool) error {
	on := uintptr(0)
	if lna {
		on = 1
	}
	return errors.Join(a.call("set_hf_att", a.dev, uintptr(att)), a.call("set_hf_lna", a.dev, on))
}

func (a *winAPI) Close() {
	if a.dev != 0 {
		if a.running {
			a.call("stop", a.dev)
		}
		a.call("close", a.dev)
	}
	sinks.Lock()
	delete(sinks.m, a.ctx)
	sinks.Unlock()
	a.dev, a.running = 0, false
}
