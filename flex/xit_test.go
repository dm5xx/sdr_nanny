package flex

import (
	"strings"
	"testing"

	"rx888flex/dsp"
)

type xitRig struct {
	tuneRig
	hz     float64
	lo, hi int
	alc    float64
}

func (r *xitRig) Follow(hz float64, _ string) { r.hz = hz }
func (r *xitRig) ALC() (float64, bool)        { return r.alc, true }
func (r *xitRig) Controls() map[string]int    { return map[string]int{FilterLow: r.lo, FilterHigh: r.hi} }
func (r *xitRig) SetControl(name string, v int) { // like the fixed pairs of the FTDX10
	if name == FilterLow {
		r.lo, r.hi = v, 3000-v
	} else {
		r.lo, r.hi = 3000-v, v
	}
}

func TestXIT(t *testing.T) {
	s, x, trx, _, _ := tuneServer("USB")
	r := &xitRig{}
	trx.rig = r
	x.out = make(chan string, 100)
	src := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	const at = 14.2e6
	l := s.txSlice()
	l.src, l.pan, l.p.Freq = src, &pan{src: src, sess: x, center: at, span: 1e5}, at
	l.rx = dsp.NewReceiver(src.FS, &src.cal, func([]float32) {})
	l.filt, l.extra = map[string][2]float64{}, map[string]string{}
	x.slice([]string{"slice", "set", "0", "xit_freq=500"})
	if r.hz != at {
		t.Fatal("aus, aber versetzt:", r.hz-at)
	}
	x.slice([]string{"slice", "set", "0", "xit_on=1"})
	if r.hz != at+500 || l.p.Freq != at {
		t.Fatal(r.hz-at, l.p.Freq-at)
	}
	trx.Changed(at+1500, "USB") // turned at the radio: the slice moves, the offset stays
	if l.p.Freq != at+1000 || r.hz != at+1500 {
		t.Fatal(l.p.Freq-at, r.hz-at)
	}
	x.slice([]string{"slice", "set", "0", "xit_on=0"})
	if r.hz != at+1000 {
		t.Fatal(r.hz - at)
	}
	l.src.trx = trx // it receives for the slice, too: one dial for both
	x.slice([]string{"slice", "set", "0", "xit_on=1"})
	if l.xit || r.hz != at+1000 {
		t.Fatal("XIT am eigenen Empfänger")
	}
	l.src.trx = nil

	// Its receiver fails and it goes to that of the transmitter: AetherSDR has to be told, and "off" counts there, too.
	x.slice([]string{"slice", "set", "0", "xit_on=1"})
	l.src.trx = trx
	s.sessions[x] = true
	for len(x.out) > 0 {
		<-x.out
	}
	s.tellAntennas()
	told := ""
	for len(x.out) > 0 {
		told += <-x.out
	}
	if !strings.Contains(told, " xit_on=0") {
		t.Error("nicht gemeldet:", told)
	}
	x.slice([]string{"slice", "set", "0", "xit_on=0"})
	l.src.trx = nil
	if l.apply(); r.hz != at+1000 {
		t.Error("XIT ist wieder da:", r.hz-at)
	}
}

func TestALCMeter(t *testing.T) {
	s, x, trx, _, _ := tuneServer("USB")
	if s.hasALC() {
		t.Fatal("ALC ohne Messung")
	}
	trx.rig = &xitRig{alc: .5}
	if v := meterOf(x.txMeters(), meterALC); v != 0 {
		t.Fatal("Empfang:", v)
	}
	s.txOn.Store(true)
	s.txBy, s.txT = x, trx
	if v := meterOf(x.txMeters(), meterALC); v*128 != 50 {
		t.Fatal(v * 128)
	}
	s.txOn.Store(false)
}

// Keyed at the radio itself: the meters show it, too.
func TestMetersKeyedByHand(t *testing.T) {
	s, x, trx, _, _ := tuneServer("CW")
	trx.rig = &xitRig{alc: .5}
	trx.Keyed(true)
	if v := meterOf(x.txMeters(), meterALC); v*128 != 50 || s.txT != nil {
		t.Fatal(v*128, s.txT)
	}
	trx.Keyed(false)
	if v := meterOf(x.txMeters(), meterALC); v != 0 || s.hand != nil {
		t.Fatal("nach dem Senden:", v)
	}
	trx.rig = &wattRig{w: 10, swr: 1.5, ok: true}
	trx.Keyed(true)
	if p, swr := meterOf(x.txMeters(), meterPower), meterOf(x.txMeters(), meterSWR); p != 40 || swr != 1.5 {
		t.Fatal("10 W sind 40 dBm:", p, swr)
	}
	trx.Keyed(false)
	if p := meterOf(x.txMeters(), meterPower); p != 0 {
		t.Fatal("nach dem Senden:", p)
	}
}

// AetherSDR always sends both edges.
func TestFilterEdges(t *testing.T) {
	_, x, trx, _, _ := tuneServer("USB")
	r := &xitRig{lo: 100, hi: 2900}
	trx.rig = r
	x.out = make(chan string, 100)
	x.command("1", "transmit set filter_low=200 filter_high=2900")
	if r.lo != 200 || r.hi != 2800 {
		t.Fatal(r.lo, r.hi)
	}
	x.command("2", "transmit set filter_low=200 filter_high=2600")
	if r.lo != 400 || r.hi != 2600 {
		t.Fatal(r.lo, r.hi)
	}
}
