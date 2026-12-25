// Package sim generates a plausible shortwave spectrum in place of the RX888,
// so the whole chain can be tried without hardware.
package sim

import (
	"math"
	"math/rand"
	"sync/atomic"
	"time"
)

const loop = 1 << 20 // samples per repetition; carriers sit on its 58.6 Hz grid

type Source struct {
	Rate float64
	gain atomic.Uint64
}

func (s *Source) SetGain(db float64) error { s.gain.Store(math.Float64bits(db)); return nil }
func (s *Source) NetGain() float64         { return math.Float64frombits(s.gain.Load()) }
func (s *Source) FullScaleDBm() float64    { return 1.4 }
func (s *Source) GainRange() (int, int)    { return -30, 34 }
func (s *Source) State() string            { return "Simulator (kein RX888 in Benutzung)" }

// Signals are the test carriers: frequency and level at the antenna.
var Signals = []struct{ MHz, DBm float64 }{
	{1.840, -90}, {3.573, -80}, {3.700, -73}, {5.000, -85}, {7.074, -75}, {7.150, -73}, {10.000, -80}, {10.136, -95},
	{14.074, -73}, {14.200, -100}, {18.100, -90}, {21.074, -85}, {24.915, -100}, {28.074, -95}, {28.400, -110},
}

const cwText = "CQ CQ DE RX888 RX888 K   "

var morse = map[rune]string{'C': "-.-.", 'Q': "--.-", 'D': "-..", 'E': ".", 'R': ".-.", 'X': "-..-", '8': "---..", 'K': "-.-"}

// Run writes samples at the real-time rate until stop closes.
func (s *Source) Run(sink func([]int16), onState func(bool), stop <-chan struct{}) {
	grid := s.Rate / loop
	amp := func(dbm float64) float64 { return 32768 * math.Pow(10, (dbm-1.4)/20) }
	base, cw := make([]float32, loop), make([]float32, loop)
	add := func(dst []float32, hz, a, ph float64) {
		k := int(math.Round(hz / grid))
		for i := range dst {
			dst[i] += float32(a * math.Cos(2*math.Pi*(float64(k*i%loop)/loop+ph)))
		}
	}
	for _, c := range Signals {
		if c.MHz*1e6 < s.Rate/2 {
			add(base, c.MHz*1e6, amp(c.DBm), rand.Float64())
		}
	}
	// An AM broadcast station on 6.070 MHz with a 1 kHz tone. Equal phases make it
	// amplitude modulation rather than phase modulation.
	add(base, 6.07e6, amp(-50), 0)
	add(base, 6.07e6+17*grid, amp(-58), 0)
	add(base, 6.07e6-17*grid, amp(-58), 0)
	// White noise, about -120 dBm in an SSB filter.
	n := amp(-120) * math.Sqrt(s.Rate/2/2800) / math.Sqrt2
	for i := range base {
		base[i] += float32(rand.NormFloat64() * n)
	}
	add(cw, 14.025e6, amp(-80), 0)
	var keys []bool // in dits of 60 ms
	for _, c := range cwText {
		if c == ' ' {
			keys = append(keys, false, false, false, false)
			continue
		}
		for _, e := range morse[c] {
			keys = append(keys, true)
			if e == '-' {
				keys = append(keys, true, true)
			}
			keys = append(keys, false)
		}
		keys = append(keys, false, false)
	}
	onState(true)
	buf := make([]int16, 128<<10)
	start := time.Now()
	for pos := int64(0); ; pos += int64(len(buf)) {
		g := float32(math.Pow(10, s.NetGain()/20))
		k := float32(0)
		if keys[int(float64(pos)/s.Rate/.06)%len(keys)] {
			k = g
		}
		o := int(pos % loop)
		b, c := base[o:o+len(buf)], cw[o:o+len(buf)]
		r := uint32(pos>>17)*2654435761 | 1
		for i := range buf {
			r ^= r << 13
			r ^= r >> 17
			r ^= r << 5
			v := b[i]*g + c[i]*k + float32(r>>16)*(1.0/65536) // dither
			buf[i] = int16(int32(min(max(v, -32768), 32767)+32768) - 32768)
		}
		sink(buf)
		due := start.Add(time.Duration(float64(pos+int64(len(buf))) / s.Rate * 1e9))
		if d := time.Until(due); d > 0 {
			select {
			case <-stop:
				return
			case <-time.After(d):
			}
		} else {
			if d < -time.Second {
				start = time.Now().Add(-time.Duration(float64(pos) / s.Rate * 1e9))
			}
			select {
			case <-stop:
				return
			default:
			}
		}
	}
}
