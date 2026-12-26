package rig

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	k32             = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "kernel32.dll"))
	setCommState    = k32.NewProc("SetCommState")
	getCommState    = k32.NewProc("GetCommState")
	setCommTimeouts = k32.NewProc("SetCommTimeouts")
)

// DCB as in winbase.h (28 bytes).
type dcb struct {
	length, baud, flags uint32
	reserved            uint16
	xonLim, xoffLim     uint16
	byteSize            byte
	parity, stopBits    byte
	xon, xoff, errCh    byte
	eofCh, evtCh        byte
	reserved1           uint16
}

type winPort struct{ h syscall.Handle }

func (p winPort) Read(b []byte) (int, error) {
	var n uint32
	err := syscall.ReadFile(p.h, b, &n, nil)
	return int(n), err
}

func (p winPort) Write(b []byte) (int, error) {
	var n uint32
	err := syscall.WriteFile(p.h, b, &n, nil)
	return int(n), err
}

func (p winPort) Close() error { return syscall.CloseHandle(p.h) }

// promptReads are COMMTIMEOUTS with which a read returns what is there at once and waits up to ms
// for the first byte. Without the two MAXDWORDs it would wait the whole time for a full buffer:
// 0.2 s for every CAT answer, and keying took longer than the second WSJT-X allows.
func promptReads(ms uint32) [5]uint32 {
	// ReadIntervalTimeout, ReadTotalTimeoutMultiplier, ReadTotalTimeoutConstant, write multiplier, write constant
	return [5]uint32{^uint32(0), ^uint32(0), ms, 0, 1000}
}

// openSerial opens a raw 8N2 port whose reads give up after 0.2 s.
// RTS is raised (the radio's CAT RTS setting expects it), DTR is dropped.
func openSerial(name string, baud int) (io.ReadWriteCloser, error) {
	if !strings.HasPrefix(name, `\\`) {
		name = `\\.\` + name
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	d := dcb{}
	d.length = uint32(unsafe.Sizeof(d))
	getCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d)))
	d.baud = uint32(baud)
	d.flags = 1 | 1<<12 // binary, RTS on, DTR off, no flow control
	d.byteSize, d.parity, d.stopBits = 8, 0, 2
	if r, _, e := setCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("%s: %v", name, e)
	}
	to := promptReads(200)
	if r, _, e := setCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&to))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("%s: %v", name, e)
	}
	return winPort{h}, nil
}

var escapeComm = k32.NewProc("EscapeCommFunction")

type dtrLine struct{ h syscall.Handle }

// openKey opens a port only for its DTR line, with RTS and DTR released: either
// could key the transmitter.
func openKey(name string) (keyLine, error) {
	if !strings.HasPrefix(name, `\\`) {
		name = `\\.\` + name
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	d := dcb{}
	d.length = uint32(unsafe.Sizeof(d))
	getCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d)))
	d.baud, d.flags, d.byteSize = 9600, 1, 8
	if r, _, e := setCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("%s: %v", name, e)
	}
	l := dtrLine{h}
	return l, l.Set(false)
}

func (l dtrLine) Set(down bool) error {
	f := uintptr(6) // CLRDTR
	if down {
		f = 5 // SETDTR
	}
	if r, _, e := escapeComm.Call(uintptr(l.h), f); r == 0 {
		return e
	}
	return nil
}

func (l dtrLine) Close() error { return syscall.CloseHandle(l.h) }

var (
	createEvent   = k32.NewProc("CreateEventW")
	getOverlapped = k32.NewProc("GetOverlappedResult")
)

// civWin is opened for overlapped I/O. On an ordinary handle Windows runs one
// call at a time, and a key edge would wait until the pending read is over.
type civWin struct {
	h      syscall.Handle
	rd, wr syscall.Overlapped // in the struct: they must stay put while Windows uses them
	rb, wb [256]byte
}

// openCIV opens a raw 8N1 port with RTS and DTR released: at an Icom either can key the transmitter.
func openCIV(name string, baud int) (civPort, error) {
	if !strings.HasPrefix(name, `\\`) {
		name = `\\.\` + name
	}
	path, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	p := &civWin{h: h}
	d := dcb{}
	d.length = uint32(unsafe.Sizeof(d))
	getCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d)))
	d.baud = uint32(baud)
	d.flags = 1 // binary, RTS and DTR off, no flow control
	d.byteSize, d.parity, d.stopBits = 8, 0, 0
	if r, _, e := setCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		p.Close()
		return nil, fmt.Errorf("%s: %v", name, e)
	}
	to := promptReads(100)
	if r, _, e := setCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&to))); r == 0 {
		p.Close()
		return nil, fmt.Errorf("%s: %v", name, e)
	}
	for _, o := range []*syscall.Overlapped{&p.rd, &p.wr} {
		ev, _, e := createEvent.Call(0, 1, 0, 0) // manual reset
		if ev == 0 {
			p.Close()
			return nil, fmt.Errorf("%s: %v", name, e)
		}
		o.HEvent = syscall.Handle(ev)
	}
	return p, nil
}

// finish waits for a call; the port's timeouts end it.
func (p *civWin) finish(o *syscall.Overlapped, err error) (int, error) {
	if err != nil && err != syscall.ERROR_IO_PENDING {
		return 0, err
	}
	var n uint32
	if r, _, e := getOverlapped.Call(uintptr(p.h), uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&n)), 1); r == 0 {
		return 0, e
	}
	return int(n), nil
}

func (p *civWin) Read(b []byte) (int, error) {
	var n uint32
	k, err := p.finish(&p.rd, syscall.ReadFile(p.h, p.rb[:min(len(b), len(p.rb))], &n, &p.rd))
	return copy(b, p.rb[:k]), err
}

func (p *civWin) Write(b []byte) (int, error) {
	if len(b) > len(p.wb) {
		return 0, syscall.EINVAL
	}
	var n uint32
	k, err := p.finish(&p.wr, syscall.WriteFile(p.h, p.wb[:copy(p.wb[:], b)], &n, &p.wr))
	if err == nil && k < len(b) {
		err = syscall.ETIMEDOUT
	}
	return k, err
}

func (p *civWin) Close() error {
	for _, o := range []*syscall.Overlapped{&p.rd, &p.wr} {
		if o.HEvent != 0 {
			syscall.CloseHandle(o.HEvent)
		}
	}
	return syscall.CloseHandle(p.h)
}

func (p *civWin) Line(rts bool) keyLine { return civLine{p.h, rts} }

type civLine struct {
	h   syscall.Handle
	rts bool
}

func (l civLine) Set(down bool) error {
	f := uintptr(6) // CLRDTR
	if down {
		f = 5 // SETDTR
	}
	if l.rts {
		f -= 2 // CLRRTS 4, SETRTS 3
	}
	if r, _, e := escapeComm.Call(uintptr(l.h), f); r == 0 {
		return e
	}
	return nil
}

func (l civLine) Close() error { return nil }
