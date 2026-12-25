package sound

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	inNumDevs   = winmm.NewProc("waveInGetNumDevs")
	inDevCaps   = winmm.NewProc("waveInGetDevCapsW")
	inOpen      = winmm.NewProc("waveInOpen")
	inClose     = winmm.NewProc("waveInClose")
	inReset     = winmm.NewProc("waveInReset")
	inStart     = winmm.NewProc("waveInStart")
	inAdd       = winmm.NewProc("waveInAddBuffer")
	inPrepare   = winmm.NewProc("waveInPrepareHeader")
	inUnprepare = winmm.NewProc("waveInUnprepareHeader")
)

// WAVEINCAPSW, 80 bytes.
type inCaps struct {
	mid, pid           uint16
	version            uint32
	name               [32]uint16
	formats            uint32
	channels, reserved uint16
}

const inBuffers = 16 // 160 ms: what may pile up before something is lost

type waveIn struct {
	h   uintptr
	hdr []waveHdr
	mem [][]int16
	n   int
	pin runtime.Pinner
}

// InNames lists the recording devices. Windows cuts them after 31 characters.
func InNames() (l []string) {
	n, _, _ := inNumDevs.Call()
	for i := uintptr(0); i < n; i++ {
		var c inCaps
		if r, _, _ := inDevCaps.Call(i, uintptr(unsafe.Pointer(&c)), unsafe.Sizeof(c)); r == 0 {
			l = append(l, syscall.UTF16ToString(c.name[:]))
		} else {
			l = append(l, "")
		}
	}
	return
}

// openRecorder never falls back to another device: a room microphone must not
// be taken for the radio.
func openRecorder(name string) (recorder, string, error) {
	names := InNames()
	id := -1
	for i, n := range names {
		if n != "" && strings.Contains(norm(n), norm(name)) {
			if id >= 0 {
				return nil, "", fmt.Errorf("Aufnahmegerät %q passt auf mehrere Geräte: %q und %q – bitte genauer angeben", name, names[id], n)
			}
			id = i
		}
	}
	if id < 0 {
		return nil, "", fmt.Errorf("Aufnahmegerät %q nicht gefunden; vorhanden: %q", name, names)
	}
	// WAVEFORMATEX: PCM, stereo, 48 kHz, 16 bit (18 bytes, packed)
	f := [9]uint16{1, 2, Rate & 0xFFFF, Rate >> 16, (Rate * 4) & 0xFFFF, (Rate * 4) >> 16, 4, 16, 0}
	w := &waveIn{hdr: make([]waveHdr, inBuffers), mem: make([][]int16, inBuffers)}
	if r, _, _ := inOpen.Call(uintptr(unsafe.Pointer(&w.h)), uintptr(id), uintptr(unsafe.Pointer(&f)), 0, 0, 0); r != 0 {
		return nil, "", fmt.Errorf("Aufnahmegerät %q lässt sich nicht öffnen (MMSYSERR %d; Mikrofonzugriff in den Windows-Datenschutzeinstellungen erlaubt?)", names[id], r)
	}
	w.pin.Pin(&w.hdr[0])
	for i := range w.hdr {
		w.mem[i] = make([]int16, 2*block)
		w.pin.Pin(&w.mem[i][0])
		w.hdr[i] = waveHdr{data: &w.mem[i][0], length: 4 * block}
	}
	for i := range w.hdr {
		p := uintptr(unsafe.Pointer(&w.hdr[i]))
		r, _, _ := inPrepare.Call(w.h, p, unsafe.Sizeof(w.hdr[i]))
		if r == 0 {
			r, _, _ = inAdd.Call(w.h, p, unsafe.Sizeof(w.hdr[i]))
		}
		if r != 0 {
			w.Close()
			return nil, "", fmt.Errorf("Aufnahmepuffer: MMSYSERR %d", r)
		}
	}
	if r, _, _ := inStart.Call(w.h); r != 0 {
		w.Close()
		return nil, "", fmt.Errorf("Aufnahme startet nicht (MMSYSERR %d)", r)
	}
	return w, names[id], nil
}

func (w *waveIn) Record(b []int16) error {
	h := &w.hdr[w.n]
	flags := (*uint32)(unsafe.Pointer(&h.flags))
	for t := time.Now(); loadFlag(flags)&whdrDone == 0; time.Sleep(2 * time.Millisecond) {
		if time.Since(t) > time.Second {
			return errors.New("Aufnahmegerät liefert nichts mehr")
		}
	}
	clear(b[copy(b, w.mem[w.n][:min(int(h.recorded)/2, 2*block)]):])
	if r, _, _ := inAdd.Call(w.h, uintptr(unsafe.Pointer(h)), unsafe.Sizeof(*h)); r != 0 {
		return fmt.Errorf("Aufnahmegerät verschwunden (MMSYSERR %d)", r)
	}
	w.n = (w.n + 1) % inBuffers
	return nil
}

// stuck holds what Windows did not give back, e.g. of an unplugged radio: it may
// still write there.
var (
	stuckMu sync.Mutex
	stuck   []*waveIn
)

func (w *waveIn) Close() {
	inReset.Call(w.h)
	free := true
	for i := range w.hdr {
		if r, _, _ := inUnprepare.Call(w.h, uintptr(unsafe.Pointer(&w.hdr[i])), unsafe.Sizeof(w.hdr[i])); r != 0 {
			free = false
		}
	}
	inClose.Call(w.h)
	if !free {
		stuckMu.Lock()
		stuck = append(stuck, w)
		stuckMu.Unlock()
		return
	}
	w.pin.Unpin()
}
