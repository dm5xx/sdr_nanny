package rx888

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Two drivers can own an RX888 on Windows: WinUSB (installed with Zadig) and
// Cypress' CyUSB3 (installed with ExtIO_sddc / HDSDR and friends). Both work;
// whichever is present is used, so other SDR programs keep running.

func sysDLL(n string) *syscall.LazyDLL {
	return syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", n))
}

var (
	k32      = sysDLL("kernel32.dll")
	setupapi = sysDLL("setupapi.dll")
	winusb   = sysDLL("winusb.dll")

	pCreateEvent   = k32.NewProc("CreateEventW")
	pGetOverlapped = k32.NewProc("GetOverlappedResult")
	pResetEvent    = k32.NewProc("ResetEvent")
	pVirtualAlloc  = k32.NewProc("VirtualAlloc")
	pVirtualFree   = k32.NewProc("VirtualFree")
	pDeviceIo      = k32.NewProc("DeviceIoControl")
	pCancelIoEx    = k32.NewProc("CancelIoEx")

	pGetClassDevs = setupapi.NewProc("SetupDiGetClassDevsW")
	pEnumIfaces   = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	pIfaceDetail  = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	pDestroyList  = setupapi.NewProc("SetupDiDestroyDeviceInfoList")

	pInit      = winusb.NewProc("WinUsb_Initialize")
	pFree      = winusb.NewProc("WinUsb_Free")
	pCtl       = winusb.NewProc("WinUsb_ControlTransfer")
	pRead      = winusb.NewProc("WinUsb_ReadPipe")
	pPolicy    = winusb.NewProc("WinUsb_SetPipePolicy")
	pAbort     = winusb.NewProc("WinUsb_AbortPipe")
	pResetPipe = winusb.NewProc("WinUsb_ResetPipe")
	pWinResult = winusb.NewProc("WinUsb_GetOverlappedResult")
)

type guid struct {
	a    uint32
	b, c uint16
	d    [8]byte
}

var (
	guidUSB = guid{0xA5DCBF10, 0x6530, 0x11D2, [8]byte{0x90, 0x1F, 0x00, 0xC0, 0x4F, 0xB9, 0x51, 0xED}}
	guidCy  = guid{0xAE18AA60, 0x7F6A, 0x11D4, [8]byte{0x97, 0xDD, 0x00, 0x01, 0x02, 0x29, 0xB9, 0x59}}
)

type ifaceData struct {
	size     uint32
	class    guid
	flags    uint32
	reserved uintptr
}

// paths lists the present device interfaces of a class.
func paths(g *guid) []string {
	const present, iface = 0x2, 0x10
	h, _, _ := pGetClassDevs.Call(uintptr(unsafe.Pointer(g)), 0, 0, present|iface)
	if h == ^uintptr(0) {
		return nil
	}
	defer pDestroyList.Call(h)
	var out []string
	for i := uintptr(0); ; i++ {
		d := ifaceData{}
		d.size = uint32(unsafe.Sizeof(d))
		if r, _, _ := pEnumIfaces.Call(h, 0, uintptr(unsafe.Pointer(g)), i, uintptr(unsafe.Pointer(&d))); r == 0 {
			return out
		}
		buf := make([]uint16, 1024)
		*(*uint32)(unsafe.Pointer(&buf[0])) = 8 // sizeof(SP_DEVICE_INTERFACE_DETAIL_DATA_W) on 64-bit
		if r, _, _ := pIfaceDetail.Call(h, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), 0, 0); r != 0 {
			out = append(out, syscall.UTF16ToString(buf[2:]))
		}
	}
}

type winDev struct {
	h    syscall.Handle
	wh   uintptr // WinUSB interface handle; 0 with the Cypress driver
	path string
}

