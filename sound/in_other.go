//go:build !windows

package sound

import (
	"encoding/binary"
	"io"
	"os"
	"time"
)

// For the tests: the "device" is a file of raw samples, repeated in real time.
type source struct {
	f    *os.File
	next time.Time
}

func openRecorder(name string) (recorder, string, error) {
	f, err := os.Open(name)
	return &source{f, time.Now()}, name, err
}

func (d *source) Record(b []int16) error {
	d.next = d.next.Add(10 * time.Millisecond)
	time.Sleep(time.Until(d.next))
	err := binary.Read(d.f, binary.LittleEndian, b)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		if _, err = d.f.Seek(0, io.SeekStart); err == nil {
			err = binary.Read(d.f, binary.LittleEndian, b)
		}
	}
	return err
}

func (d *source) Close() { d.f.Close() }
