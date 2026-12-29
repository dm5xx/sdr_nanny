package rig

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLAN is the network server of a radio; its CI-V side is a fakeIcom.
// It has an address of its own: on Windows a client may be given the same port number.
type fakeLAN struct {
	t    *testing.T
	f    *fakeIcom
	s    [3]*fakeStream
	drop func(b []byte) bool // called for everything, both ways, with mu held
	stop chan struct{}

	mu     sync.Mutex
	login  uint32 // status of the answer
	again  bool   // the first renewal hands out another token
	refuse bool   // does not grant the streams
	want   []byte // the request for the streams
	id     byte   // of the token
	kinds  []byte // requests seen
	civ    bool   // open
	tone   bool
	heard  []int16
}

type fakeStream struct {
	c        *net.UDPConn
	to       *net.UDPAddr
	peer, id uint32
	seq      uint16
	kept     map[uint16][]byte
	last     uint16
	held     map[uint16][]byte
	bye      int
	spoke    time.Time
	deaf     bool
}

func newFakeLAN(t *testing.T, f *fakeIcom) *fakeLAN {
	l := &fakeLAN{t: t, f: f, stop: make(chan struct{}), id: 1}
	for try := 0; l.s[2] == nil; try++ {
		if try > 200 {
			t.Fatal("no three ports in a row")
		}
		var c [3]*net.UDPConn
		at := 0
		for i := range c {
			var err error
			if c[i], err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2), Port: at}); err != nil {
				break
			}
			at = c[i].LocalAddr().(*net.UDPAddr).Port + 1
		}
		if c[2] == nil {
			for _, x := range c {
				if x != nil {
					x.Close()
				}
			}
			continue
		}
		for i := range c {
			l.s[i] = &fakeStream{c: c[i]}
		}
	}
	var wg sync.WaitGroup
	for i := range l.s {
		wg.Go(func() { l.serve(i) })
	}
	wg.Go(l.talk)
	t.Cleanup(func() { close(l.stop); wg.Wait() })
	return l
}

func (l *fakeLAN) addr() string { return l.s[0].c.LocalAddr().String() }

func (l *fakeLAN) with(g func()) { l.mu.Lock(); defer l.mu.Unlock(); g() }

func (l *fakeLAN) raw(s *fakeStream, b []byte) {
	s.spoke = time.Now()
	if s.to != nil && !s.deaf && (l.drop == nil || !l.drop(b)) {
		s.c.WriteToUDP(b, s.to)
	}
}

func (l *fakeLAN) pack(s *fakeStream, n, kind int, seq uint16) []byte {
	b := make([]byte, n)
	binary.LittleEndian.PutUint32(b, uint32(n))
	b[4] = byte(kind)
	binary.LittleEndian.PutUint16(b[6:], seq)
	binary.BigEndian.PutUint32(b[8:], s.id)
	binary.BigEndian.PutUint32(b[12:], s.peer)
	return b
}

func (l *fakeLAN) data(s *fakeStream, n int, fill func(b []byte)) {
	b := l.pack(s, n, 0, s.seq)
	fill(b)
	s.kept[s.seq] = b
	s.seq++
	l.raw(s, b)
}

func (l *fakeLAN) serve(i int) {
	s, b := l.s[i], make([]byte, 4096)
	defer s.c.Close()
	for {
		select {
		case <-l.stop:
			return
		default:
		}
		s.c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		n, from, err := s.c.ReadFromUDP(b)
		if err != nil || n < 16 {
			continue
		}
		l.with(func() {
			if l.drop == nil || !l.drop(b[:n]) {
				l.packet(i, s, bytes.Clone(b[:n]), from)
			}
		})
	}
}