func openUSB(pid uint16) (usbDev, error) {
	id := fmt.Sprintf("vid_%04x&pid_%04x", vid, pid)
	seen := false
	var last error
	for _, cy := range []bool{false, true} {
		g := &guidUSB
		if cy {
			g = &guidCy
		}
		for _, p := range paths(g) {
			if cy { // the Cypress interface does not always carry the IDs in its name
				if l := strings.ToLower(p); strings.Contains(l, "vid_") && !strings.Contains(l, id) {
					continue
				}
			} else if !strings.Contains(strings.ToLower(p), id) {
				continue
			}
			seen = seen || !cy
			u, _ := syscall.UTF16PtrFromString(p)
			h, err := syscall.CreateFile(u, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
				syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING,
				syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_OVERLAPPED, 0)
			if err != nil {
				if last == nil || !cy {
					last = err
				}
				continue
			}
			d := &winDev{h: h, path: p}
			if !cy {
				if r, _, e := pInit.Call(uintptr(h), uintptr(unsafe.Pointer(&d.wh))); r == 0 {
					last = e
					syscall.CloseHandle(h)
					continue
				}
			} else if v, pr := d.ids(); v != vid || pr != pid {
				syscall.CloseHandle(h)
				continue
			}
			return d, nil
		}
	}
	if !seen {
		return nil, errNotFound
	}
	if errors.Is(last, syscall.ERROR_ACCESS_DENIED) {
		return nil, errors.New("RX888 ist belegt – bitte andere SDR-Programme schließen")
	}
	return nil, fmt.Errorf("RX888 gefunden (USB-ID %04X:%04X), aber ohne passenden Treiber. "+
		"Mit Zadig für genau dieses Gerät WinUSB installieren (siehe LIESMICH). [%v]", vid, pid, last)
}

func (d *winDev) Speed() int { return 0 }
func (d *winDev) Describe() string {
	if d.wh != 0 {
		return "WinUSB"
	}
	return "Cypress CyUSB3"
}

// ids asks the Cypress driver for the device descriptor.
func (d *winDev) ids() (v, p uint16) {
	b := make([]byte, 18)
	if d.cyControl(0x80, 6, 0x0100, 0, b) != nil {
		return 0, 0
	}
	return uint16(b[8]) | uint16(b[9])<<8, uint16(b[10]) | uint16(b[11])<<8
}

// result fetches the outcome of an overlapped call from whichever driver ran it.
func (d *winDev) result(ov *syscall.Overlapped, n *uint32, wait uintptr) (uintptr, error) {
	if d.wh != 0 {
		r, _, e := pWinResult.Call(d.wh, uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(n)), wait)
		return r, e
	}
	r, _, e := pGetOverlapped.Call(uintptr(d.h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(n)), wait)
	return r, e
}

func newEvent() syscall.Handle {
	h, _, _ := pCreateEvent.Call(0, 1, 0, 0)
	return syscall.Handle(h)
}

// finish waits for an overlapped call that returned r/e.
func (d *winDev) finish(r uintptr, e error, ov *syscall.Overlapped, ms uint32) (uint32, error) {
	if r == 0 && e != syscall.ERROR_IO_PENDING {
		return 0, e
	}
	if ev, _ := syscall.WaitForSingleObject(ov.HEvent, ms); ev != syscall.WAIT_OBJECT_0 {
		pCancelIoEx.Call(uintptr(d.h), uintptr(unsafe.Pointer(ov)))
	}
	var n uint32
	if r, e := d.result(ov, &n, 1); r == 0 {
		return n, e
	}
	return n, nil
}

func alloc(n int) ([]byte, error) { // zeroed memory outside the Go heap
	p, _, e := pVirtualAlloc.Call(0, uintptr(n), 0x3000, 4)
	if p == 0 {
		return nil, e
	}
	return unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), n), nil
}

func free(b []byte) { pVirtualFree.Call(uintptr(unsafe.Pointer(&b[0])), 0, 0x8000) }

