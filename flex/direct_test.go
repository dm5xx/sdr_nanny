package flex

import (
	"math"
	"net"
	"sync"
	"testing"
	"time"
)

type testDirect struct{ testFE }

func (testDirect) MaxHz() float64                       { return 60e6 }
func (testDirect) Level() float64                       { return -73 }
func (testDirect) Pitch() float64                       { return 600 }
func (testDirect) Spectrum(_, _ float64, out []float32) { clear(out) }

type dialRig struct {
	mu   sync.Mutex
	hz   float64
	mode string
}

func (r *dialRig) Follow(hz float64, m string) { r.mu.Lock(); r.hz, r.mode = hz, m; r.mu.Unlock() }
func (r *dialRig) Dial() (float64, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hz, r.mode, true
}
func (*dialRig) PTT(bool) bool   { return true }
func (*dialRig) Key(bool) bool   { return false }
func (*dialRig) Online() bool    { return true }
func (*dialRig) Power() int      { return 0 }
func (*dialRig) SetPower(int)    {}
func (*dialRig) State() string   { return "" }
func (*dialRig) Hints() []string { return nil }

// TestDirect: the radio's own receiver, beside one with samples.
func TestDirect(t *testing.T) {
	s := New(Config{Name: "T", Model: "FLEX-6700", MaxSlices: 4})
	s.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer s.udp.Close()
	icom, other := &dialRig{hz: 7.1e6, mode: "LSB"}, &dialRig{hz: 21e6, mode: "USB"}
	ti, to := s.AddTRX("IC7300", true), s.AddTRX("FTDX10", true)
	ti.SetRig(icom)
	to.SetRig(other)
	d := s.AddDirect(ti, testDirect{})
	wide := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	d.SetOnline(true)
	if s.firstOnline() != d {
		t.Fatal("der Icom allein genügt nicht als Empfänger")
	}
	wide.SetOnline(true)
	if s.firstOnline() != wide || s.hf() != wide {
		t.Fatal("der Breitbandempfänger hat nicht Vorrang")
	}
	x := &session{s: s, dax: map[int]*daxStream{}, rxStream: 1, pitch: 600, out: make(chan string, 10000)}
	s.mu.Lock()
	s.sessions[x] = true
	p := &pan{sess: x, center: 14e6, span: 2e5, src: wide, want: "RX888"}
	s.pans[0] = p
	mk := func(ant, hz string) *slice {
		if c, _, _ := x.slice([]string{"slice", "create", "freq=" + hz, "mode=USB", "rxant=" + ant}); c != 0 {
			t.Fatalf("Slice auf %s: %x", ant, c)
		}
		return s.slices[len(s.slices)-1]
	}
	to.up = true
	tx := mk("RX888", "21.0") // transmits on the FTDX10
	ti.up = true
	a := mk("IC7300", "14.2")
	s.mu.Unlock()
	if tx.trx != to || a.p.Freq != 7.1e6 || a.p.Mode != "LSB" {
		t.Fatalf("Slice am Icom beginnt bei %.0f %s, nicht am Knopf", a.p.Freq, a.p.Mode)
	}
	s.tickTRX()
	x.slice([]string{"slice", "tune", "1", "7.150000"})
	if hz, _, _ := icom.Dial(); hz != 7.15e6 {
		t.Fatalf("Icom folgt seinem Empfangs-Slice nicht: %.0f", hz)
	}
	if hz, _, _ := other.Dial(); hz != 21e6 {
		t.Fatalf("FTDX10 verstellt: %.0f", hz)
	}
	icom.Follow(7.03e6, "CW")
	ti.Changed(7.03e6, "CW")
	if a.p.Freq != 7.03e6 || a.p.Mode != "CW" || tx.p.Freq != 21e6 {
		t.Fatalf("Knopf: Icom-Slice %.0f %s, Sende-Slice %.0f", a.p.Freq, a.p.Mode, tx.p.Freq)
	}
	// Transmitting on the Icom: now that slice leads, and the other is deaf.
	s.mu.Lock()
	x.slice([]string{"slice", "set", "0", "txant=IC7300"})
	if s.leader(ti) != tx {
		t.Error("der Sende-Slice führt nicht")
	}
	s.mu.Unlock()
	if hz, _, _ := icom.Dial(); hz != 21e6 {
		t.Errorf("Icom steht vor dem Senden auf %.0f", hz)
	}
	tone := make([]float32, 480)
	for i := range tone {
		tone[i] = .1 * float32(math.Sin(float64(i)*2*math.Pi*600/24000))
	}
	loud := func() (m float32) {
		s.audioMu.Lock()
		a.fifo = nil
		s.audioMu.Unlock()
		for range 40 {
			d.Audio(tone)
		}
		s.audioMu.Lock()
		defer s.audioMu.Unlock()
		for _, v := range a.fifo[len(a.fifo)/2:] {
			m = max(m, v)
		}
		return
	}
	if v := loud(); v > .001 {
		t.Errorf("Slice neben dem Knopf hört %.3f", v)
	}
	x.slice([]string{"slice", "set", "0", "txant=FTDX10"})
	s.tickTRX()
	if hz, _, _ := icom.Dial(); hz != 7.03e6 {
		t.Errorf("Icom kehrt nicht zu seinem Slice zurück: %.0f", hz)
	}
	if v := loud(); v < .05 {
		t.Errorf("Slice am Knopf hört nur %.3f", v)
	}
	s.txOn.Store(true)
	if v := loud(); v > .001 {
		t.Errorf("beim Senden zu hören: %.3f", v)
	}
	s.txOn.Store(false)

	// Without a sound card silence keeps the clock running.
	s.audioMu.Lock()
	s.listeners[x] = true
	x.mix = []*slice{a}
	n := x.rxSeq
	s.audioMu.Unlock()
	x.dest.Store(s.udp.LocalAddr().(*net.UDPAddr))
	stop := make(chan struct{})
	go d.RunAudio(func(func([]float32), <-chan struct{}) {}, stop)
	time.Sleep(600 * time.Millisecond)
	close(stop)
	s.audioMu.Lock()
	if x.rxSeq == n {
		t.Error("ohne Soundkarte steht der Ton aller Slices")
	}
	s.audioMu.Unlock()
}