func (l *fakeLAN) packet(i int, s *fakeStream, b []byte, from *net.UDPAddr) {
	if s.deaf {
		return
	}
	seq, peer := binary.LittleEndian.Uint16(b[6:]), binary.BigEndian.Uint32(b[8:])
	if b[4] == lanHello {
		if s.peer != peer {
			*s = fakeStream{c: s.c, peer: peer, id: s.id + 0x01020304, seq: 1, kept: map[uint16][]byte{}, held: map[uint16][]byte{}}
		}
		s.to = from
		l.raw(s, l.pack(s, 16, lanHere, 0))
		return
	}
	if peer != s.peer || binary.BigEndian.Uint32(b[12:]) != s.id {
		return
	}
	switch b[4] {
	case lanReady:
		l.raw(s, l.pack(s, 16, lanReady, 1))
	case lanPing:
		if b[16] == 0 {
			p := l.pack(s, 21, lanPing, seq)
			p[16] = 1
			copy(p[17:], b[17:])
			l.raw(s, p)
		}
	case lanBye:
		s.bye++
	case lanAgain:
		if k := s.kept[seq]; k != nil {
			l.raw(s, k)
		}
	case lanData:
		if int16(seq-s.last) <= 0 {
			return
		}
		s.held[seq] = b
		for ; s.held[s.last+1] != nil; s.last++ {
			if d := s.held[s.last+1]; len(d) > 16 {
				[]func([]byte){l.control, l.civIn, l.audio}[i](d)
			}
			delete(s.held, s.last+1)
		}
		if len(s.held) > 0 {
			l.raw(s, l.pack(s, 16, lanAgain, s.last+1))
		}
	}
}

func (l *fakeLAN) control(b []byte) {
	s, kind := l.s[0], b[0x15]
	l.kinds = append(l.kinds, kind)
	answer := func(n int, status uint32) {
		l.data(s, n, func(r []byte) {
			r[0x14], r[0x15] = 2, kind
			copy(r[0x16:0x18], b[0x16:])
			r[0x1A] = l.id
			binary.BigEndian.PutUint32(r[0x30:], status)
		})
	}
	if kind != lanLogin && b[0x1A] != l.id {
		return
	}
	switch kind {
	case lanLogin:
		if !bytes.Equal(b[0x40:0x50], lanCode("hans")) || !bytes.Equal(b[0x50:0x60], lanCode("geheim")) {
			l.login = 0xFFFFFFFE
		}
		answer(0x60, l.login)
	case lanFirstID:
		l.data(s, 0xA8, func(r []byte) {
			copy(r[0x42:], "the radio's name")
			copy(r[0x52:], "IC-7851")
			r[0x94] = l.f.addr
		})
	case lanRenew:
		if l.again {
			l.again = false
			l.id = 7
			answer(0x40, 1)
			return
		}
		answer(0x40, 0)
	case lanStreams:
		if l.want = b; l.refuse || string(b[0x20:0x30]) != "the radio's name" {
			return
		}
		l.data(s, 0x90, func(r []byte) { r[0x1A], r[0x60] = l.id, 1 })
	}
}

func (l *fakeLAN) civIn(b []byte) {
	switch {
	case b[16] == 0xC0:
		l.civ = b[21] == 5
	case b[16] == 0xC1 && l.civ:
		l.f.Write(b[21:])
	}
}

func (l *fakeLAN) audio(b []byte) {
	for i := 24; i+1 < len(b); i += 2 {
		l.heard = append(l.heard, int16(binary.LittleEndian.Uint16(b[i:])))
	}
}

// talk sends what the radio says, and its audio: 1 kHz on the left, silence on the right.
func (l *fakeLAN) talk() {
	n := 0
	for began := time.Now(); ; time.Sleep(2 * time.Millisecond) {
		select {
		case <-l.stop:
			return
		default:
		}
		var out []byte
		l.f.with(func() { out, l.f.out = l.f.out, nil })
		l.with(func() {
			for _, s := range l.s[:2] { // "still here", so that the loss of the last packet shows
				if s.to != nil && time.Since(s.spoke) > 100*time.Millisecond {
					l.data(s, 16, func([]byte) {})
				}
			}
			if s := l.s[1]; len(out) > 0 && s.to != nil {
				l.data(s, 21+len(out), func(r []byte) {
					r[16] = 0xC1
					binary.LittleEndian.PutUint16(r[17:], uint16(len(out)))
					copy(r[21:], out)
				})
			}
			s := l.s[2]
			for ; l.tone && time.Since(began) > time.Duration(n)*5*time.Millisecond; n++ {
				if s.to == nil || l.want == nil {
					continue
				}
				ch := 1
				if l.want[0x72] == 16 {
					ch = 2
				}
				l.data(s, 24+480*ch, func(r []byte) {
					binary.BigEndian.PutUint16(r[22:], uint16(480*ch))
					for k := range 240 {
						v := int16(10000 * math.Sin(2*math.Pi*float64(n*240+k)/48))
						binary.LittleEndian.PutUint16(r[24+2*ch*k:], uint16(v))
					}
				})
			}
		})
	}
}