func (d *winDev) Control(in bool, req uint8, val, idx uint16, data []byte) error {
	typ := uint8(0x40)
	if in {
		typ = 0xC0
	}
	if d.wh == 0 {
		return d.cyControl(typ, req, val, idx, data)
	}
	m, err := alloc(4096 + len(data))
	if err != nil {
		return err
	}
	defer free(m)
	ov := (*syscall.Overlapped)(unsafe.Pointer(&m[0]))
	ov.HEvent = newEvent()
	defer syscall.CloseHandle(ov.HEvent)
	buf := m[4096:]
	if !in {
		copy(buf, data)
	}
	// WINUSB_SETUP_PACKET is 8 bytes and passed by value in one register.
	setup := uint64(typ) | uint64(req)<<8 | uint64(val)<<16 | uint64(idx)<<32 | uint64(len(data))<<48
	var bp uintptr
	if len(data) > 0 {
		bp = uintptr(unsafe.Pointer(&buf[0]))
	}
	r, _, e := pCtl.Call(d.wh, uintptr(setup), bp, uintptr(len(data)), 0, uintptr(unsafe.Pointer(ov)))
	n, err := d.finish(r, e, ov, 3000)
	if err != nil {
		return err
	}
	if int(n) != len(data) {
		return fmt.Errorf("USB-Steuerbefehl unvollständig (%d von %d Byte)", n, len(data))
	}
	if in {
		copy(data, buf)
	}
	return nil
}

// Cypress driver: DeviceIoControl with a packed 38-byte SINGLE_TRANSFER header.
const (
	cyHdr       = 38
	cyEP0       = 0x220020
	cyResetPipe = 0x22002C
	cySetSize   = 0x220038
	cyAbortPipe = 0x220044
	cyDirect    = 0x22004B
)

func (d *winDev) ioctl(code uint32, in, out unsafe.Pointer, inLen, outLen int, ov *syscall.Overlapped) (uintptr, error) {
	r, _, e := pDeviceIo.Call(uintptr(d.h), uintptr(code), uintptr(in), uintptr(inLen), uintptr(out), uintptr(outLen),
		0, uintptr(unsafe.Pointer(ov)))
	return r, e
}

func (d *winDev) cyControl(typ, req uint8, val, idx uint16, data []byte) error {
	m, err := alloc(4096 + cyHdr + len(data))
	if err != nil {
		return err
	}
	defer free(m)
	ov := (*syscall.Overlapped)(unsafe.Pointer(&m[0]))
	ov.HEvent = newEvent()
	defer syscall.CloseHandle(ov.HEvent)
	x := m[4096:]
	x[0], x[1] = typ, req
	put16(x[2:], val)
	put16(x[4:], idx)
	put16(x[6:], uint16(len(data)))
	put32(x[8:], 3)      // timeout, seconds
	put32(x[30:], cyHdr) // BufferOffset
	put32(x[34:], uint32(len(data)))
	if typ&0x80 == 0 {
		copy(x[cyHdr:], data)
	}
	n := cyHdr + len(data)
	r, e := d.ioctl(cyEP0, unsafe.Pointer(&x[0]), unsafe.Pointer(&x[0]), n, n, ov)
	if _, err := d.finish(r, e, ov, 4000); err != nil {
		return err
	}
	if st := get32(x[14:]); st != 0 {
		return fmt.Errorf("USB-Steuerbefehl %#x abgelehnt (NTSTATUS %#x)", req, st)
	}
	if st := get32(x[18:]); st != 0 {
		return fmt.Errorf("USB-Steuerbefehl %#x abgelehnt (USBD %#x)", req, st)
	}
	if typ&0x80 != 0 {
		copy(data, x[cyHdr:])
	}
	return nil
}

