package flex

import (
	"math"
	"testing"
	"time"
)

// ownRig is a transmitter with a wattmeter and a transmit filter, like the FTDX10.
type ownRig struct {
	wattRig
	at time.Time
}

func (r *ownRig) Output() (float64, float64, time.Time, bool) { return r.w, r.swr, r.at, r.ok }
func (r *ownRig) Controls() map[string]int                    { return map[string]int{FilterLow: 200, FilterHigh: 2800} }
func (r *ownRig) SetControl(string, int)                      {}
func (r *ownRig) Effect(string) string                        { return "" }

// span of the drawn signal beside the carrier and its highest value over a floor of -100, full scale at 0
func ownShape(s *Server, lay *overlay, hz, width float64) (lo, hi, top, peak float64, ok bool) {
	s.mu.Lock()
	t := s.onAir()
	d := s.drawn(t)
	s.mu.Unlock()
	db := make([]float32, 1000)
	for i := range db {
		db[i] = -100
	}
	ok = lay.over(&s.air, t, d, hz, width, db, 0)
	lo, hi, top = math.Inf(1), math.Inf(-1), -100
	for i, v := range db {
		f := (float64(i)+.5)*width/1000 - width/2
		if float64(v) > top {
			top, peak = float64(v), f
		}
		if v > -60 {
			lo, hi = min(lo, f), max(hi, f)
		}
	}
	return
}

func TestOwnSignalKeyedByHand(t *testing.T) {
	const hz = 7.028e6
	for _, c := range []struct {
		mode   string
		lo, hi float64
	}{{"CW", 0, 0}, {"USB", 200, 2800}, {"DIGU", 200, 2800}, {"LSB", -2800, -200}, {"AM", -3000, 3000}} {
		s, _, trx, _, _ := tuneServer(c.mode)
		s.slices[0].p.Freq = hz
		r := &ownRig{wattRig: wattRig{w: 10, swr: 1.1, ok: true}, at: time.Now()}
		trx.rig = r
		lay := &overlay{}
		if _, _, _, _, ok := ownShape(s, lay, hz, 10e3); ok {
			t.Fatal(c.mode, "beim Empfang")
		}
		trx.Keyed(true)
		lo, hi, top, _, ok := ownShape(s, lay, hz, 10e3)
		if !ok || math.Abs(lo-c.lo) > 11 || math.Abs(hi-c.hi) > 11 || math.Abs(top+10) > .1 {
			t.Errorf("%s: %v %.0f bis %.0f Hz, %.1f dB", c.mode, ok, lo, hi, top)
		}
		if _, _, top, _, _ = ownShape(s, lay, hz+50e3, 10e3); top != -100 {
			t.Error(c.mode, "neben dem Panorama:", top)
		}
		if r.w = 0; c.mode != "CW" { // in CW the peak stays for a moment
			if _, _, _, _, ok = ownShape(s, lay, hz, 10e3); ok {
				t.Error(c.mode, "ohne Leistung")
			}
		}
		trx.Keyed(false)
		if _, _, _, _, ok = ownShape(s, lay, hz, 10e3); ok {
			t.Error(c.mode, "nach dem Senden")
		}
	}
}

// What passes through here is drawn from its samples, also if nobody may listen along.
func TestOwnSignalFromSamples(t *testing.T) {
	const hz = 7.074e6
	for mode, want := range map[string]float64{"DIGU": 1504, "LSB": -1504} {
		s, x, trx, _, _ := tuneServer(mode)
		if !s.air.off {
			t.Fatal("Mithören ist an")
		}
		s.slices[0].p.Freq = hz
		trx.rig = &ownRig{wattRig: wattRig{w: 50, swr: 1.1, ok: true}, at: time.Now()}
		s.txBy, s.txT = x, trx
		trx.Keyed(true)
		lay := &overlay{}
		if _, _, _, _, ok := ownShape(s, lay, hz, 10e3); ok {
			t.Error(mode, "ein Block, bevor Ton kommen konnte")
		}
		pcm := make([]float32, 24000)
		for i := range pcm {
			pcm[i] = .5 * float32(math.Sin(2*math.Pi*1504*float64(i)/48000))
		}
		s.air.audio(trx, pcm)
		lo, hi, top, peak, ok := ownShape(s, lay, hz, 10e3)
		if !ok || math.Abs(peak-want) > 15 || hi-lo > 100 || top < -8 || top > 1 {
			t.Errorf("%s: %v Spitze %.0f Hz, %.0f bis %.0f, %.1f dB", mode, ok, peak, lo, hi, top)
		}
		s.air.mu.Lock()
		s.air.fed = time.Now().Add(-time.Second)
		s.air.mu.Unlock()
		if _, _, _, _, ok = ownShape(s, lay, hz, 10e3); ok {
			t.Error(mode, "der Ton ist versiegt")
		}
		trx.Keyed(false)
	}
}

