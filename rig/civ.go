package rig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"time"
)

// Icom CI-V framing: FE FE <to> <from> <command> [data] FD. The radio answers a
// query with the command repeated, a setting with FB (done) or FA (refused).

const civMe = 0xE0 // the controller's address by convention

var (
	errRefused = errors.New("vom Gerät abgelehnt")
	errSilent  = errors.New("keine Antwort")
)

type civBus struct {
	p    io.ReadWriter
	addr byte
	buf  []byte
	slow time.Duration // what the bytes of a question and its answer take

	scope  func(data []byte) // takes what follows 27 00; may be nil
	scoped int               // scope frames seen
}

// drain waits until the radio is quiet and forgets what it said. FB and FA do not
// name their command: a late one would pass for the answer to the next setting.
// Scope lines never end; quiet then means that nothing else comes.
func (b *civBus) drain() error {
	in := make([]byte, 256)
	last, seen := time.Now(), b.scoped
	for end := time.Now().Add(500*time.Millisecond + b.slow); time.Now().Before(end); {
		n, err := b.p.Read(in)
		if n == 0 {
			b.buf = nil
			if err == io.EOF {
				err = nil
			}
			return err
		}
		b.buf = append(b.buf, in[:n]...)
		for b.frame() != nil {
			last = time.Now()
		}
		if b.scoped-seen >= 3 && time.Since(last) > 150*time.Millisecond {
			return nil // the buffer holds the beginning of a scope frame
		}
	}
	b.buf = nil
	return nil
}

// pump reads what the radio sends by itself, for the scope's sake.
func (b *civBus) pump() error {
	in := make([]byte, 256)
	n, err := b.p.Read(in)
	if n == 0 && err != nil && err != io.EOF {
		return err
	}
	b.buf = append(b.buf, in[:n]...)
	for b.frame() != nil {
	}
	return nil
}

// frame returns the next complete frame without FE FE and FD, or nil if none is
// buffered. Scope lines go their own way.
func (b *civBus) frame() []byte {
	for {
		end := bytes.IndexByte(b.buf, 0xFD)
		if end < 0 {
			if len(b.buf) > 4096 { // noise, or the wrong baud rate
				b.buf = nil
			}
			return nil
		}
		f := b.buf[:end]
		b.buf = b.buf[end+1:]
		if i := bytes.LastIndex(f, []byte{0xFE, 0xFE}); i >= 0 && len(f)-i-2 >= 3 {
			if f = f[i+2:]; len(f) > 4 && f[1] == b.addr && f[2] == 0x27 && f[3] == 0 {
				if b.scoped++; b.scope != nil {
					b.scope(f[4:])
				}
				continue
			}
			return bytes.Clone(f)
		}
	}
}

// do sends a command and waits for its answer: the data behind the command for
// a query, nothing for a setting. The echo of a one-wire bus and what the radio
// broadcasts on its own (address 00) are skipped.
func (b *civBus) do(query bool, cmd ...byte) ([]byte, error) {
	for try := 0; try < 2; try++ {
		if try > 0 {
			if err := b.drain(); err != nil {
				return nil, err
			}
			defer b.drain() // the first answer may still come
		}
		msg := append([]byte{0xFE, 0xFE, b.addr, civMe}, cmd...)
		if _, err := b.p.Write(append(msg, 0xFD)); err != nil {
			return nil, err
		}
		in := make([]byte, 256)
		for end := time.Now().Add(500*time.Millisecond + b.slow); time.Now().Before(end); {
			for f := b.frame(); f != nil; f = b.frame() {
				if f[0] != civMe || f[1] != b.addr {
					continue
				}
				switch d := f[2:]; {
				case len(d) == 1 && d[0] == 0xFA:
					return nil, errRefused
				case !query && len(d) == 1 && d[0] == 0xFB:
					return nil, nil
				case query && len(d) > len(cmd) && bytes.HasPrefix(d, cmd):
					return d[len(cmd):], nil
				}
			}
			n, err := b.p.Read(in)
			if n == 0 && err != nil && err != io.EOF {
				return nil, err
			}
			b.buf = append(b.buf, in[:n]...)
		}
	}
	return nil, fmt.Errorf("%w auf CI-V-Befehl % X (Gerät an? CI-V-Adresse %02Xh und Rate wie im Menü?)", errSilent, cmd, b.addr)
}

func (b *civBus) ask(cmd ...byte) ([]byte, error) { return b.do(true, cmd...) }
func (b *civBus) set(cmd ...byte) error           { _, err := b.do(false, cmd...); return err }

// Frequencies are ten BCD digits, the lowest pair first.
func civFreq(hz int64) []byte {
	d := make([]byte, 5)
	for i := range d {
		d[i] = byte(hz%10 | hz/10%10<<4)
		hz /= 100
	}
	return d
}

func parseCivFreq(d []byte) (hz int64, ok bool) {
	if len(d) != 5 {
		return 0, false
	}
	for i := 4; i >= 0; i-- {
		h, l := int64(d[i]>>4), int64(d[i]&15)
		if h > 9 || l > 9 {
			return 0, false
		}
		hz = hz*100 + h*10 + l
	}
	return hz, true
}

// Levels are 0..255 as four BCD digits, the highest pair first.
func civLevel(v int) []byte { return []byte{byte(v / 100), byte(v/10%10<<4 | v%10)} }

func parseCivLevel(d []byte) (int, bool) {
	if len(d) != 2 || d[0] > 2 || d[1]>>4 > 9 || d[1]&15 > 9 {
		return 0, false
	}
	return int(d[0])*100 + int(d[1]>>4)*10 + int(d[1]&15), true
}
