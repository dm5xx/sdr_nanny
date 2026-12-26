package flex

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

type testFE struct{}

func (testFE) SetGain(float64) error { return nil }
func (testFE) NetGain() float64      { return 0 }
func (testFE) FullScaleDBm() float64 { return 0 }
func (testFE) GainRange() (int, int) { return -10, 10 }
func (testFE) State() string         { return "" }

type testTuner struct{ testFE }

func (testTuner) SetCenter(float64)                            {}
func (testTuner) Window() (float64, float64, float64, float64) { return 2.995e6, 3.84e6, 250e3, 3.2e6 }
func (testTuner) AutoMax() int                                 { return 10 }

// TestComeAndGo: devices are switched on and off while a client is connected.
func TestComeAndGo(t *testing.T) {
	s := New(Config{Name: "T", Model: "FLEX-6700R", Port: 45992, IP: "127.0.0.1", MaxSlices: 4})
	a := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	b := s.AddSource("FTDX10", 15.36e6, 0, testTuner{}, 1)
	go s.Run()
	defer s.Close()
	b.SetOnline(true)
	time.Sleep(200 * time.Millisecond)
	c, err := net.Dial("tcp", "127.0.0.1:45992")
	if err != nil {
		t.Fatal(err)
	}
	st := map[string]string{} // fields of slice 0 and of the pan
	line := make(chan string, 1000)
	go func() {
		r := bufio.NewScanner(c)
		for r.Scan() {
			line <- r.Text()
		}
		close(line)
	}()
	closed := false
	settle := func() {
		for {
			select {
			case l, ok := <-line:
				if !ok {
					closed = true
					return
				}
				_, l, _ = strings.Cut(l, "|")
				o := ""
				if strings.HasPrefix(l, "slice 0 ") {
					o = "s."
				} else if strings.HasPrefix(l, "display pan ") {
					o = "p."
				}
				for k, v := range kv(strings.Fields(l)) {
					if o != "" {
						st[o+k] = v
					}
				}
			case <-time.After(300 * time.Millisecond):
				return
			}
		}
	}
	fmt.Fprint(c, "C1|display panafall create\nC2|slice create pan=0x40000000 freq=50.1 mode=USB\n")
	want := func(what, list, rx, pan, f string) {
		t.Helper()
		settle()
		if st["s.ant_list"] != list || st["s.rxant"] != rx || st["p.rxant"] != pan || st["s.rf_frequency"] != f {
			t.Errorf("%s: %v", what, st)
		}
	}
	want("nur SDRplay da", "FTDX10", "FTDX10", "FTDX10", "50.100000")
	a.SetOnline(true)
	want("RX888 kommt dazu", "RX888,FTDX10", "FTDX10", "FTDX10", "50.100000")
	fmt.Fprint(c, "C3|slice tune 0 7.1\nC4|slice set 0 rxant=RX888\n")
	want("umgeschaltet", "RX888,FTDX10", "RX888", "RX888", "7.100000")
	a.SetOnline(false)
	want("RX888 aus: ausweichen", "FTDX10", "FTDX10", "FTDX10", "7.100000")
	a.SetOnline(true)
	want("RX888 wieder da: zurück", "RX888,FTDX10", "RX888", "RX888", "7.100000")
	fmt.Fprint(c, "C5|slice set 0 rxant=GIBTSNICHT\n")
	want("unbekannte Antenne", "RX888,FTDX10", "RX888", "RX888", "7.100000")
	b.SetOnline(false)
	a.SetOnline(false)
	settle()
	if !closed {
		t.Error("alles aus: Verbindung besteht noch")
	}
}

type testRig struct{ key bool }

func (r *testRig) Follow(float64, string)        {}
func (r *testRig) PTT(on bool) bool              { r.key = on; return true }
func (r *testRig) Key(bool) bool                 { return true }
func (r *testRig) Online() bool                  { return true }
func (r *testRig) Dial() (float64, string, bool) { return 0, "", false }
func (r *testRig) Power() int                    { return 0 }
func (r *testRig) SetPower(int)                  {}
func (r *testRig) State() string                 { return "" }
func (r *testRig) Hints() []string               { return nil }

type drivenRig struct {
	testRig
	power, drive int
}

func (r *drivenRig) Power() int     { return r.power }
func (r *drivenRig) SetPower(p int) { r.power = p }
func (r *drivenRig) Drive() int     { return r.drive }
func (r *drivenRig) SetDrive(p int) { r.drive = p }

// The window works the control AetherSDR lacks, but only of a radio that may transmit.
func TestSetDrive(t *testing.T) {
	s := New(Config{Name: "T", MaxSlices: 1})
	r, l := &drivenRig{power: 20, drive: 100}, &drivenRig{drive: 100}
	x, locked := s.AddTRX("X", true), s.AddTRX("Y", false)
	x.SetRig(r)
	locked.SetRig(l)
	x.up, locked.up = true, true
	if !s.SetDrive("X", 60) || r.drive != 60 || r.power != 20 {
		t.Errorf("Drive %d, Leistung %d", r.drive, r.power)
	}
	if s.SetDrive("Y", 5) || s.SetDrive("Z", 5) || l.drive != 100 {
		t.Error("gesperrter oder unbekannter Sender angenommen")
	}
	i := s.Info().TRX
	if n := i[0].Map; i[0].Drive != 60 || len(n) == 0 || n[len(n)-1].Control != "Drive" || n[len(n)-1].Where != 1 {
		t.Errorf("%+v", i[0])
	}
}

// A press that crosses the radio's "receive" must not key with nobody in charge.
func TestKeyedOffDropsPress(t *testing.T) {
	s := New(Config{Name: "T", MaxSlices: 1})
	x := s.AddTRX("X", true)
	r := &testRig{}
	x.SetRig(r)
	x.Keyed(true)
	r.PTT(true)
	x.Keyed(false)
	if r.key {
		t.Error("Tastung bleibt stehen, obwohl der Server niemanden mehr als Sender führt")
	}
}
