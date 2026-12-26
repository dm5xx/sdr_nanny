package flex

import (
	"math"
	"testing"
	"time"
)

type wattRig struct {
	tuneRig
	w, swr float64
	ok     bool
}

func (r *wattRig) Output() (float64, float64, time.Time, bool) { return r.w, r.swr, time.Now(), r.ok }

func meterOf(m []meterVal, id int) float64 {
	for _, v := range m {
		if v.id == id {
			return v.val
		}
	}
	return math.NaN()
}

func TestTransmitMeters(t *testing.T) {
	s, x, trx, _, _ := tuneServer("USB")
	if s.hasWattmeter() || !math.IsNaN(meterOf(x.txMeters(), meterPower)) {
		t.Fatal("power shown for a radio that does not measure it")
	}
	r := &wattRig{w: 20}
	trx.rig = r
	if v := meterOf(x.txMeters(), meterPower); v != 0 {
		t.Fatalf("receiving: %v dBm", v)
	}
	s.txOn.Store(true)
	s.txBy, s.txT = x, trx
	if !math.IsNaN(meterOf(x.txMeters(), meterPower)) {
		t.Fatal("a value before the radio has reported one")
	}
	r.ok = true
	if v := meterOf(x.txMeters(), meterPower); math.Abs(v-43.01) > .01 {
		t.Fatalf("20 W: %v dBm", v)
	}
	if v := meterOf(x.txMeters(), meterSWR); !math.IsNaN(v) {
		t.Fatalf("SWR without a measurement: %v", v)
	}
	r.swr = 1.5
	if v := meterOf(x.txMeters(), meterSWR); v != 1.5 {
		t.Fatalf("SWR %v", v)
	}
	r.w, r.swr = 0, 0
	if v := meterOf(x.txMeters(), meterPower); v != 0 {
		t.Fatalf("no power: %v dBm", v)
	}
	a := make([]float32, 480)
	for i := range a {
		a[i] = .5 * float32(math.Sin(2*math.Pi*float64(i)/48))
	}
	trx.mic.level.add(a, time.Now())
	m := x.txMeters()
	if p, v := meterOf(m, meterMicPeak), meterOf(m, meterMic); math.Abs(p+6.02) > .05 || math.Abs(v+9.03) > .05 {
		t.Fatalf("audio: peak %v, mean %v", p, v)
	}
	if v := meterOf((&session{s: s}).txMeters(), meterMicPeak); v != quiet {
		t.Fatalf("another client sees the audio: %v", v)
	}
	trx.mic.level.add(a, time.Now()) // the end of a transmission that no meter has read
	s.txOn.Store(false)
	s.txBy, s.txT = nil, nil
	if v := meterOf(x.txMeters(), meterSWR); !math.IsNaN(v) {
		t.Fatalf("SWR while receiving: %v", v)
	}
	if !s.key(x) {
		t.Fatal("not keyed")
	}
	trx.mic.level.add(make([]float32, 480), time.Now())
	if v := meterOf(x.txMeters(), meterMicPeak); v != quiet {
		t.Fatalf("level of the transmission before: %v", v)
	}
	trx.mic.level.add(a, time.Now())
	if p, _ := trx.mic.level.read(time.Now().Add(time.Second)); p != quiet {
		t.Fatalf("level stays after the audio has ended: %v", p)
	}
}
