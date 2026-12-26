package sunsdr

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"
	"time"
)

// Status packets of a real SunSDR2 PRO, recorded with ExpertSDR3 at 20 W.
const (
	txStatus = "01ff001f0100ee0980000000ff0fffff93000000f441b5089e41fc928d3f9a2a9b41"
	rxStatus = "01ff001f0100000000000000ff0fffff96000000f4410000c01f0000803f00000000"
)

func status(t *testing.T, s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseMeter(t *testing.T) {
	now := time.Now()
	b := status(t, txStatus)
	m := parseMeter(b, now)
	if m == nil || math.Abs(m.watts-19.396) > .001 || math.Abs(m.swr-1.106) > .001 {
		t.Fatalf("on air: %+v", m)
	}
	if m := parseMeter(status(t, rxStatus), now); m == nil || m.watts != 0 || m.swr != 0 {
		t.Fatalf("no power, so no SWR: %+v", m)
	}
	if m := parseMeter(b[:22], now); m != nil {
		t.Fatalf("short packet: %+v", m)
	}
	put := func(at int, v float64) []byte {
		c := append([]byte{}, b...)
		binary.LittleEndian.PutUint32(c[at:], math.Float32bits(float32(v)))
		return c
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), -3, 0, 5000} {
		if m := parseMeter(put(26, v), now); m == nil || m.swr != swrMax {
			t.Fatalf("SWR %v: %+v", v, m)
		}
	}
	if m := parseMeter(put(30, math.NaN()), now); m != nil {
		t.Fatalf("power is not a number: %+v", m)
	}
	c := put(26, 1)
	copy(c[8:10], c[6:8])
	if m := parseMeter(c, now); m == nil || m.swr != swrMax {
		t.Fatalf("total reflection: %+v", m)
	}
}

func TestOutput(t *testing.T) {
	r := New("")
	now := time.Now()
	r.report(&reading{20, 1.5, now})
	if _, _, ok := r.output(now); ok {
		t.Fatal("a reading while receiving")
	}
	r.tx.Store(true)
	if w, s, ok := r.output(now.Add(time.Second)); !ok || w != 20 || s != 1.5 {
		t.Fatalf("%v W, SWR %v, %v", w, s, ok)
	}
	if w, s, ok := r.output(now.Add(stale + time.Second)); !ok || w != 0 || s != 0 {
		t.Fatalf("the radio has fallen silent: %v W, SWR %v, %v", w, s, ok)
	}
	r.report(&reading{5, 3, now})
	if m := r.most.Load(); m.watts != 20 || m.swr != 3 {
		t.Fatalf("highest values: %+v", m)
	}
	r.meter.Store(nil)
	if _, _, ok := r.output(now); ok {
		t.Fatal("a reading before the first report")
	}
}
