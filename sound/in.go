package sound

import (
	"log"
	"sync"
	"time"
)

// In records from a sound card, e.g. what a transceiver sends over USB.
type In struct {
	Name string // part of the device name

	mu    sync.Mutex
	state string
}

// recorder delivers blocks of interleaved 16-bit stereo; Record waits for the next one.
type recorder interface {
	Record(b []int16) error
	Close()
}

func (i *In) State() string { i.mu.Lock(); defer i.mu.Unlock(); return i.state }

func (i *In) say(s string) {
	i.mu.Lock()
	news := i.state != s
	i.state = s
	i.mu.Unlock()
	if news {
		log.Printf("[audio] %s", s)
	}
}

// Run hands 10 ms blocks of 48 kHz mono to sink until stop closes, and reopens
// the device whenever it goes away. The block is only valid during the call.
func (i *In) Run(sink func([]float32), stop <-chan struct{}) {
	b, x := make([]int16, 2*block), make([]float32, block)
	for {
		d, full, err := openRecorder(i.Name)
		if err == nil {
			for err == nil {
				select {
				case <-stop:
					d.Close()
					return
				default:
				}
				if err = d.Record(b); err == nil {
					for k := range x { // a mono source may fill one side only
						x[k] = (float32(b[2*k]) + float32(b[2*k+1])) / 65536
					}
					i.say("Empfangston von: " + full) // not before: some devices open and stay silent
					sink(x)
				}
			}
			d.Close()
		}
		i.say(err.Error())
		select {
		case <-stop:
			return
		case <-time.After(3 * time.Second):
		}
	}
}