func TestOwnSignalKeyedHere(t *testing.T) {
	const hz = 7.028e6
	s, x, trx, _, _ := tuneServer("CW")
	s.slices[0].p.Freq = hz
	trx.rig = &ownRig{wattRig: wattRig{ok: true}, at: time.Now()}
	s.txBy, s.txT = x, trx
	trx.Keyed(true)
	s.air.key(trx, true, time.Now())
	time.Sleep(250 * time.Millisecond)
	lay := &overlay{}
	if _, _, top, peak, ok := ownShape(s, lay, hz, 4e3); !ok || math.Abs(peak) > 10 || top < -10 {
		t.Fatalf("Taste gedrückt: %v %.0f Hz %.1f dB", ok, peak, top)
	}
	s.air.key(trx, false, time.Now())
	time.Sleep(250 * time.Millisecond)
	if _, _, top, _, _ := ownShape(s, lay, hz, 4e3); top > -90 {
		t.Fatal("Taste los:", top)
	}
}

// A pause in speech must not begin the averages anew, only the ends of a transmission.
func TestOwnSignalPauses(t *testing.T) {
	n, was := 0, false
	for _, c := range []struct{ onAir bool }{{false}, {true}, {true}, {true}, {false}} {
		if now := afresh(false, c.onAir); now != was {
			n, was = n+1, now
		}
	}
	if n != 2 {
		t.Fatal(n, "Wechsel")
	}
}

// Keyed at the radio less than a second after a transmission from here: the listeners' samples go on, there are no new ones.
func TestOwnSignalHandAfterHere(t *testing.T) {
	const hz = 7.05e6
	for _, mode := range []string{"USB", "CW"} {
		s, x, trx, _, _ := tuneServer(mode)
		s.slices[0].p.Freq = hz
		trx.rig = &ownRig{wattRig: wattRig{w: 10, swr: 1.1, ok: true}, at: time.Now()}
		s.txBy, s.txT = x, trx
		trx.Keyed(true)
		if mode == "CW" {
			s.air.key(trx, true, time.Now())
			time.Sleep(20 * time.Millisecond)
			s.air.key(trx, false, time.Now())
		} else {
			s.air.audio(trx, make([]float32, 24000))
		}
		trx.Keyed(false)
		trx.Keyed(true)
		if _, _, top, _, ok := ownShape(s, &overlay{}, hz, 10e3); !ok || math.Abs(top+10) > .1 {
			t.Error(mode, ok, top)
		}
		trx.Keyed(false)
	}
}

type splitRig struct {
	ownRig
	aside bool
}

func (r *splitRig) Aside() bool { return r.aside }

// In split the radio transmits somewhere else than where the slice is.
func TestOwnSignalSplit(t *testing.T) {
	s, _, trx, _, _ := tuneServer("CW")
	s.slices[0].p.Freq = 7.028e6
	r := &splitRig{ownRig: ownRig{wattRig: wattRig{w: 10, swr: 1.1, ok: true}, at: time.Now()}}
	trx.rig = r
	trx.Keyed(true)
	if _, _, _, _, ok := ownShape(s, &overlay{}, 7.028e6, 10e3); !ok {
		t.Fatal("ohne Split nichts")
	}
	r.aside = true
	if _, _, _, _, ok := ownShape(s, &overlay{}, 7.028e6, 10e3); ok {
		t.Fatal("an der falschen Stelle")
	}
	trx.Keyed(false)
}

// Fast dits as recorded at an FTDX10 on 2026-12-29: polled five times a second, most of a second with and one without power.
func TestCWPeakHold(t *testing.T) {
	s, x, trx, _, _ := tuneServer("CW")
	r := &ownRig{wattRig: wattRig{w: 10, swr: 1.1, ok: true}}
	trx.rig = r
	now := time.Now()
	read := func(w float64, ms int) float64 {
		r.w, r.at = w, now.Add(time.Duration(ms)*time.Millisecond)
		return meterOf(x.txMeters(), meterPower)
	}
	trx.Keyed(true)
	for i, w := range []float64{10, 10, 0, 0, 0, 0, 0, 0, 4, 10, 0} {
		if v := read(w, i*200); v != 40 {
			t.Fatal("springt:", i, v)
		}
	}
	if v := read(1, 1800+1400); v != 40 {
		t.Fatal("zu früh:", v)
	}
	if v := read(1, 1800+1600); v != 30 {
		t.Fatal("bleibt stehen:", v)
	}
	trx.Keyed(false)
	if v := read(0, 4000); v != 0 {
		t.Fatal("Empfang:", v)
	}
	s.slices[0].p.Mode = "USB" // speech is shown as measured
	trx.Keyed(true)
	read(10, 5000)
	if v := read(1, 5200); v != 30 {
		t.Fatal("SSB:", v)
	}
	trx.Keyed(false)
}