// directPair is an Icom that also receives and a second transceiver, with one client.
func directPair(t *testing.T) (*Server, *session, *Source, *dialRig, *dialRig) {
	s := New(Config{Name: "T", Model: "FLEX-6700", MaxSlices: 4})
	s.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	t.Cleanup(func() { s.udp.Close() })
	other, icom := &dialRig{hz: 21e6, mode: "USB"}, &dialRig{hz: 7.1e6, mode: "LSB"}
	to, ti := s.AddTRX("FTDX10", true), s.AddTRX("IC7300", true)
	to.SetRig(other)
	ti.SetRig(icom)
	to.up, ti.up = true, true
	wide := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	d := s.AddDirect(ti, testDirect{})
	wide.SetOnline(true)
	d.SetOnline(true)
	x := &session{s: s, dax: map[int]*daxStream{}, rxStream: 1, pitch: 600, out: make(chan string, 10000)}
	s.sessions[x] = true
	s.pans[0] = &pan{sess: x, center: 14e6, span: 2e5, src: wide, want: "RX888"}
	return s, x, d, other, icom
}

// TestSplitRadios: receive on the Icom, transmit on the other.
func TestSplitRadios(t *testing.T) {
	_, x, _, other, icom := directPair(t)
	x.slice([]string{"slice", "create", "freq=21.0", "mode=USB", "rxant=RX888"})
	x.slice([]string{"slice", "set", "0", "rxant=IC7300"})
	x.slice([]string{"slice", "tune", "0", "14.200000"})
	a, _, _ := other.Dial()
	b, _, _ := icom.Dial()
	if a != 14.2e6 || b != 14.2e6 {
		t.Fatalf("Sender steht auf %.0f, Empfänger auf %.0f", a, b)
	}
}

// TestLeaderBack: a short visit to another slice does not leave the radio there.
func TestLeaderBack(t *testing.T) {
	s, x, _, _, icom := directPair(t)
	x.slice([]string{"slice", "create", "freq=21.0", "mode=USB", "rxant=RX888"})
	x.slice([]string{"slice", "create", "freq=7.1", "mode=LSB", "rxant=IC7300"})
	s.tickTRX()
	x.slice([]string{"slice", "create", "freq=7.2", "mode=LSB", "rxant=IC7300"})
	x.slice([]string{"slice", "tune", "2", "7.200000"})
	x.slice([]string{"slice", "set", "0", "active=1"})
	s.tickTRX()
	hz, _, _ := icom.Dial()
	if l := s.leader(s.trxs[1]); l.p.Freq != hz {
		t.Fatalf("führender Slice auf %.0f, Gerät auf %.0f", l.p.Freq, hz)
	}
}

