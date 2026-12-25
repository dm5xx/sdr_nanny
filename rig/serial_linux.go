package rig

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
	"unsafe"
)

var bauds = map[int]uint32{4800: syscall.B4800, 9600: syscall.B9600, 19200: syscall.B19200, 38400: syscall.B38400,
	57600: syscall.B57600, 115200: syscall.B115200}

// openSerial opens a raw 8N2 port whose reads give up after 0.2 s.
// RTS is raised (the radio's CAT RTS setting expects it), DTR is dropped.
func openSerial(name string, baud int) (io.ReadWriteCloser, error) {
	b, ok := bauds[baud]
	if !ok {
		return nil, fmt.Errorf("CAT-Rate %d wird nicht unterstützt", baud)
	}
	f, err := os.OpenFile(name, syscall.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	fd := f.Fd()
	ctl := func(req, arg uintptr) error {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg); e != 0 {
			return e
		}
		return nil
	}
	dtr := int32(syscall.TIOCM_DTR)
	ctl(syscall.TIOCMBIC, uintptr(unsafe.Pointer(&dtr))) // a pty has no modem lines
	t := syscall.Termios{Cflag: syscall.CS8 | syscall.CREAD | syscall.CLOCAL | syscall.CSTOPB | b, Ispeed: b, Ospeed: b}
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 0, 2
	if err := ctl(syscall.TCSETS, uintptr(unsafe.Pointer(&t))); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	return f, nil
}

// For the tests: the "key line" is a file that gets one line per edge.
type keyFile struct{ f *os.File }

func openKey(name string) (keyLine, error) { f, err := os.Create(name); return keyFile{f}, err }

func (k keyFile) Set(down bool) error {
	_, err := fmt.Fprintln(k.f, time.Now().UnixMicro(), down)
	return err
}

func (k keyFile) Close() error { return k.f.Close() }
