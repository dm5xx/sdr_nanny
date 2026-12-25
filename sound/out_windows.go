package sound

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	winmm         = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "winmm.dll"))
	getNumDevs    = winmm.NewProc("waveOutGetNumDevs")
	getDevCaps    = winmm.NewProc("waveOutGetDevCapsW")
	waveOpen      = winmm.NewProc("waveOutOpen")
	waveClose     = winmm.NewProc("waveOutClose")
	waveReset     = winmm.NewProc("waveOutReset")
	waveWrite     = winmm.NewProc("waveOutWrite")
	prepareHeader = winmm.NewProc("waveOutPrepareHeader")
	unprepare     = winmm.NewProc("waveOutUnprepareHeader")
)

// WAVEOUTCAPSW, 84 bytes.
type outCaps struct {
	mid, pid           uint16
	version            uint32
	name               [32]uint16
	formats            uint32
	channels, reserved uint16
	support            uint32
}

// WAVEHDR, 48 bytes on 64-bit Windows.
type waveHdr struct {
	data     *int16
	length   uint32
	recorded uint32
	user     uintptr
	flags    uint32
	loops    uint32
	next     uintptr
	reserved uintptr
}

const (
	whdrDone = 1
	buffers  = 6
)

type wave struct {
	h    uintptr
	hdr  []waveHdr
	mem  [][]int16
	n    int
	pin  runtime.Pinner
	open bool
}

// Names lists the playback devices.
func Names() (l []string) {
	n, _, _ := getNumDevs.Call()
	for i := uintptr(0); i < n; i++ {
		var c outCaps
		if r, _, _ := getDevCaps.Call(i, uintptr(unsafe.Pointer(&c)), unsafe.Sizeof(c)); r == 0 {
			l = append(l, syscall.UTF16ToString(c.name[:]))
		} else {
			l = append(l, "")
		}
	}
	return
}

// norm: Windows writes "USB AUDIO  CODEC" with two spaces.
func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// openDevice never falls back to another device: the microphone must not come
// out of the loudspeakers.
func openDevice(name string) (device, string, error) {
	names := Names()
	id := -1
	for i, n := range names {
		if n != "" && strings.Contains(norm(n), norm(name)) {
			if id >= 0 {
				return nil, "", fmt.Errorf("mic-out = %q passt auf mehrere Geräte: %q und %q – bitte genauer angeben", name, names[id], n)
			}
			id = i
		}
	}
	if id < 0 {
		return nil, "", fmt.Errorf("Wiedergabegerät %q nicht gefunden; vorhanden: %q", name, names)
	}
	// WAVEFORMATEX: PCM, stereo, 48 kHz, 16 bit (18 bytes, packed)
	f := [9]uint16{1, 2, Rate & 0xFFFF, Rate >> 16, (Rate * 4) & 0xFFFF, (Rate * 4) >> 16, 4, 16, 0}
	w := &wave{hdr: make([]waveHdr, buffers), mem: make([][]int16, buffers)}
	if r, _, _ := waveOpen.Call(uintptr(unsafe.Pointer(&w.h)), uintptr(id), uintptr(unsafe.Pointer(&f)), 0, 0, 0); r != 0 {
		return nil, "", fmt.Errorf("Wiedergabegerät %q lässt sich nicht öffnen (MMSYSERR %d)", names[id], r)
	}
	w.open = true
	w.pin.Pin(&w.hdr[0])
	for i := range w.hdr {
		w.mem[i] = make([]int16, 2*block)
		w.pin.Pin(&w.mem[i][0])
		w.hdr[i] = waveHdr{data: &w.mem[i][0], length: 4 * block}
		if r, _, _ := prepareHeader.Call(w.h, uintptr(unsafe.Pointer(&w.hdr[i])), unsafe.Sizeof(w.hdr[i])); r != 0 {
			w.Close()
			return nil, "", fmt.Errorf("waveOutPrepareHeader: MMSYSERR %d", r)
		}
		w.hdr[i].flags |= whdrDone // free
	}
	return w, names[id], nil
}

func (w *wave) Play(b []int16) error {
	h := &w.hdr[w.n]
	flags := (*uint32)(unsafe.Pointer(&h.flags))
	for t := time.Now(); loadFlag(flags)&whdrDone == 0; time.Sleep(2 * time.Millisecond) {
		if time.Since(t) > time.Second {
			return errors.New("Wiedergabegerät reagiert nicht mehr")
		}
	}
	copy(w.mem[w.n], b)
	if r, _, _ := waveWrite.Call(w.h, uintptr(unsafe.Pointer(h)), unsafe.Sizeof(*h)); r != 0 {
		return fmt.Errorf("Wiedergabegerät verschwunden (MMSYSERR %d)", r)
	}
	w.n = (w.n + 1) % buffers
	return nil
}

func (w *wave) Close() {
	if !w.open {
		return
	}
	w.open = false
	waveReset.Call(w.h)
	for i := range w.hdr {
		unprepare.Call(w.h, uintptr(unsafe.Pointer(&w.hdr[i])), unsafe.Sizeof(w.hdr[i]))
	}
	waveClose.Call(w.h)
	w.pin.Unpin()
}
