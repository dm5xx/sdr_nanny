package rig

import (
	"math"
	"testing"
	"time"
)

func TestFTDX10Output(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", rm: [2]int{150, 52}, alc: 10}
	r, wait, events := startYaesu(t, f)
	if _, _, _, ok := r.Output(); ok {
		t.Error("Messwert beim Empfang")
	}
	r.PTT(true)
	wait("Messwert", func() bool { w, s, _, ok := r.Output(); return ok && w == 50 && s == 1.5 })
	if a, ok := r.ALC(); !ok || a != 10./43 {
		t.Errorf("ALC %v %v", a, ok)
	}
	f.with(func() { f.alc = -1 }) // power and SWR stay
	wait("ohne ALC", func() bool { _, ok := r.ALC(); w, _, _, o := r.Output(); return !ok && o && w == 50 })
	f.with(func() { f.alc = 60 }) // one lost answer is not the end
	wait("ALC wieder da", func() bool { a, ok := r.ALC(); return ok && a == 1 })
	f.with(func() { f.rm = [2]int{5, 200} }) // a pause in speech
	wait("ohne Leistung kein SWR", func() bool { w, s, _, ok := r.Output(); return ok && w < 1 && s == 0 })
	r.PTT(false)
	wait("Empfang", func() bool { e := events(); return e[len(e)-1] == "false" })
	if _, _, _, ok := r.Output(); ok {
		t.Error("Messwert nach dem Senden")
	}
}

// A radio without these meters transmits and ends all the same.
func TestFTDX10NoOutput(t *testing.T) {
	for _, no := range []string{"?", "-"} {
		t.Run(no, func(t *testing.T) {
			f := &fakeYaesu{hz: 7100000, mode: "1", rmNo: no}
			r, wait, events := startYaesu(t, f)
			r.PTT(true)
			wait("sendet", func() bool { e := events(); return e[len(e)-1] == "true" })
			time.Sleep(3 * time.Second) // the end does not wait for more than one answer
			if _, _, _, ok := r.Output(); ok {
				t.Error("erfundener Messwert")
			}
			r.PTT(false)
			wait("Empfang", func() bool { e := events(); return e[len(e)-1] == "false" })
			f.with(func() {
				if f.rms > 3 || f.ids != 1 {
					t.Errorf("%d-mal gefragt, %d Sitzungen", f.rms, f.ids)
				}
			})
			if h := r.Hints(); len(h) != 1 || h[0] != noMeterHint {
				t.Error("Hinweise: ", h)
			}
			f.with(func() { f.rmNo = "" }) // the next transmission is protected again
			r.PTT(true)
			wait("Messwert", func() bool { _, _, _, ok := r.Output(); return ok && len(r.Hints()) == 0 })
		})
	}
}

// Keyed at the radio: meters that failed in one transmission are asked again in the next.
func TestFTDX10OutputByHand(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "3", rm: [2]int{56, 0}, rmNo: "?"}
	r, wait, events := startYaesu(t, f)
	f.with(func() { f.tx = 2 })
	wait("gibt auf", func() bool { return len(r.Hints()) == 1 })
	f.with(func() { f.tx = 0 })
	wait("Empfang", func() bool { e := events(); return len(e) > 0 && e[len(e)-1] == "false" })
	f.with(func() { f.rmNo, f.tx = "", 2 })
	wait("Messwert", func() bool { w, _, _, ok := r.Output(); return ok && w == 10 && len(r.Hints()) == 0 })
}

func TestMeterPoints(t *testing.T) {
	for _, c := range [][3]float64{{0, 0, 1}, {38, 5.3, 1.3385}, {207, 100, 4.5397}, {255, 100, 25}} {
		if w, s := scale(yaesuWatts, c[0]), scale(yaesuSWR, c[0]); w != c[1] || math.Abs(s-c[2]) > .01 {
			t.Errorf("%v: %v W, SWR %v", c[0], w, s)
		}
	}
}
