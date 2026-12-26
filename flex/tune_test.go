package flex

import (
	"math"
	"sync"
	"testing"
	"time"
)

type tuneRig struct {
	drivenRig
	atu, cw bool
	after   int
	atKey   int // power when it was keyed
}

func (r *tuneRig) PTT(on bool) bool {
	if on {
		r.atKey = r.power
	}
	return r.testRig.PTT(on)
}
func (r *tuneRig) Key(down bool) bool        { r.cw = down; return true }
func (r *tuneRig) PowerAfter(p int)          { r.after = p }
func (r *tuneRig) AntennaTuner(on bool)      { r.atu = on }
func (r *tuneRig) Controls() map[string]int  { return map[string]int{Proc: 1, MicLevel: 30} }
func (r *tuneRig) SetControl(string, int)    {}
func (r *tuneRig) Effect(name string) string { return name }

type tuneMic struct {
	mu   sync.Mutex
	peak float32
	n    int
}

func (m *tuneMic) Write(x []float32) {
	m.mu.Lock()
	for _, v := range x {
		m.peak = max(m.peak, v)
	}
	m.n += len(x)
	m.mu.Unlock()
}
func (m *tuneMic) Reset()        {}
func (m *tuneMic) State() string { return "" }

func tuneServer(mode string) (*Server, *session, *TRX, *tuneRig, *tuneMic) {
	s := New(Config{Name: "T", MaxSlices: 1})
	r, m := &tuneRig{drivenRig: drivenRig{power: 80}}, &tuneMic{}
	t := s.AddTRX("X", true)
	t.SetRig(r)
	t.SetMic(m, 0, 0)
	t.up = true
	x := &session{s: s, tunePwr: 10, mic: "PC"}
	l := &slice{sess: x, trx: t, tx: true}
	l.p.Mode = mode
	s.slices[0] = l
	return s, x, t, r, m
}

func TestTune(t *testing.T) {
	for _, mode := range []string{"USB", "CW"} {
		s, x, trx, r, m := tuneServer(mode)
		s.mu.Lock()
		ok := s.tune(x)
		again := s.tune(x)
		s.mu.Unlock()
		if !ok || again || !r.key || r.atKey != 10 {
			t.Fatalf("%s: angenommen %v, doppelt %v, getastet %v mit %d %%", mode, ok, again, r.key, r.atKey)
		}
		trx.Keyed(true)
		s.mu.Lock()
		s.setPower(trx, 90) // must not raise the carrier
		s.mu.Unlock()
		time.Sleep(200 * time.Millisecond)
		m.mu.Lock()
		n, peak := m.n, m.peak
		m.mu.Unlock()
		if mode == "CW" && (!r.cw || n != 0) || mode == "USB" && (r.cw || n < 8000 || n > 13000 || math.Abs(float64(peak)-.5) > .01) {
			t.Errorf("%s: Taste %v, %d Werte, Spitze %.2f", mode, r.cw, n, peak)
		}
		s.mu.Lock()
		s.unkey()
		s.mu.Unlock()
		if r.key || r.cw || r.power != 10 {
			t.Errorf("%s: nach dem Ende Sender %v, Taste %v, %d %% schon vor der Meldung des Geräts", mode, r.key, r.cw, r.power)
		}
		trx.Keyed(false)
		m.mu.Lock()
		n = m.n
		m.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		m.mu.Lock()
		if m.n > n {
			t.Error("der Ton läuft weiter")
		}
		m.mu.Unlock()
		if r.power != 90 || s.tuned != nil {
			t.Errorf("%s: danach %d %%", mode, r.power)
		}
	}
	s, x, _, r, _ := tuneServer("USB")
	r.power = 0
	if s.tune(x) || r.key {
		t.Error("TUNE, obwohl die Leistung unbekannt ist")
	}
	r.power = 50
	if s.tune(&session{s: s, tunePwr: 10}) || r.key {
		t.Error("TUNE von einem Fremden")
	}
}

func TestATU(t *testing.T) {
	s, x, trx, r, _ := tuneServer("USB")
	s.mu.Lock()
	ok := s.atu(x)
	both := s.key(x) || s.tune(x)
	s.mu.Unlock()
	if !ok || !r.atu || both || !s.txOn.Load() {
		t.Fatalf("gestartet %v, daneben gesendet %v", ok, both)
	}
	trx.Keyed(false)
	if s.txOn.Load() || s.atuOf != nil || s.txT != nil {
		t.Error("nach dem Ende noch gesperrt")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.key(x) {
		t.Error("danach kein Senden möglich")
	}
}

// Every way to break off a TUNE leaves the key open, the power right and the transmitter free.
func TestTuneBrokenOff(t *testing.T) {
	s, x, trx, r, _ := tuneServer("CW")
	s.mu.Lock()
	s.tune(x)
	s.unkey()
	busy := s.key(x) || s.tune(x)
	s.mu.Unlock()
	trx.Keyed(true) // crossed the end
	if r.cw || busy {
		t.Errorf("Taste zu: %v, wieder getastet: %v", r.cw, busy)
	}
	trx.Keyed(false)
	if r.cw || r.power != 80 || s.tuned != nil {
		t.Errorf("danach Taste %v, Leistung %d", r.cw, r.power)
	}

	s.mu.Lock()
	s.tune(x)
	trx.up = false // the link is lost
	s.tuneOver(trx)
	s.txT, s.txBy = nil, nil
	s.mu.Unlock()
	if r.power != 80 || r.after != 0 {
		t.Errorf("nach dem Verbindungsverlust %d, zu hinterlassen %d", r.power, r.after)
	}
}

func TestATUBrokenOff(t *testing.T) {
	s, x, trx, r, _ := tuneServer("USB")
	s.mu.Lock()
	s.atu(x)
	s.unkey()
	s.mu.Unlock()
	if r.atu || !s.txOn.Load() {
		t.Error("vor der Meldung des Geräts freigegeben oder Tuner nicht gestoppt")
	}
	trx.Keyed(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.key(x) {
		t.Error("danach gesperrt")
	}
}

func TestMapping(t *testing.T) {
	_, _, trx, _, _ := tuneServer("USB")
	if trx.control(true, MicLevel, 50) || !trx.control(false, MicLevel, 5) || trx.control(true, Monitor, 1) || !trx.control(true, Proc, 1) || trx.mic.gain != 1 {
		t.Error("Regler")
	}
	trx.mic = nil // no way for the PC microphone: the control is the radio's
	if !trx.control(true, MicLevel, 50) {
		t.Error("Mic Level ohne PC-Audio")
	}
	for _, m := range trx.mappings() {
		if m.Effect == "" {
			t.Errorf("%s ohne Erklärung", m.Control)
		}
	}
}
