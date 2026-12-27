package flex

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// iqRadio is a FlexRadio with DAX IQ: a channel feeds one panadapter, a panadapter has one channel. What it receives is one
// carrier on 7.074 MHz.
type iqRadio struct {
	ln   net.Listener
	udp  *net.UDPConn
	stop chan struct{}

	mu      sync.Mutex
	in      []string
	conns   map[string]net.Conn // by handle
	ports   map[string]int
	pans    map[string]*iqPan
	streams map[uint32]*iqStream
	next    int
	refuse  string          // commands with this fail
	mute    bool            // no packets
	hold    bool            // they come later, all at once
	skip    int             // packets to lose
	slow    bool            // cannot do 192 kHz
	big     bool            // big endian
	radio   map[string]bool // who has subscribed to it, and so to the interlock
}

type iqStream struct {
	handle   string
	ch, rate int
	seq      int
	n        int
}

func newIQRadio(t *testing.T) *iqRadio {
	f := &iqRadio{stop: make(chan struct{}), conns: map[string]net.Conn{}, ports: map[string]int{}, pans: map[string]*iqPan{}, streams: map[uint32]*iqStream{}, radio: map[string]bool{}}
	var err error
	if f.ln, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	f.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	t.Cleanup(func() { close(f.stop); f.ln.Close(); f.udp.Close() })
	go func() {
		for {
			c, err := f.ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	go f.play()
	return f
}

func (f *iqRadio) all(s string, a ...any) { // with f.mu
	for h, c := range f.conns {
		if strings.HasPrefix(s, "interlock") && !f.radio[h] {
			continue
		}
		fmt.Fprintf(c, "S0|"+s+"\n", a...)
	}
}

func (f *iqRadio) serve(c net.Conn) {
	f.mu.Lock()
	f.next++
	h := fmt.Sprintf("%08X", 0x5A000000+f.next)
	fmt.Fprintf(c, "V1.4.0.0\nH%s\n", h)
	f.conns[h] = c
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.conns, h)
		for id, s := range f.streams {
			if s.handle == h {
				delete(f.streams, id)
			}
		}
		f.mu.Unlock()
		c.Close()
	}()
	b := bufio.NewScanner(c)
	for b.Scan() {
		seq, cmd, _ := strings.Cut(strings.TrimLeft(b.Text(), "CD"), "|")
		f.mu.Lock()
		f.in = append(f.in, cmd)
		if f.refuse != "" && strings.Contains(cmd, f.refuse) {
			fmt.Fprintf(c, "R%s|50000015|\n", seq)
			f.mu.Unlock()
			continue
		}
		answer := ""
		var n, v int
		var pan string
		var id uint32
		switch {
		case cmd == "info":
			answer = `model="FLEX-6600",chassis_serial="1",name="Flex",callsign="N0CALL",num_slice=4,software_ver=4.3.19.1`
		case cmd == "version":
			answer = "SmartSDR-MB=4.3.19.1"
		case scan(cmd, "client udpport %d", &n):
			f.ports[h] = n
		case cmd == "sub radio all":
			f.radio[h] = true
		case cmd == "sub client all":
			for k := range f.conns {
				fmt.Fprintf(c, "S0|client 0x%s connected client_id=ID-%s program=X\n", k, k)
			}
		case cmd == "sub pan all":
			for k, p := range f.pans {
				fmt.Fprintf(c, "S0|display pan %s client_handle=0x%s center=%.6f daxiq_channel=%d\n", k, p.handle, p.center/1e6, p.channel)
			}
		case scan(cmd, "display pan set %s daxiq_channel=%d", &pan, &n) && f.pans[pan] == nil:
			fmt.Fprintf(c, "R%s|50001000|\n", seq)
			f.mu.Unlock()
			continue
		case scan(cmd, "display pan set %s daxiq_channel=%d", &pan, &n):
			for k, p := range f.pans {
				if k != pan && n != 0 && p.channel == n {
					p.channel = 0
					f.all("display pan %s daxiq_channel=0", k)
				}
			}
			f.pans[pan].channel = n
			f.all("display pan %s daxiq_channel=%d", pan, n)
		case scan(cmd, "stream create type=dax_iq daxiq_channel=%d", &n):
			f.next++
			id = 0x20000000 + uint32(f.next)
			f.streams[id] = &iqStream{handle: h, ch: n, rate: 48000}
			f.all("stream 0x%08X type=dax_iq daxiq_channel=%d daxiq_rate=48000 client_handle=0x%s payload_endian=%s", id, n, h, map[bool]string{false: "little", true: "big"}[f.big])
			answer = fmt.Sprintf("%08X", id)
		case scan(cmd, "stream set 0x%X daxiq_rate=%d", &id, &v):
			if f.slow && v > 96000 {
				fmt.Fprintf(c, "R%s|50000016|\n", seq)
				f.mu.Unlock()
				continue
			}
			f.streams[id].rate = v
		case scan(cmd, "stream remove 0x%X", &id):
			delete(f.streams, id)
			f.all("stream 0x%08X removed", id)
		}
		fmt.Fprintf(c, "R%s|0|%s\n", seq, answer)
		f.mu.Unlock()
	}
}