// startLAN runs an Icom against the fake network server.
func startLAN(t *testing.T, m IcomModel, prep func(*fakeLAN, *Icom)) (*bench, *fakeLAN) {
	var l *fakeLAN
	b := startIcom(t, m, func(f *fakeIcom, r *Icom) {
		f.scope = true
		f.menu = map[int]byte{m.lan.modOff: m.lan.mod, m.lan.modData: m.lan.mod, m.lan.timeOut: 1}
		if m.lan.rxRate != 0 {
			f.menu[m.lan.rxRate], f.menu[m.lan.txRate], f.menu[m.lan.txOn] = 4, 4, 1
		}
		l = newFakeLAN(t, f)
		r.LAN, r.open, r.CW, r.WantUSB = &IcomLAN{Addr: l.addr(), User: "hans", Password: "geheim", TX: true}, nil, "", false
		if prep != nil {
			l.with(func() { prep(l, r) })
		}
	})
	return b, l
}

func lanModels() (l []IcomModel) {
	for _, m := range IcomModels {
		if m.HasLAN() {
			l = append(l, m)
		}
	}
	return
}

func (b *bench) session(l *fakeLAN) {
	b.Helper()
	b.r.Follow(14074000, "DIGU")
	b.radio("folgt", func(f *fakeIcom) bool { return f.hz == 14074000 && f.mode == 1 && f.data == 1 })
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	x := make([]float32, 480)
	for i := range x {
		x[i] = .5
	}
	for range 30 {
		b.r.LAN.Write(x)
		time.Sleep(10 * time.Millisecond)
	}
	b.r.PTT(false)
	b.radio("Empfang", func(f *fakeIcom) bool { return f.tx == 0 })
	b.wait("gemeldet", b.keyedOff)
}

func TestLAN(t *testing.T) {
	if len(lanModels()) != 2 {
		t.Fatal(len(lanModels()))
	}
	for _, m := range lanModels() {
		t.Run(m.Name, func(t *testing.T) {
			var mu sync.Mutex
			var got []float32
			b, l := startLAN(t, m, func(l *fakeLAN, r *Icom) {
				l.tone, l.again = true, true
				r.Receive()
				stop := make(chan struct{})
				t.Cleanup(func() { close(stop) })
				go r.LAN.Record(func(x []float32) { mu.Lock(); got = append(got, x...); mu.Unlock() }, stop)
			})
			b.session(l)
			if h := b.r.Hints(); len(h) != 0 {
				t.Error(h)
			}
			l.with(func() {
				loud := 0
				for _, v := range l.heard {
					if v == 16383 {
						loud++
					}
				}
				if loud != 30*480 {
					t.Errorf("Sende-Audio: %d von %d Werten", loud, 30*480)
				}
				if r := l.want; binary.BigEndian.Uint32(r[0x74:]) != 48000 || r[0x73] != 4 || (r[0x72] == 16) != m.lan.stereo {
					t.Errorf("% X", r)
				}
			})
			mu.Lock()
			top, zero := float32(0), 0
			for i, v := range got {
				top = max(top, v)
				if i > 0 && got[i-1] < 0 && v >= 0 {
					zero++
				}
			}
			if hz := float64(zero) / float64(len(got)) * 48000; math.Abs(hz-1000) > 20 || math.Abs(float64(top)-10000./32768) > .01 {
				t.Errorf("Ton: %.0f Hz, Spitze %.2f", hz, top)
			}
			mu.Unlock()
			b.end()
			l.with(func() {
				if k := l.kinds; len(k) < 3 || k[len(k)-2] != lanRelease || k[len(k)-1] != lanLogout || l.civ || l.s[0].bye == 0 || l.s[1].bye == 0 || l.s[2].bye == 0 {
					t.Error("nicht abgemeldet", k, l.civ)
				}
			})
		})
	}
}

