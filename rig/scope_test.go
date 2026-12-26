package rig

import (
	"math"
	"strings"
	"testing"
	"time"
)

func b2b(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// scopeLine is what the radio sends over USB: a header, then 50 points at a time.
func scopeLine(centre bool, a, b int64, pts []byte) (l [][]byte) {
	of := (len(pts)+49)/50 + 1
	bcd := func(n int) byte { return byte(n/10<<4 | n%10) }
	h := append([]byte{0, 1, bcd(of), b2b(!centre)}, civFreq(a)...)
	l = append(l, append(append(h, civFreq(b)...), 0))
	for n := 2; n <= of; n++ {
		l = append(l, append([]byte{0, bcd(n), bcd(of)}, pts[(n-2)*50:min((n-1)*50, len(pts))]...))
	}
	return
}

// sweep sends a line every 30 ms with a carrier on the dial; the caller holds mu.
func (f *fakeIcom) sweep() {
	if !f.scopeOn || !f.stream || time.Since(f.lineAt) < 30*time.Millisecond {
		return
	}
	f.lineAt = time.Now()
	pts := make([]byte, 475)
	for i := range pts {
		pts[i] = 20
	}
	pts[237] = 120
	for _, d := range scopeLine(true, f.hz, f.span, pts) {
		f.out = append(append(append(f.out, 0xFE, 0xFE, civMe, f.addr, 0x27, 0), d...), 0xFD)
	}
}

func peak(x []float32) (at int) {
	for i, v := range x {
		if v > x[at] {
			at = i
		}
	}
	return
}

func TestScopeLine(t *testing.T) {
	s := (&Icom{Model: IcomModels[0]}).Receive()
	out := make([]float32, 1000)
	pts := make([]byte, 475)
	for i := range pts {
		pts[i] = 10
	}
	pts[356] = 160 // three quarters up the span
	for _, d := range scopeLine(true, 14100000, 50000, pts) {
		s.frame(d)
	}
	s.Spectrum(14.1e6, 100e3, out)
	if k := peak(out); k < 745 || k > 755 || math.Abs(float64(out[k])+47) > 6 || out[100] != -122 {
		t.Fatalf("Mitte: Spitze bei %d mit %.1f dBm, Grund %.1f dBm", k, out[k], out[100])
	}
	s.Spectrum(14.1e6, 200e3, out) // wider than the scope
	if k := peak(out); k < 622 || k > 628 || out[k] != -47 || out[240] != -200 || out[760] != -200 {
		t.Fatalf("breit: Spitze bei %d mit %.1f dBm, Rand %.1f %.1f", k, out[k], out[240], out[760])
	}
	if s.want() != 100000 {
		t.Fatalf("Spanne: %d", s.want())
	}
	// Fixed mode has edges and is not ours to widen.
	for _, d := range scopeLine(false, 7000000, 7200000, pts) {
		s.frame(d)
	}
	s.Spectrum(7.1e6, 200e3, out)
	if k := peak(out); k < 745 || k > 755 || s.want() != 0 {
		t.Fatalf("Fixed: Spitze bei %d, Spanne %d", k, s.want())
	}
	// A line with a part missing is dropped, the last good one stays.
	for i, d := range scopeLine(true, 21000000, 50000, pts) {
		if i != 4 {
			s.frame(d)
		}
	}
	if s.lo != 7e6 {
		t.Fatalf("unvollständige Zeile übernommen: %.0f", s.lo)
	}
	for _, d := range [][]byte{nil, {0}, {0, 1, 0x11}, {0, 0x99, 0x11, 1}, {1, 1, 1}} {
		s.frame(d)
	}
	// Out of range: no picture.
	d := scopeLine(true, 14100000, 50000, pts)[0]
	d[14] = 1
	s.frame(d)
	if s.Spectrum(7.1e6, 200e3, out); out[500] != -200 {
		t.Fatal("Bild trotz „out of range“")
	}
}

func TestMeterScale(t *testing.T) {
	s := &IcomRX{Trim: 1}
	for v, want := range map[int]float64{0: -126, 120: -72, 241: -12} {
		if s.meter(v); math.Abs(s.Level()-want) > .01 {
			t.Errorf("S-Meter %d: %.1f dBm statt %.1f", v, s.Level(), want)
		}
	}
}

// TestReceiveIcom runs the scope beside everything else on the bus.
func TestReceiveIcom(t *testing.T) {
	var rx *IcomRX
	b := startIcom(t, IcomModels[0], func(f *fakeIcom, r *Icom) {
		f.scope, f.span, f.sm = true, 25000, 120
		rx = r.Receive()
	})
	out := make([]float32, 1000)
	look := func() []float32 { rx.Spectrum(7.1e6, 200e3, out); return out }
	b.wait("Spektrum mit passender Spanne", func() bool {
		look()
		k := peak(out)
		return out[k] > -90 && k > 495 && k < 505 && out[5] > -130
	})
	b.wait("S-Meter und CW-Ton", func() bool { return rx.Level() == -73 && rx.Pitch() == 700 })
	for range 3 { // keying must work, and in time, while lines stream in
		at := time.Now()
		if !b.r.PTT(true) {
			t.Fatalf("PTT abgelehnt: %q", b.r.Hints())
		}
		b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
		on := time.Since(at)
		at = time.Now()
		b.r.PTT(false)
		b.radio("empfängt", func(f *fakeIcom) bool { return f.tx == 0 })
		if off := time.Since(at); on > time.Second || off > 500*time.Millisecond {
			t.Errorf("Tasten dauert %v, Loslassen %v", on, off)
		}
		b.wait("wieder bereit", func() bool { return !strings.HasPrefix(b.r.State(), "SENDET") })
	}
	b.r.Follow(7100000+5000, "USB")
	b.radio("folgt", func(f *fakeIcom) bool { return f.hz == 7105000 && f.mode == 1 })
	b.end()
	b.radio("Ausgabe wieder aus", func(f *fakeIcom) bool { return !f.stream && !f.scopeOn && f.tx == 0 })
}

// TestDrainScope: a late answer is forgotten although the scope never pauses.
func TestDrainScope(t *testing.T) {
	f := &fakeIcom{addr: 0x94, scopeOn: true, stream: true, span: 25000, hz: 7100000}
	b := &civBus{p: f, addr: 0x94, scope: func([]byte) {}}
	f.out = append(f.out, 0xFE, 0xFE, civMe, 0x94, 0xFB, 0xFD)
	at := time.Now()
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > 450*time.Millisecond {
		t.Errorf("drain wartet %v", d)
	}
	if err := b.set(0x99); err != errRefused { // not the FB from before
		t.Errorf("alte Antwort übernommen: %v", err)
	}
	if hz, err := b.ask(0x03); err != nil || len(hz) != 5 {
		t.Errorf("Frage danach: % X %v", hz, err)
	}
}

// TestScopeLostAnswer: the output runs although its confirmation got lost.
func TestScopeLostAnswer(t *testing.T) {
	b := startIcom(t, IcomModels[0], func(f *fakeIcom, r *Icom) {
		f.scope, f.span, f.deafScope = true, 25000, true
		r.Receive()
	})
	b.radio("Ausgabe läuft", func(f *fakeIcom) bool { return f.stream })
	time.Sleep(2 * time.Second) // until the program has given up waiting
	b.end()
	b.radio("Ausgabe wieder aus", func(f *fakeIcom) bool { return !f.stream && !f.scopeOn })
}

func TestScopeRefused(t *testing.T) {
	b := startIcom(t, IcomModels[0], func(_ *fakeIcom, r *Icom) { r.Receive() })
	b.wait("Hinweis", func() bool {
		return strings.Contains(strings.Join(b.r.Hints(), "\n"), "ic7300-rate = 115200")
	})
	if !b.r.Online() {
		t.Error("ohne Spektrum nicht mehr verbunden")
	}
	b.end()
	b.radio("Spektrum am Gerät wieder aus", func(f *fakeIcom) bool { return !f.scopeOn })
}

// Every model has a line of its own length, in as many parts as its manual says.
func TestScopeOfEveryModel(t *testing.T) {
	parts := map[string]int{"IC7300": 11, "IC7110": 11, "IC7610": 15, "IC7760": 15, "IC7851": 15}
	for _, m := range IcomModels {
		s, pts := (&Icom{Model: m}).Receive(), make([]byte, m.scope)
		l := scopeLine(true, 7100000, 50000, pts)
		for _, d := range l {
			s.frame(d)
		}
		if n := parts[m.Name]; n != 0 && (len(l) != n || len(s.line) != m.scope) || n == 0 && m.scope != 0 {
			t.Errorf("%s: %d parts, %d points", m.Name, len(l), len(s.line))
		}
	}
}