func scan(s, f string, a ...any) bool {
	n, err := fmt.Sscanf(s, f, a...)
	return err == nil && n == len(a)
}

// play sends every stream in real time.
func (f *iqRadio) play() {
	start := time.Now()
	t := time.NewTicker(2 * time.Millisecond)
	defer t.Stop()
	var made float64
	for {
		select {
		case <-f.stop:
			return
		case <-t.C:
		}
		d := time.Since(start).Seconds()
		f.mu.Lock()
		for id, s := range f.streams {
			s.n += int(d*float64(s.rate)) - int(made*float64(s.rate))
			for ; s.n >= 512 && !f.hold; s.n -= 512 {
				s.seq++
				if f.mute || f.skip > 0 {
					f.skip = max(f.skip-1, 0)
					continue
				}
				centre := 0.0
				for _, p := range f.pans {
					if p.channel == s.ch {
						centre = p.center
					}
				}
				if p := f.ports[s.handle]; p != 0 {
					b := iqTone(id, s, 7.074e6-centre)
					for i := vitaHeader; f.big && i+4 <= len(b); i += 4 {
						binary.BigEndian.PutUint32(b[i:], binary.LittleEndian.Uint32(b[i:]))
					}
					f.udp.WriteToUDP(b, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p})
				}
			}
		}
		f.mu.Unlock()
		made = d
	}
}

func iqTone(id uint32, s *iqStream, hz float64) []byte {
	class := uint32(0x534C02E3)
	for r := 24000; r < s.rate; r *= 2 {
		class++
	}
	b := make([]byte, 0, 4128)
	for _, v := range []uint32{0x1C500000 | uint32(s.seq&15)<<16 | 4128/4, id, 0x1C2D, class, 0, 0, 0} {
		b = binary.BigEndian.AppendUint32(b, v)
	}
	for i := range 512 {
		ph := 0.0
		if math.Abs(hz) < float64(s.rate)/2 {
			ph = 2 * math.Pi * math.Mod(hz*float64(s.seq*512+i)/float64(s.rate), 1)
		}
		si, co := math.Sincos(ph)
		if math.Abs(hz) >= float64(s.rate)/2 {
			si, co = 0, 0
		}
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(327.68*co+rand.Float64()))) // -40 dBFS
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(327.68*si+rand.Float64())))
	}
	return append(b, 0, 0, 0, 0)
}

func (f *iqRadio) do(g func()) { f.mu.Lock(); defer f.mu.Unlock(); g() }
func (f *iqRadio) said(p string) (n int) {
	f.do(func() {
		for _, l := range f.in {
			if strings.Contains(l, p) {
				n++
			}
		}
	})
	return
}

type bridgeRig struct {
	f *iqRadio
	r *Relay
	b *Bridge
}