// One packet in twenty is lost, in both directions.
func TestLANLoss(t *testing.T) {
	dice := rand.New(rand.NewPCG(1, 2))
	b, l := startLAN(t, lanModels()[0], func(l *fakeLAN, _ *Icom) { l.drop = func([]byte) bool { return dice.IntN(20) == 0 } })
	b.session(l)
	b.session(l)
}

func TestLANRefused(t *testing.T) {
	for name, c := range map[string]struct {
		prep func(*fakeLAN, *IcomLAN)
		want string
	}{
		"Kennwort":  {func(_ *fakeLAN, l *IcomLAN) { l.Password = "falsch" }, "Kennwort"},
		"belegt":    {func(f *fakeLAN, _ *IcomLAN) { f.login = 0xFFFFFFFD }, "anderen Programm"},
		"Rate":      {func(f *fakeLAN, _ *IcomLAN) { f.refuse = true }, "48 kHz"},
		"kein CI-V": {func(f *fakeLAN, _ *IcomLAN) { f.s[1].deaf = true }, "CI-V"},
		"niemand":   {func(f *fakeLAN, _ *IcomLAN) { f.s[0].deaf = true }, "Network Control"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeLAN(t, &fakeIcom{addr: 0x8E})
			l := &IcomLAN{Addr: f.addr(), User: "hans", Password: "geheim"}
			f.with(func() { c.prep(f, l) })
			if p, err := l.open(nil, 6*time.Second); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Error(p, err)
			}
		})
	}
}

// The login is gone while we transmit, and the radio takes no new one: it hears "receive" all the same.
func TestLANLostForGood(t *testing.T) {
	b, l := startLAN(t, lanModels()[0], nil)
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	l.with(func() {
		l.login = 0xFFFFFFFD
		l.data(l.s[0], 0x50, func(r []byte) { r[0x40] = 1 })
	})
	b.radio("Empfang", func(f *fakeIcom) bool { return f.tx == 0 })
	b.wait("gemeldet", b.keyedOff)
}

// Only the audio dies.
func TestLANSilent(t *testing.T) {
	b, l := startLAN(t, lanModels()[0], nil)
	l.with(func() { l.s[2].deaf = true })
	for end := time.Now().Add(7 * time.Second); b.r.Online(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("der tote Ton fällt nicht auf")
		}
	}
	if s := b.r.LAN.State(); !strings.Contains(s, "getrennt") {
		t.Error(s)
	}
	l.with(func() { l.s[2].deaf = false })
	b.wait("wieder da", b.r.Online)
}

// The end of the program does not wait for a radio that is off.
func TestLANStop(t *testing.T) {
	f := newFakeLAN(t, &fakeIcom{addr: 0x8E})
	f.with(func() { f.s[0].deaf = true })
	r := &Icom{Model: lanModels()[0], LAN: &IcomLAN{Addr: f.addr(), User: "hans", Password: "geheim"}}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { r.Run(stop); close(done) }()
	time.Sleep(300 * time.Millisecond)
	close(stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("wartet noch auf das Gerät")
		<-done
	}
}

// Audio that is a little late leaves no hole, and the last piece is sent after all.
func TestLANLateAudio(t *testing.T) {
	l := &IcomLAN{}
	x := make([]float32, lanFrame/2)
	for i := range x {
		x[i] = 1
	}
	for range 5 {
		l.Write(x)
	}
	for i := range 2 {
		if b := l.frame(); len(b) != 2*lanFrame {
			t.Fatal(i, len(b))
		}
	}
	if b := l.frame(); b != nil {
		t.Error("halbes Stück mit Stille aufgefüllt")
	}
	l.Write(x)
	if b := l.frame(); len(b) != 2*lanFrame || b[2*lanFrame-1] != 0x7F {
		t.Error("Loch")
	}
	l.Write(x)
	time.Sleep(80 * time.Millisecond)
	if b := l.frame(); len(b) != 2*lanFrame || b[1] != 0x7F || b[2*lanFrame-1] != 0 {
		t.Error("Rest fehlt")
	}
}

// The radio ends the session while we transmit: reported at once, and unkeyed as soon as it is back.
func TestLANLost(t *testing.T) {
	b, l := startLAN(t, lanModels()[0], nil)
	b.r.PTT(true)
	b.radio("sendet", func(f *fakeIcom) bool { return f.tx == 1 })
	l.with(func() { l.data(l.s[0], 0x50, func(r []byte) { r[0x40] = 1 }) })
	b.wait("gemeldet", b.keyedOff)
	b.wait("wieder da", b.r.Online)
	b.radio("Empfang", func(f *fakeIcom) bool { return f.tx == 0 })
}

