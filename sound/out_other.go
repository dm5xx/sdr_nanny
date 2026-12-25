//go:build !windows

package sound

import (
	"encoding/binary"
	"os"
	"time"
)

// For the tests: the "device" is a file that takes raw samples in real time.
type file struct {
	f    *os.File
	next time.Time
}

func openDevice(name string) (device, string, error) {
	f, err := os.Create(name)
	return &file{f, time.Now()}, name, err
}

func (d *file) Play(b []int16) error {
	d.next = d.next.Add(10 * time.Millisecond)
	time.Sleep(time.Until(d.next))
	return binary.Write(d.f, binary.LittleEndian, b)
}

func (d *file) Close() { d.f.Close() }