// TestAudioClock: neither a missing nor a stalling sound card upsets the time.
func TestAudioClock(t *testing.T) {
	for _, c := range []struct {
		name  string
		rec   func(sink func([]float32), stop <-chan struct{})
		limit float64 // samples off
	}{
		{"fehlt", func(func([]float32), <-chan struct{}) {}, 2400},
		{"stockt", func(sink func([]float32), stop <-chan struct{}) {
			start, x := time.Now(), make([]float32, 480)
			for n := 0; ; n++ {
				due := start.Add(time.Duration(n) * 10 * time.Millisecond)
				if k := n % 100; k >= 50 && k < 65 { // 150 ms late, then all at once
					due = start.Add(time.Duration(n-k+65) * 10 * time.Millisecond)
				}
				select {
				case <-stop:
					return
				case <-time.After(time.Until(due)):
				}
				sink(x)
			}
		}, 2400},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, x, d, _, _ := directPair(t)
			x.slice([]string{"slice", "create", "freq=7.1", "mode=LSB", "rxant=IC7300"})
			x.dest.Store(s.udp.LocalAddr().(*net.UDPAddr))
			s.audioMu.Lock()
			s.listeners[x] = true
			s.audioMu.Unlock()
			sent := func() int { s.audioMu.Lock(); defer s.audioMu.Unlock(); return s.sent }
			stop := make(chan struct{})
			go d.RunAudio(c.rec, stop)
			time.Sleep(300 * time.Millisecond)
			n, at := sent(), time.Now()
			var stall time.Duration // the computer itself may stand still
			for prev := at; time.Since(at) < 5*time.Second; {
				time.Sleep(5 * time.Millisecond)
				now := time.Now()
				stall, prev = max(stall, now.Sub(prev)), now
			}
			got, want := float64(sent()-n), time.Since(at).Seconds()*24000
			close(stop)
			if stall > 200*time.Millisecond {
				t.Skipf("Rechner stand %v still, Messung wertlos", stall)
			}
			if math.Abs(got-want) > c.limit {
				t.Errorf("%.0f Abtastwerte statt %.0f", got, want)
			}
		})
	}
}

// TestListenerReturns: a radio that only listens never moves the transmitter by
// coming back, and joins the slice again after a transmission.
func TestListenerReturns(t *testing.T) {
	s, x, d, other, icom := directPair(t)
	ti, to := s.trxs[1], s.trxs[0]
	at := func(what string, tx, rx float64) {
		t.Helper()
		a, _, _ := other.Dial()
		b, _, _ := icom.Dial()
		if l := s.slices[0]; a != tx || b != rx || l.p.Freq != tx {
			t.Fatalf("%s: Slice %.0f, Sender %.0f, Empfänger %.0f", what, l.p.Freq, a, b)
		}
	}
	x.slice([]string{"slice", "create", "freq=21.0", "mode=USB", "rxant=RX888"})
	x.slice([]string{"slice", "set", "0", "rxant=IC7300"})
	d.SetOnline(false)
	ti.up = false
	x.slice([]string{"slice", "tune", "0", "14.200000"})
	icom.Follow(7.1e6, "LSB") // switched on again elsewhere
	d.SetOnline(true)
	icom.Follow(7.1e6, "LSB")
	ti.Changed(7.1e6, "LSB")
	at("zurück", 14.2e6, 14.2e6)

	to.Keyed(true)
	icom.Follow(14.25e6, "USB") // its knob, while the other transmits
	ti.Changed(14.25e6, "USB")
	to.Keyed(false)
	at("nach dem Senden", 14.2e6, 14.2e6)

	icom.Follow(14.3e6, "USB") // the knob still leads when nobody transmits
	ti.Changed(14.3e6, "USB")
	at("Knopf", 14.3e6, 14.3e6)
}