func TestLANHints(t *testing.T) {
	for _, m := range lanModels() {
		t.Run(m.Name, func(t *testing.T) {
			b, _ := startLAN(t, m, func(l *fakeLAN, r *Icom) {
				r.Receive()
				for n := range l.f.menu {
					l.f.menu[n] = 0
				}
				if m.lan.af != 0 {
					l.f.menu[m.lan.af] = 1
				}
			})
			h := strings.Join(b.r.Hints(), "|")
			want := []string{"DATA OFF", "DATA1", "Time-Out"}
			if m.lan.rxRate != 0 {
				want = append(want, "Empfangston im Netzwerk", "Sende-Audio aus dem", "kein Sende-Audio an")
			} else {
				want = append(want, "AF/IF zum LAN")
			}
			for _, w := range want {
				if !strings.Contains(h, w) {
					t.Errorf("%s fehlt in %s", w, h)
				}
			}
		})
	}
}

func TestLANCode(t *testing.T) {
	if d := lanCode("ab~~"); !bytes.Equal(d, append([]byte{0x38, 0x2E, 0x5D, 0x4C}, make([]byte, 12)...)) {
		t.Errorf("% X", d)
	}
}

// pair is a stream and the socket it talks to.
func pair(t *testing.T) (*lanStream, func() []byte) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	s, err := dialLAN("", "127.0.0.1", c.LocalAddr().(*net.UDPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); s.c.Close() })
	return s, func() []byte {
		b := make([]byte, 100)
		c.SetReadDeadline(time.Now().Add(time.Second))
		n, _, _ := c.ReadFromUDP(b)
		return b[:n]
	}
}

// A lost "transmit" that has been followed by "receive" must not reach the radio any more.
func TestLANKeyAgain(t *testing.T) {
	s, got := pair(t)
	s.send([]byte("on"), true) // number 1
	s.send([]byte("dial"), false)
	got()
	got()
	s.again(1)
	if b := got(); string(b[16:]) != "on" {
		t.Errorf("% X", b)
	}
	s.send([]byte("off"), true)
	got()
	for seq, want := range map[uint16]string{1: "", 2: "dial", 3: "off", 9: ""} {
		s.again(seq)
		if b := got(); len(b) < 16 || string(b[16:]) != want || b[6] != byte(seq) {
			t.Errorf("%d: % X", seq, b)
		}
	}
}

func TestLANOrder(t *testing.T) {
	s, _ := pair(t)
	got := ""
	s.take = func(b []byte) { got += string(b[16:]) }
	now := time.Now()
	put := func(seq uint16, x string, at time.Duration) {
		s.order(seq, append(make([]byte, 16), x...), now.Add(at))
	}
	put(65534, "a", 0)
	put(0, "c", 0) // one is missing, the numbers wrap
	put(65534, "a", 0)
	put(65535, "b", 0)
	put(3, "f", 0) // 1 and 2 never come
	put(4, "g", 0)
	if got != "abc" {
		t.Error(got)
	}
	s.expire(now.Add(300 * time.Millisecond))
	if got != "abcfg" || s.last != 4 {
		t.Error(got, s.last)
	}
	put(5, "", 0) // "still here"
	put(6, "h", 0)
	s.last = 20000
	for q := range uint16(5) { // the radio began to count anew
		put(q, "x", 0)
	}
	if got != "abcfghxxx" {
		t.Error(got)
	}
}

// Over the network a scope line comes in one piece.
func TestScopeOnePiece(t *testing.T) {
	m := lanModels()[0]
	s, pts := (&Icom{Model: m}).Receive(), make([]byte, m.scope)
	pts[m.scope/2] = 150
	d := append([]byte{0, 1, 1, 0}, civFreq(7100000)...)
	s.frame(append(append(append(d, civFreq(50000)...), 0), pts...))
	out := make([]float32, 100)
	s.Spectrum(7100000, 100000, out)
	if at := peak(out); at < 49 || at > 50 || len(s.line) != m.scope {
		t.Error(at, len(s.line))
	}
}
