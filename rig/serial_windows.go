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
	// ReadIntervalTimeout, ReadTotalTimeoutMultiplier, ReadTotalTimeoutConstant, write multiplier, write constant
	to := [5]uint32{0, 0, 200, 0, 1000}
	setCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&to)))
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