func put16(b []byte, v uint16) { b[0], b[1] = byte(v), byte(v>>8) }
func put32(b []byte, v uint32) {
	b[0], b[1], b[2], b[3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
}
func get32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// cyPipe runs one of the driver's small endpoint requests to completion.
func (d *winDev) cyPipe(code uint32, payload []byte) {
	m, err := alloc(4096 + 64)
	if err != nil {
		return
	}
	defer free(m)
	ov := (*syscall.Overlapped)(unsafe.Pointer(&m[0]))
	ov.HEvent = newEvent()
	defer syscall.CloseHandle(ov.HEvent)
	x := m[4096:]
	copy(x, payload)
	r, e := d.ioctl(code, unsafe.Pointer(&x[0]), unsafe.Pointer(&x[0]), len(payload), len(payload), ov)
	d.finish(r, e, ov, 1000)
}

func (d *winDev) Stream(count, size int, started func() error, fn func([]byte), stop <-chan struct{}) error {
	const slot = 128 // OVERLAPPED + SINGLE_TRANSFER per transfer
	hdr, err := alloc(count * slot)
	if err != nil {
		return err
	}
	defer free(hdr)
	mem, err := alloc(count * size)
	if err != nil {
		return err
	}
	defer free(mem)
	if d.wh != 0 {
		on := byte(1)
		pResetPipe.Call(d.wh, epIn)
		pPolicy.Call(d.wh, epIn, 7, 1, uintptr(unsafe.Pointer(&on))) // RAW_IO
	} else {
		b := make([]byte, 5)
		b[0] = epIn
		put32(b[1:], uint32(size))
		d.cyPipe(cySetSize, b)
		d.cyPipe(cyResetPipe, []byte{epIn})
	}
	ov := func(i int) *syscall.Overlapped { return (*syscall.Overlapped)(unsafe.Pointer(&hdr[i*slot])) }
	submit := func(i int) error {
		o := ov(i)
		ev := o.HEvent
		*o = syscall.Overlapped{HEvent: ev}
		pResetEvent.Call(uintptr(ev))
		buf := unsafe.Pointer(&mem[i*size])
		var r uintptr
		var e error
		if d.wh != 0 {
			r, _, e = pRead.Call(d.wh, epIn, uintptr(buf), uintptr(size), 0, uintptr(unsafe.Pointer(o)))
		} else {
			x := hdr[i*slot+64 : i*slot+64+cyHdr]
			clear(x)
			x[13] = epIn
			r, e = d.ioctl(cyDirect, unsafe.Pointer(&x[0]), buf, cyHdr, size, o)
		}
		if r == 0 && e != syscall.ERROR_IO_PENDING {
			return fmt.Errorf("USB-Transfer abgelehnt: %w", e)
		}
		return nil
	}
	for i := range count {
		ov(i).HEvent = newEvent()
		defer syscall.CloseHandle(ov(i).HEvent)
	}
	queued := make([]bool, count)
	var fail error
	for i := range count {
		if fail = submit(i); fail != nil {
			break
		}
		queued[i] = true
	}
	if fail == nil {
		fail = started()
	}
	for i := 0; fail == nil; i = (i + 1) % count {
		// Transfers on one endpoint complete in order.
		deadline := time.Now().Add(2 * time.Second)
		for {
			ev, _ := syscall.WaitForSingleObject(ov(i).HEvent, 100)
			if ev == syscall.WAIT_OBJECT_0 {
				break
			}
			select {
			case <-stop:
				goto out
			default:
			}
			if time.Now().After(deadline) {
				fail = errors.New("RX888 liefert keine Daten mehr")
				goto out
			}
		}
		var n uint32
		r, e := d.result(ov(i), &n, 0)
		queued[i] = false
		if r == 0 {
			fail = fmt.Errorf("USB-Übertragungsfehler: %w", e)
			break
		}
		if n > 0 && int(n) <= size {
			fn(mem[i*size : i*size+int(n)])
		}
		select {
		case <-stop:
			goto out
		default:
		}
		if fail = submit(i); fail == nil {
			queued[i] = true
		}
	}
out:
	// The buffers may only be freed once the driver has let go of every transfer.
	if d.wh != 0 {
		pAbort.Call(d.wh, epIn)
	} else {
		d.cyPipe(cyAbortPipe, []byte{epIn})
	}
	pCancelIoEx.Call(uintptr(d.h), 0)
	for i := range count {
		if queued[i] {
			var n uint32
			d.result(ov(i), &n, 1)
		}
	}
	return fail
}

func (d *winDev) Close() {
	if d.wh != 0 {
		pFree.Call(d.wh)
	}
	syscall.CloseHandle(d.h)
}
