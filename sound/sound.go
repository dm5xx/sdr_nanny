// Package sound plays the transmit audio into the transceiver's USB sound card.
package sound

import (
	"log"
	"sync"
	"time"
)

const (
	Rate    = 48000
	block   = Rate / 100             // 10 ms
	prefill = 6 * block              // what is collected before playing: rides out network jitter
	limit   = 25 * block             // more than this and the oldest is dropped
	Delay   = 130 * time.Millisecond // from Write to the loudspeaker terminal, about
)

// Out is an endless mono 48 kHz player. It plays silence when it has nothing.
type Out struct {
	Name string // part of the device name

	mu    sync.Mutex
	q     []float32
	going bool
	state string
	Under int64 // times it ran dry while playing
}

// device plays blocks of interleaved 16-bit stereo; Play blocks until there is room.
type device interface {
	Play(b []int16) error
	Close()
}

// Write queues samples in -1..1.
func (o *Out) Write(x []float32) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.q = append(o.q, x...)
	if n := len(o.q) - limit; n > 0 {
		o.q = o.q[:copy(o.q, o.q[n:])]
	}
}

// Reset forgets everything queued, for the start of a transmission.
func (o *Out) Reset() { o.mu.Lock(); o.q, o.going = o.q[:0], false; o.mu.Unlock() }

func (o *Out) State() string { o.mu.Lock(); defer o.mu.Unlock(); return o.state }

func (o *Out) say(s string) {
	o.mu.Lock()
	new := o.state != s
	o.state = s
	o.mu.Unlock()
	if new {
		log.Printf("[audio] %s", s)
	}
}

// next takes 10 ms from the queue.
func (o *Out) next(b []int16) {
	clear(b)
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.going && len(o.q) < prefill {
		return
	}
	o.going = true
	n := min(block, len(o.q))
	for i, v := range o.q[:n] {
		s := int16(min(max(v, -1), 1) * 32767)
		b[2*i], b[2*i+1] = s, s
	}
	o.q = o.q[:copy(o.q, o.q[n:])]
	if n < block {
		o.going = false
		o.Under++
	}
}

// Run plays until stop closes and reopens the device whenever it goes away.
func (o *Out) Run(stop <-chan struct{}) {
	b := make([]int16, 2*block)
	for {
		d, full, err := openDevice(o.Name)
		if err == nil {
			o.say("Mikrofon-Ausgabe: " + full)
			o.Reset()
			for err == nil {
				select {
				case <-stop:
					d.Close()
					return
				default:
				}
				o.next(b)
				err = d.Play(b)
			}
			d.Close()
		}
		o.say(err.Error())
		select {
		case <-stop:
			return
		case <-time.After(3 * time.Second):
		}
	}
}