func newBridge(t *testing.T) *bridgeRig {
	x := &bridgeRig{f: newIQRadio(t)}
	s := New(Config{Name: "T", IP: "127.0.0.1", ListenAlong: true})
	s.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	x.b = &Bridge{Name: "Flex <b>", Users: 2}
	x.r = &Relay{Radio: x.f.ln.Addr().String()}
	s.AddRelay(x.r)
	s.AddBridge(x.b)
	close(x.r.open)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); x.r.Run(stop) }()
	go func() { defer wg.Done(); x.b.Run(stop) }()
	t.Cleanup(func() {
		close(stop)
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("endet nicht")
		}
		close(s.stop)
		s.udp.Close()
		for _, k := range []string{"xmit", "tune 1", "ptt", "cw", "cwx", "transmit", "slice", "atu"} { // whatever happened
			x.f.do(func() {
				for _, l := range x.f.in {
					if strings.Contains(l, k) && !strings.HasPrefix(l, "sub ") {
						t.Errorf("schickt dem Radio %q", l)
					}
				}
			})
		}
	})
	until(t, "das Radio", x.r.online)
	until(t, "der Port", func() bool { return x.b.info().Port != 0 })
	return x
}

// aether is an AetherSDR with panadapters, connected through the relay.
func (x *bridgeRig) aether(t *testing.T, centers ...float64) (net.Conn, string) {
	t.Helper()
	c, err := net.Dial("tcp4", x.r.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	b := bufio.NewReader(c)
	b.ReadString('\n')
	h, _ := b.ReadString('\n')
	h = strings.TrimSpace(h[1:])
	go io.Copy(io.Discard, b)
	x.f.do(func() {
		for _, hz := range centers {
			x.f.pans[fmt.Sprintf("0x4000%04d", len(x.f.pans))] = &iqPan{handle: h, center: hz}
		}
	})
	fmt.Fprint(c, "C1|client udpport 9\nC2|client gui\n")
	until(t, "AetherSDR", func() bool { _, k := x.r.client(""); return k != "" })
	return c, h
}

// ear is a client of the port, the one this program uses for OpenWebRX servers.
type ear struct {
	*owrxSess
	g   *OWRX
	mu  sync.Mutex
	pcm []int16
}

func (x *bridgeRig) listen(t *testing.T) *ear {
	t.Helper()
	e := &ear{g: &OWRX{URL: fmt.Sprintf("http://127.0.0.1:%d", x.b.info().Port)}}
	var err error
	if e.owrxSess, err = e.g.get("x"); err != nil {
		t.Fatal(err)
	}
	e.owrxSess.mu.Lock()
	e.owrxSess.audio = func(a []int16) { e.mu.Lock(); e.pcm = append(e.pcm, a...); e.mu.Unlock() }
	e.owrxSess.mu.Unlock()
	t.Cleanup(func() { e.c.c.Close() })
	return e
}

// tone is the frequency heard over the last quarter of a second, by its zero crossings, and the loudness.
func (e *ear) tone() (hz, level float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	const n = kiwiRate / 4
	if len(e.pcm) < 2*n {
		return
	}
	a := e.pcm[len(e.pcm)-n:]
	for i, v := range a {
		if i > 0 && a[i-1] < 0 && v >= 0 {
			hz += 4
		}
		level += float64(v) * float64(v)
	}
	return hz, math.Sqrt(level / n)
}

func (e *ear) hears(want float64) func() bool {
	return func() bool { hz, l := e.tone(); return l > 2000 && math.Abs(hz-want) <= 12 }
}
func (e *ear) at() float64 { e.owrxSess.mu.Lock(); defer e.owrxSess.mu.Unlock(); return e.center }

func TestBridge(t *testing.T) {
	x := newBridge(t)
	c, h := x.aether(t, 7.1e6)
	if n := x.f.said("stream create"); n != 0 {
		t.Error("holt Daten, obwohl niemand zuhört")
	}
	e := x.listen(t)
	center, rate, ok := e.band()
	if !ok || center != 7.1e6 || rate != 192e3 {
		t.Fatalf("%.0f %.0f %v", center, rate, ok)
	}
	e.tune(7.073e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	until(t, "1000 Hz", e.hears(1000))
	if s := math.Float64frombits(e.smeter.Load()); math.Abs(s+40) > 1 {
		t.Errorf("S-Meter %.1f statt -40", s)
	}
	e.owrxSess.mu.Lock()
	f := e.fft
	e.owrxSess.mu.Unlock()
	best := 0
	for i := range f {
		if f[i] > f[best] {
			best = i
		}
	}
	if want := int(math.Round((7.074e6 - 7.1e6 + 96e3) / 192e3 * iqFFT)); len(f) != iqFFT || max(best-want, want-best) > 1 || math.Abs(float64(f[best])+40) > 12 { // the codec overshoots at narrow peaks
		t.Errorf("Spektrum: %d Werte, Träger bei %d mit %.1f dB", len(f), best, f[best])
	}
	e.tune(7.0755e6, map[string]any{"mod": "lsb", "low_cut": -3000, "high_cut": -300})
	until(t, "1500 Hz", e.hears(1500))

	// The panadapter moves, and everybody with it.
	x.f.do(func() { x.f.pans["0x40000000"].center = 7.05e6; x.f.all("display pan 0x40000000 center=7.050000") })
	until(t, "die neue Mitte", func() bool { return e.at() == 7.05e6 })
	until(t, "1500 Hz wie vorher", e.hears(1500)) // this client keeps its frequency by tuning again

	// A second listener with a frequency of his own, and no place for a third.
	e2 := x.listen(t)
	e2.band()
	e2.tune(7.0719e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	until(t, "2100 Hz", e2.hears(2100))
	if !e.hears(1500)() {
		t.Error("der erste hört den zweiten")
	}
	k, err := wsDial(e.g.wsURL())
	if err != nil {
		t.Fatal(err)
	}
	k.write(1, []byte("SERVER DE CLIENT client=x type=receiver"))
	k.read(time.Second)
	if m, _ := k.read(time.Second); !strings.Contains(string(m), `"backoff"`) {
		t.Errorf("%s", m)
	}

	// Packets get lost: the sound goes on, and in time.
	x.f.do(func() { x.f.skip = 3 })
	time.Sleep(300 * time.Millisecond)
	until(t, "2100 Hz nach der Lücke", e2.hears(2100))

	// The radio transmits: silence, but no error.
	x.f.do(func() { x.f.all("interlock state=TRANSMITTING"); x.f.mute = true })
	time.Sleep(iqSilence + iqPatience + 500*time.Millisecond)
	if i := x.b.info(); !i.Online || i.Listeners != 2 {
		t.Errorf("beim Senden: %+v", i)
	}
	x.f.do(func() { x.f.mute = false })
	time.Sleep(700 * time.Millisecond)
	if _, l := e2.tone(); l > 1 {
		t.Errorf("hört beim Senden mit: %.0f", l)
	}
	x.f.do(func() { x.f.all("interlock state=READY") })
	until(t, "2100 Hz nach dem Senden", e2.hears(2100))

	// AetherSDR opens another panadapter with the selected slice.
	x.f.do(func() {
		x.f.pans["0x40000009"] = &iqPan{handle: h, center: 7.12e6}
		x.f.all("display pan 0x40000009 client_handle=0x%s center=7.120000 daxiq_channel=0", h)
		x.f.all("slice 1 in_use=1 client_handle=0x%s pan=0x40000009 active=1 RF_frequency=7.120000 mode=USB", h)
	})
	until(t, "das andere Panadapter", func() bool { return e.at() == 7.12e6 })
	x.f.do(func() {
		if a, b := x.f.pans["0x40000000"].channel, x.f.pans["0x40000009"].channel; a != 0 || b != 4 {
			t.Errorf("Kanäle %d %d", a, b)
		}
	})
	if n := x.f.said("stream create"); n != 1 {
		t.Errorf("%d Ströme", n)
	}

	// Everybody leaves: the channel is given back.
	e.c.c.Close()
	e2.c.c.Close()
	until(t, "das Aufräumen", func() (ok bool) {
		x.f.do(func() { ok = len(x.f.streams) == 0 && x.f.pans["0x40000009"].channel == 0 })
		return
	})
	c.Close()
	until(t, "das Ende", func() bool { return x.b.info().State == noAether })
}

// TestBridgeWithoutAether: the port says why there is nothing, and goes on by itself.
func TestBridgeWithoutAether(t *testing.T) {
	x := newBridge(t)
	k, err := wsDial(fmt.Sprintf("http://127.0.0.1:%d/ws/", x.b.info().Port))
	if err != nil {
		t.Fatal(err)
	}
	defer k.c.Close()
	k.write(1, []byte("SERVER DE CLIENT client=x type=receiver"))
	wait := func(p string) string {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
			m, err := k.read(10 * time.Second)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			if k.text && strings.Contains(string(m), p) {
				return string(m)
			}
		}
		t.Fatal(p)
		return ""
	}
	if m := wait(`"features"`); !strings.Contains(m, "true") { // sent before the error, but any order will do here
		t.Error(m)
	}
	c, h := x.aether(t, 14.1e6)
	x.f.do(func() {
		x.f.all("slice 0 in_use=1 client_handle=0x%s pan=0x40000000 active=1 RF_frequency=14.035000 mode=CW", h)
	})
	var j struct {
		Value map[string]any
	}
	json.Unmarshal([]byte(wait("start_mod")), &j)
	if j.Value["center_freq"] != 14.1e6 || j.Value["samp_rate"] != 192e3 {
		t.Errorf("%v", j.Value)
	}
	c.Close()
	x.f.do(func() { clear(x.f.pans) })
	wait(noAether)
}

// TestBridgeTakesNothingAway: channels in use stay with whom they belong to.
func TestBridgeTakesNothingAway(t *testing.T) {
	x := newBridge(t)
	_, h := x.aether(t, 7.1e6)
	x.f.do(func() {
		x.f.pans["0x40000007"] = &iqPan{handle: "77777777", center: 21e6, channel: 4} // another station
		x.f.pans["0x40000000"].channel = 2                                            // set in AetherSDR
	})
	e := x.listen(t)
	if c, r, ok := e.band(); !ok || c != 7.1e6 || r != 48000 { // the rate is AetherSDR's business, too
		t.Fatalf("%.0f %.0f %v", c, r, ok)
	}
	if x.f.said("daxiq_channel=2") != 1 || x.f.said("display pan set") != 0 || x.f.said("daxiq_rate") != 0 {
		t.Errorf("%q", x.f.in)
	}
	// AetherSDR does not need it any more: now one of our own, but not the other station's.
	x.f.do(func() { x.f.pans["0x40000000"].channel = 0; x.f.all("display pan 0x40000000 daxiq_channel=0") })
	until(t, "192 kHz", func() bool { e.owrxSess.mu.Lock(); defer e.owrxSess.mu.Unlock(); return e.rate == 192e3 })
	x.f.do(func() {
		if a, b := x.f.pans["0x40000000"].channel, x.f.pans["0x40000007"].channel; a != 3 || b != 4 {
			t.Errorf("Kanäle %d %d", a, b)
		}
		// Somebody takes our channel for himself: we take another one, not that one back.
		x.f.pans["0x40000007"].channel, x.f.pans["0x40000000"].channel = 3, 0
		x.f.all("display pan 0x40000000 daxiq_channel=0")
		x.f.all("display pan 0x40000007 client_handle=0x77777777 daxiq_channel=3")
	})
	until(t, "ein freier Kanal", func() (ok bool) {
		x.f.do(func() { ok = x.f.pans["0x40000000"].channel == 4 && x.f.pans["0x40000007"].channel == 3 })
		return
	})
	_ = h
}

func TestBridgeRefused(t *testing.T) {
	x := newBridge(t)
	_, h := x.aether(t, 7.1e6)
	x.f.do(func() { x.f.refuse = "display pan set"; x.f.slow, x.f.big = true, true })
	e := x.listen(t)
	until(t, "die Absage", func() bool { return strings.Contains(x.b.info().State, "gibt die Daten des Panadapters nicht her") })
	if x.f.said("client bind client_id=ID-"+h) != 1 {
		t.Errorf("%q", x.f.in)
	}
	x.f.do(func() { x.f.refuse = "" })
	until(t, "den Betrieb", func() bool { return x.b.info().Online })
	if _, r, _ := e.band(); r != 96000 {
		t.Errorf("Rate %.0f", r)
	}
	e.tune(7.073e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	until(t, "1000 Hz, big endian", e.hears(1000))

	// The stream falls silent without a word: another one is made.
	made := x.f.said("stream create")
	x.f.do(func() { clear(x.f.streams) })
	until(t, "ein neuer Strom", func() bool { return x.f.said("stream create") > made })
	until(t, "1000 Hz danach", e.hears(1000))
	x.f.do(func() { // the radio goes away
		for _, c := range x.f.conns {
			c.Close()
		}
	})
	until(t, "das Ende", func() bool { return !x.b.info().Online })
}

// TestBridgeSwitches: from one panadapter to the other and back at once is no error; a stream the radio has ended is made again.
func TestBridgeSwitches(t *testing.T) {
	x := newBridge(t)
	// Another program that came through the relay first is not AetherSDR.
	k, err := net.Dial("tcp4", x.r.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	go io.Copy(io.Discard, k)
	fmt.Fprint(k, "C1|client udpport 7\n")
	until(t, "das andere Programm", func() bool { return x.f.said("client udpport") == 1 })
	_, h := x.aether(t, 7.1e6, 14.1e6)
	e := x.listen(t)
	if _, _, ok := e.band(); !ok {
		t.Fatal("nichts zu hören")
	}
	pick := func(pan string, hz float64) {
		t.Helper()
		x.f.do(func() {
			x.f.all("slice 0 in_use=1 client_handle=0x%s pan=%s active=1 RF_frequency=%.6f mode=USB", h, pan, hz/1e6)
		})
		for end := time.Now().Add(iqPatience - 500*time.Millisecond); e.at() != hz; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: noch bei %.0f, %s", pan, e.at(), x.b.info().State)
			}
		}
	}
	pick("0x40000001", 14.1e6)
	pick("0x40000000", 7.1e6)
	pick("0x40000001", 14.1e6)

	made := x.f.said("stream create")
	x.f.do(func() {
		for id := range x.f.streams {
			delete(x.f.streams, id)
			x.f.all("stream 0x%08X removed", id)
		}
	})
	until(t, "ein neuer Strom", func() bool { return x.f.said("stream create") == made+1 })
	until(t, "den Betrieb", func() bool { return x.b.info().Online })

	// Our connection breaks. The radio still has the binding: it is ours, not AetherSDR's.
	x.f.do(func() {
		for id, s := range x.f.streams {
			x.f.conns[s.handle].Close()
			delete(x.f.streams, id)
		}
	})
	until(t, "das Ende", func() bool { return !x.b.info().Online })
	until(t, "den Betrieb nach dem Abriss", func() bool { return x.b.info().Online })
	x.f.do(func() {
		for _, s := range x.f.streams {
			if s.rate != 192000 {
				t.Errorf("Rate %d: hält den eigenen Kanal für einen fremden", s.rate)
			}
		}
	})
	e.c.c.Close()
	until(t, "das Aufräumen", func() (ok bool) {
		x.f.do(func() { ok = x.f.pans["0x40000001"].channel == 0 && len(x.f.streams) == 0 })
		return
	})
}

func TestBridgeWeb(t *testing.T) {
	x := newBridge(t)
	u := fmt.Sprintf("http://127.0.0.1:%d", x.b.info().Port)
	get := func(path, origin string) (*http.Response, string) {
		q, _ := http.NewRequest("GET", u+path, nil)
		q.Header.Set("Upgrade", "websocket")
		q.Header.Set("Sec-WebSocket-Key", "x")
		if origin != "" {
			q.Header.Set("Origin", origin)
		}
		a, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		if a.StatusCode == 101 {
			return a, ""
		}
		b, _ := io.ReadAll(a.Body)
		return a, string(b)
	}
	if a, b := get("/", ""); a.StatusCode != 200 || !strings.Contains(b, "/ws/") || a.Header.Get("Content-Security-Policy") == "" {
		t.Error(a.Status)
	}
	if _, b := get("/status.json", ""); !json.Valid([]byte(b)) || !strings.Contains(b, `"max_clients":2`) {
		t.Error(b)
	}
	for o, want := range map[string]int{"http://evil.example": 403, "null": 403, u: 101, "": 101} {
		if a, _ := get("/ws/", o); a.StatusCode != want {
			t.Errorf("%q: %d", o, a.StatusCode)
		}
	}
	// Who never greets is thrown out, whatever else it sends.
	k, err := wsDial(u + "/ws/")
	if err != nil {
		t.Fatal(err)
	}
	defer k.c.Close()
	start := time.Now()
	go func() {
		for k.write(9, nil) == nil {
			time.Sleep(200 * time.Millisecond)
		}
	}()
	if _, err := k.read(owrxGreet + 3*time.Second); err == nil || time.Since(start) > owrxGreet+2*time.Second {
		t.Errorf("bleibt ohne Begrüßung: %v nach %v", err, time.Since(start))
	}
	if a, _ := get("/etwas", ""); a.StatusCode != 404 {
		t.Error(a.Status)
	}
}

// TestListenerNonsense: whatever a client sends, and one that does not read, harm nobody.
func TestListenerNonsense(t *testing.T) {
	b := &Bridge{}
	l := newListener(b, nil, "")
	for _, m := range []string{"", "x", "[]", "null", `{"type":3}`, `{"type":"dspcontrol","params":[1]}`, `{"type":"dspcontrol","params":{"mod":7,"low_cut":"a","high_cut":null}}`,
		`{"type":"dspcontrol","params":{"offset_freq":1e300,"low_cut":5000,"high_cut":-5000,"squelch_level":-1e308}}`,
		`{"type":"connectionproperties","params":{"output_rate":0}}`, `{"type":"connectionproperties","params":{"output_rate":1e9}}`,
		`{"type":"dspcontrol","params":{"mod":"wfm","offset_freq":95999}}`, `{"type":"dspcontrol","action":"start"}`} {
		l.command([]byte(m))
	}
	from := &tap{new(atomic.Uint64), new(atomic.Bool)}
	x := make([]complex64, 512)
	for i := range x {
		x[i] = complex(rand.Float32()-.5, rand.Float32()-.5)
	}
	for i := range 2000 {
		l.feed(from, x, len(x), 192e3, 7e6, i%100 == 0)
		l.look(make([]byte, 10))
	}
	res := l.res
	for i := range 100 { // each would cost the others more than a packet's time
		l.command(fmt.Appendf(nil, `{"type":"connectionproperties","params":{"output_rate":%d}}`, 9000+i))
	}
	if l.res != res && l.hz != 9000 {
		t.Errorf("nimmt jede Rate an: %d", l.hz)
	}
	if len(l.out) > cap(l.out)-3 || len(l.out) < cap(l.out)/2 {
		t.Errorf("%d Nachrichten warten", len(l.out))
	}
	for _, b := range [][]byte{nil, make([]byte, 28), iqTone(1, &iqStream{rate: 192000}, 0)[:2000], append([]byte{0x1C, 0, 0, 3}, make([]byte, 60)...)} {
		if _, ok := iqPacket(b); ok {
			t.Errorf("nimmt %d Byte", len(b))
		}
	}
	p, _ := iqPacket(iqTone(1, &iqStream{rate: 192000}, 0))
	binary.LittleEndian.PutUint32(p.b, math.Float32bits(float32(math.NaN())))
	if y := p.samples(nil, false); len(y) != 512 || y[0] != complex(0, imag(y[0])) {
		t.Error("NaN kommt durch")
	}
}
