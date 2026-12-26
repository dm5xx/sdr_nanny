package flex

import "testing"

// selfRadio is receiver and transmitter in one, like the SunSDR.
type selfRadio struct{ tuneRig }

func (*selfRadio) SetGain(float64) error                      { return nil }
func (*selfRadio) NetGain() float64                           { return 0 }
func (*selfRadio) FullScaleDBm() float64                      { return 0 }
func (*selfRadio) GainRange() (int, int)                      { return 0, 0 }
func (*selfRadio) State() string                              { return "" }
func (*selfRadio) Transmitted(_, _ float64, _ []float32) bool { return true }

func TestSelfView(t *testing.T) {
	s, _, trx, _, _ := tuneServer("USB")
	r := &selfRadio{}
	trx.SetRig(r)
	own, other := &Source{fe: r}, &Source{fe: &selfRadio{}}
	if s.selfView(own) != nil {
		t.Fatal("own signal while receiving")
	}
	s.txOn.Store(true)
	if s.selfView(own) != nil {
		t.Fatal("own signal while nobody transmits")
	}
	s.txT = trx
	if s.selfView(own) == nil {
		t.Fatal("the transmitting radio's own receiver shows silence")
	}
	if s.selfView(other) != nil || s.selfView(&Source{}) != nil {
		t.Fatal("another receiver hears the band itself and must go on showing it")
	}
	trx.SetRig(&tuneRig{})
	if s.selfView(own) != nil {
		t.Fatal("a radio that does not know its signal")
	}
}
