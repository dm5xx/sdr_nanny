package dsp

import (
	"math"
	"sync/atomic"
	"testing"
)

// TestRadioAudio: finished audio passes a slice's filter in every mode.
func TestRadioAudio(t *testing.T) {
	var cal atomic.Uint64
	cal.Store(math.Float64bits(-65))
	run := func(p RxParams, hz, pitch float64) (rms, at float64) {
		var out []float32
		r := NewReceiver(7.68e6, &cal, func(a []float32) { out = append(out, a...) })
		p.AGC, p.AGCOff = "off", 50
		r.SetParams(p)
		var h Halver
		x := make([]float32, 480)
		for n := 0; n < 200; n++ {
			for i := range x {
				x[i] = float32(.1 * math.Sin(2*math.Pi*hz*float64(n*480+i)/48000))
			}
			r.Audio(h.Run(x), -80, pitch)
		}
		if s := r.SMeter(); math.Abs(s+80) > .5 {
			t.Errorf("S-Meter %.1f statt -80 dBm", s)
		}
		y := out[len(out)/2:]
		cross := 0
		for i, v := range y {
			rms += float64(v * v)
			if i > 0 && y[i-1] < 0 && v >= 0 {
				cross++
			}
		}
		return math.Sqrt(rms / float64(len(y))), float64(cross) * AudioRate / float64(len(y))
	}
	ref, _ := run(RxParams{Mode: "USB", Lo: 100, Hi: 2900}, 1000, 600)
	if ref < .01 {
		t.Fatalf("kein Ton: %g", ref)
	}
	for _, c := range []struct {
		p         RxParams
		hz, heard float64 // 0 = filtered out
	}{
		{RxParams{Mode: "USB", Lo: 100, Hi: 2900}, 1000, 1000},
		{RxParams{Mode: "USB", Lo: 100, Hi: 2400}, 2800, 0},
		{RxParams{Mode: "LSB", Lo: -2900, Hi: -100}, 1000, 1000},
		{RxParams{Mode: "DIGL", Lo: -1200, Hi: -100}, 1500, 0},
		{RxParams{Mode: "CW", Lo: -200, Hi: 200, Pitch: 500}, 700, 500}, // the radio's pitch becomes the client's
		{RxParams{Mode: "CW", Lo: -200, Hi: 200, Pitch: 500}, 1200, 0},
		{RxParams{Mode: "AM", Lo: -4000, Hi: 4000}, 1000, 1000},
		{RxParams{Mode: "FM", Lo: -8000, Hi: 8000}, 400, 400},
		{RxParams{Mode: "RTTY", Lo: -285, Hi: 115, Mark: 2125}, 2210, 2210},
	} {
		rms, at := run(c.p, c.hz, 700)
		db := 20 * math.Log10(rms/ref)
		if c.heard == 0 && db > -50 || c.heard != 0 && (math.Abs(db) > 1 || math.Abs(at-c.heard) > 5) {
			t.Errorf("%s mit %.0f Hz: %.1f dB, %.0f Hz", c.p.Mode, c.hz, db, at)
		}
	}
}
