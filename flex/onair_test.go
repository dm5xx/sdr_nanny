package flex

import (
	"encoding/binary"
	"fmt"
	"math"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"rx888flex/dsp"
)

// along is a listener without a radio: his receiver gets noise-free nothing, in real time.
type along struct {
	rx  *dsp.Receiver
	out []float32
}

func newAlong(s *Server, p dsp.RxParams) *along {
	a := &along{}
	a.rx = dsp.NewIQReceiver(24000, new(atomic.Uint64), func(x []float32) { a.out = append(a.out, x...) })
	a.rx.Own = s.air.listen(&airTap{})
	p.AGC, p.AGCT = "med", 40
	a.rx.SetParams(p)
	return a
}

func heardTone(x []float32) (hz, level float64) {
	for i, v := range x {
		if i > 0 && x[i-1] < 0 && v >= 0 {
			hz++
		}
		level += float64(v * v)
	}
	return hz * 24000 / float64(len(x)), math.Sqrt(level / float64(len(x)))
}

// run lets all listeners hear for d, while each is called every 10 ms.
func run(d time.Duration, each func(n int), l ...*along) {
	start, done := time.Now(), 0
	for time.Since(start) < d {
		time.Sleep(10 * time.Millisecond)
		n := int(time.Since(start).Seconds()*24000) - done
		done += n
		if each != nil {
			each(n)
		}
		for _, a := range l {
			a.rx.WriteIQ(make([]complex64, n))
		}
	}
}

func TestListenAlongVoice(t *testing.T) {
	usb := dsp.RxParams{Mode: "USB", Lo: 100, Hi: 2900}
	lsb := dsp.RxParams{Mode: "USB", Lo: -2900, Hi: -100} // as a Web-888 client asks for it
	am := dsp.RxParams{Mode: "AM", Lo: -4000, Hi: 4000}
	fm := dsp.RxParams{Mode: "FM", Lo: -6000, Hi: 6000}
	at := func(p dsp.RxParams, off float64) dsp.RxParams { p.RF = 7.1e6 + off; return p }
	for _, c := range []struct {
		mode string
		p    dsp.RxParams
		hz   float64 // 0 = nothing
	}{
		{"USB", at(usb, 0), 1000}, {"DIGU", at(usb, -300), 1300}, {"LSB", at(lsb, 0), 1000}, {"LSB", at(lsb, 200), 1200},
		{"AM", at(am, 0), 1000}, {"FM", at(fm, 0), 1000}, {"USB", at(lsb, 0), 0}, {"USB", at(usb, 10e3), 0}, {"LSB", at(usb, 0), 0},
	} {
		t.Run(fmt.Sprintf("%s%+.0f%s", c.mode, c.p.RF-7.1e6, c.p.Mode), func(t *testing.T) {
			t.Parallel()
			s, _, trx, _, _ := tuneServer(c.mode)
			s.air.off = false
			s.slices[0].p.Freq = 7.1e6
			l := newAlong(s, c.p)
			n := 0
			feed := func(k int) {
				x := make([]float32, 2*k)
				for i := range x {
					x[i] = .3 * float32(math.Sin(2*math.Pi*1000*float64(n)/48000))
					n++
				}
				s.air.audio(trx, x)
			}
			trx.Keyed(true)
			run(700*time.Millisecond, feed, l)
			hz, level := heardTone(l.out[len(l.out)-6000:])
			if c.hz == 0 && level > .001 || c.hz != 0 && (math.Abs(hz-c.hz) > 10 || level < .03) {
				t.Errorf("%s bei %+.0f Hz: %.0f Hz, Pegel %.3f, soll %.0f", c.mode, c.p.RF-7.1e6, hz, level, c.hz)
			}
			trx.Keyed(false)
			run(500*time.Millisecond, nil, l)
			if _, level := heardTone(l.out[len(l.out)-3000:]); level > .001 {
				t.Errorf("%s: klingt nach, %.3f", c.mode, level)
			}
			late := newAlong(s, c.p)
			run(100*time.Millisecond, nil, late)
			if _, level := heardTone(late.out); level > .001 {
				t.Errorf("%s: wer später kommt, hört die alte Sendung", c.mode)
			}
		})
	}
}

// TestListenAlongOwnMicrophone: what does not come through here must not silence the receiver.
func TestListenAlongOwnMicrophone(t *testing.T) {
	s, _, trx, _, _ := tuneServer("USB")
	s.air.off = false
	s.slices[0].p.Freq = 7.1e6
	own := s.air.listen(&airTap{})
	p := &dsp.RxParams{Mode: "USB", Lo: 100, Hi: 2900, RF: 7.1e6}
	x := []complex64{1, 2}
	trx.Keyed(true)
	if own(x, p) || x[0] != 1 || x[1] != 2 {
		t.Error("ersetzt den Empfang, obwohl kein Ton kommt")
	}
	s.air.audio("somebody else", make([]float32, 4800))
	if own(x, p) {
		t.Error("nimmt den Ton eines Fremden")
	}
	s.air.audio(trx, make([]float32, 4800))
	if !own(x, p) {
		t.Error("nimmt den Ton nicht")
	}
	s.air.off = true
	if own(x, p) {
		t.Error("ausgeschaltet, und doch zu hören")
	}
}

// marks measures the key: starts and lengths in ms where the tone is heard.
func marks(x []float32) (at, ms []float64) {
	const w = 48 // 2 ms
	var on bool
	for i := 0; i+w <= len(x); i += w {
		var pk float32
		for _, v := range x[i : i+w] {
			pk = max(pk, v, -v)
		}
		if is := pk > .08; is != on {
			on = is
			if on {
				at = append(at, float64(i)/24)
				ms = append(ms, 0)
			}
		}
		if on {
			ms[len(ms)-1] += 2
		}
	}
	return
}

func TestListenAlongCW(t *testing.T) {
	p := dsp.RxParams{Mode: "USB", Lo: 300, Hi: 900, RF: 7.1e6 - 600}
	check := func(what string, l *along, want [4]float64) { // three lengths, and from the first to the last start
		t.Helper()
		at, ms := marks(l.out)
		if len(ms) != 3 || math.Abs(ms[0]-want[0]) > 14 || math.Abs(ms[1]-want[1]) > 14 || math.Abs(ms[2]-want[2]) > 14 || math.Abs(at[2]-at[0]-want[3]) > 14 {
			t.Errorf("%s: K kommt an als %v bei %v statt %v", what, ms, at, want)
			return
		}
		i := int(at[0]*24) + 1000
		if hz, _ := heardTone(l.out[i : i+2400]); math.Abs(hz-600) > 15 {
			t.Errorf("%s: %.0f Hz", what, hz)
		}
	}
	s, _, trx, _, _ := tuneServer("CW")
	s.air.off = false
	s.slices[0].p.Freq = 7.1e6
	l := newAlong(s, p)
	sent := make(chan [4]float64, 1)
	go func() { // as the keyer does it, and the transmitter is off at once
		trx.Keyed(true)
		var real [4]float64 // a busy computer sleeps longer
		var first time.Time
		for i, d := range []time.Duration{180, 60, 180} {
			start := time.Now()
			if i == 0 {
				first = start
			}
			trx.key(true)
			time.Sleep(d*time.Millisecond - time.Since(start))
			trx.key(false)
			real[i], real[3] = time.Since(start).Seconds()*1000, start.Sub(first).Seconds()*1000
			time.Sleep(60 * time.Millisecond)
		}
		trx.Keyed(false)
		sent <- real
	}()
	run(1200*time.Millisecond, nil, l)
	check("Taste", l, <-sent)

	// Text the radio makes itself, asked for before it transmits.
	s = New(Config{ListenAlong: true})
	l = newAlong(s, p)
	s.air.text("radio", "K", 60*time.Millisecond)
	s.air.text("radio", "EEE", 60*time.Millisecond)
	s.air.erase("radio", 3)
	run(150*time.Millisecond, nil, l)
	s.air.start("radio", 7.1e6, "CW", 0)
	run(900*time.Millisecond, nil, l)
	s.air.stop("radio")
	check("Text", l, [4]float64{180, 60, 180, 240 + 120})
}

func daxPacket(n *int, hz float64) []byte {
	b := make([]byte, vitaHeader, vitaHeader+1024)
	binary.BigEndian.PutUint32(b[8:], 0x1C2D)
	binary.BigEndian.PutUint16(b[14:], pccAudio)
	for range 128 {
		v := math.Float32bits(float32(.3 * math.Sin(2*math.Pi*hz*float64(*n)/24000)))
		b = binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(b, v), v)
		*n++
	}
	return b
}

// TestBridgeListenAlong: the real FlexRadio transmits what AetherSDR sends through the relay, with and without samples from it.
func TestBridgeListenAlong(t *testing.T) {
	x := newBridge(t)
	c, h := x.aether(t, 7.1e6)
	me, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer me.Close()
	from := me.LocalAddr().(*net.UDPAddr)
	c.Write([]byte("C9|client udpport " + strconv.Itoa(from.Port) + "\n"))
	x.f.do(func() {
		x.f.all("slice 0 in_use=1 client_handle=0x%s pan=0x40000000 active=1 tx=1 RF_frequency=7.072000 mode=USB", h)
	})
	e := x.listen(t)
	e.band()
	x.f.do(func() {
		for k := range x.f.conns {
			x.f.radio[k] = true
		}
	})
	e.tune(7.072e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	until(t, "2000 Hz von der Antenne", e.hears(2000))
	for _, mute := range []bool{false, true} {
		x.f.do(func() {
			x.f.mute = mute
			x.f.all("transmit dax=1 mic_selection=PC")
			x.f.all("interlock tx_client_handle=0x%s state=TRANSMITTING", h)
		})
		n, start := 0, time.Now()
		var since time.Time // for how long: a window half silent can count as any frequency
		heard := false
		for time.Since(start) < 4*time.Second && !heard {
			for float64(n) < time.Since(start).Seconds()*24000 {
				if !x.r.datagram(txPort, from, daxPacket(&n, 700)) {
					t.Fatal("kein Client des Durchgangs")
				}
			}
			time.Sleep(5 * time.Millisecond)
			if !e.hears(700)() {
				since = time.Now()
			}
			heard = !since.IsZero() && time.Since(since) > 500*time.Millisecond
		}
		if !heard {
			hz, l := e.tone()
			t.Errorf("stumm %v: %.0f Hz, Pegel %.0f", mute, hz, l)
		}
		x.f.do(func() { x.f.mute = false; x.f.all("interlock state=READY") })
		until(t, "wieder die Antenne", e.hears(2000))
	}

	// CW: text the radio keys itself, and edges that come twice, over TCP and UDP.
	x.f.do(func() {
		x.f.all("slice 0 mode=CW RF_frequency=7.072000")
		x.f.all("cwx wpm=5")
	})
	e.tune(7.0714e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 900})
	time.Sleep(300 * time.Millisecond)
	var k *relaySession
	x.r.mu.Lock()
	for k = range x.r.sessions {
	}
	x.r.mu.Unlock()
	k.airCommand("cwx send \"TT\" 1") // not over the line: the end of the test looks for whatever could key
	x.f.do(func() { x.f.all("interlock tx_client_handle=0x%s state=TRANSMITTING", h) })
	until(t, "600 Hz vom Text", e.hears(600))
	k.airCommand("cwx clear")
	time.Sleep(700 * time.Millisecond)
	if _, l := e.tone(); l > 1 {
		t.Errorf("nach dem Abbruch noch %.0f", l)
	}
	edge := []byte("cw key 1 time=0x1000 index=1 client_handle=0x1")
	k.airPacket(append(append(daxPacket(new(int), 0)[:vitaHeader], edge...), 0, 0))
	k.airCommand(string(edge))
	until(t, "600 Hz von der Taste", e.hears(600))
	k.airCommand("cw key 0 time=0x1300 index=2")
	k.airCommand(string(edge)) // late: must not press it again
	time.Sleep(1500 * time.Millisecond)
	if _, l := e.tone(); l > 1 {
		t.Errorf("die Taste bleibt unten: %.0f", l)
	}
	x.f.do(func() { x.f.all("interlock state=READY") })
	time.Sleep(100 * time.Millisecond)
}

// flexClientOf is a client of the relay without a connection, whose slice transmits on 7.1 MHz.
func flexClientOf(s *Server, mode string) *relaySession {
	x := &relaySession{r: &Relay{s: s}, handle: "5A000001"}
	x.airStatus("slice 0 in_use=1 client_handle=0x5A000001 tx=1 RF_frequency=7.100000 mode=" + mode)
	return x
}

func (x *relaySession) sends(on bool) {
	st := "READY"
	if on {
		st = "TRANSMITTING"
	}
	x.fromRadio([]byte("S0|interlock tx_client_handle=0x5A000001 state=" + st + "\n"))
}

var atUSB = &dsp.RxParams{Mode: "USB", Lo: 100, Hi: 2900, RF: 7.1e6}
var atCW = &dsp.RxParams{Mode: "CW", Lo: -200, Hi: 200, RF: 7.1e6}

// TestListenAlongTune: during TUNE the radio sends a carrier, not the microphone.
func TestListenAlongTune(t *testing.T) {
	s := New(Config{ListenAlong: true})
	x := flexClientOf(s, "USB")
	own := s.air.listen(&airTap{})
	x.airStatus("transmit dax=1 tune=1")
	x.sends(true)
	n := 0
	x.airPacket(daxPacket(&n, 700))
	if own(make([]complex64, 256), atUSB) {
		t.Error("beim Abstimmen ist das Mikrofon zu hören")
	}
	x.fromClient([]byte("C1|transmit tune 0\n"))
	x.airPacket(daxPacket(&n, 700))
	if !own(make([]complex64, 256), atUSB) {
		t.Error("nach dem Abstimmen fehlt der Ton")
	}
}

// TestListenAlongBreakIn: the radio receives between the words, the text goes on.
func TestListenAlongBreakIn(t *testing.T) {
	s := New(Config{ListenAlong: true})
	x := flexClientOf(s, "CW")
	l := newAlong(s, *atCW)
	x.airCommand("cwx wpm 20")
	x.airCommand(`cwx send "T` + "\x7f" + `T" 1`)
	x.sends(true)
	run(300*time.Millisecond, nil, l)
	x.sends(false)
	run(150*time.Millisecond, nil, l)
	x.sends(true)
	run(900*time.Millisecond, nil, l)
	if _, ms := marks(l.out); len(ms) != 2 || math.Abs(ms[0]-180) > 14 || math.Abs(ms[1]-180) > 14 {
		t.Errorf("Striche von %v ms statt zweimal 180", ms)
	}
	// Called off: nothing of it comes with the next transmission.
	x.airCommand(`cwx send "TTT" 1`)
	x.sends(false)
	x.airCommand("cwx clear")
	x.sends(true)
	run(400*time.Millisecond, nil, l) // the first dash had begun
	l.out = nil
	run(600*time.Millisecond, nil, l)
	if _, ms := marks(l.out); len(ms) != 0 {
		t.Errorf("abgebrochener Text ist zu hören: %v", ms)
	}
}

// TestListenAlongShortBreak: the radio receives until just before the next character.
func TestListenAlongShortBreak(t *testing.T) {
	s := New(Config{ListenAlong: true})
	x := flexClientOf(s, "CW")
	l := newAlong(s, *atCW)
	x.sends(true)
	x.airCommand(`cwx send "EE" 1`) // 20 wpm: 60 ms, a pause of 180 ms, 60 ms
	s.air.mu.Lock()
	next := s.air.chars[1]
	s.air.mu.Unlock()
	run(time.Until(next)-20*time.Millisecond, nil, l)
	time.Sleep(time.Until(next) - 4*time.Millisecond)
	x.sends(false)
	time.Sleep(10 * time.Millisecond)
	x.sends(true)
	run(500*time.Millisecond, nil, l)
	if _, ms := marks(l.out); len(ms) != 2 {
		t.Errorf("Punkte von %v ms statt zweimal 60", ms)
	}
	// Broken off by hand: the rest of the text is gone.
	x.airCommand(`cwx send "TTTT" 1`)
	x.sends(false)
	x.fromClient([]byte("C9|xmit 0\n"))
	x.sends(true)
	run(400*time.Millisecond, nil, l)
	l.out = nil
	run(400*time.Millisecond, nil, l)
	if _, ms := marks(l.out); len(ms) != 0 {
		t.Errorf("abgebrochener Text ist zu hören: %v", ms)
	}
}

// TestListenAlongNewKey: a new stream for the key counts from 1 again.
func TestListenAlongNewKey(t *testing.T) {
	s := New(Config{ListenAlong: true})
	x := flexClientOf(s, "CW")
	x.sends(true)
	x.fromClient([]byte("C1|cw key 0 time=0x1000 index=500\n"))
	x.fromClient([]byte("C2|stream create netcw\n"))
	x.fromClient([]byte("C3|cw key 1 time=0x0010 index=1\n"))
	l := newAlong(s, *atCW)
	run(400*time.Millisecond, nil, l)
	if _, ms := marks(l.out); len(ms) != 1 {
		t.Error("die Taste ist nach einem neuen Datenstrom nicht zu hören")
	}
}

// TestListenAlongLateTuning: who comes to the frequency later does not hear the end of the last transmission.
func TestListenAlongLateTuning(t *testing.T) {
	s, _, trx, _, _ := tuneServer("USB")
	s.air.off = false
	s.slices[0].p.Freq = 7.1e6
	own := s.air.listen(&airTap{})
	away := *atUSB
	away.RF = 14.2e6
	trx.Keyed(true)
	for range 5 {
		s.air.audio(trx, make([]float32, 4800))
		own(make([]complex64, 256), &away)
	}
	trx.Keyed(false)
	own(make([]complex64, 256), &away)
	if own(make([]complex64, 256), atUSB) {
		t.Error("hört die alte Sendung")
	}
}

// TestListenAlongOtherTransmitter: a radio keyed by hand gives way to the one the client keys.
func TestListenAlongOtherTransmitter(t *testing.T) {
	for _, early := range []bool{false, true} {
		s, x, a, _, _ := tuneServer("USB")
		s.air.off = false
		b := s.AddTRX("Y", true)
		b.SetRig(&tuneRig{drivenRig: drivenRig{power: 80}})
		b.up = true
		a.Keyed(true) // at its own microphone
		s.mu.Lock()
		s.slices[0].trx = b
		ok := s.key(x)
		s.mu.Unlock()
		if early {
			b.Keyed(true)
			a.Keyed(false)
		} else {
			a.Keyed(false)
			b.Keyed(true)
		}
		if !ok || !s.air.on || s.air.by != any(b) {
			t.Errorf("zuerst gemeldet %v, angenommen %v, zu hören: %v", early, ok, s.air.on)
		}
	}
}

// TestBridgeLatePackets: samples that come late while the radio transmits do not count twice.
func TestBridgeLatePackets(t *testing.T) {
	x := newBridge(t)
	_, h := x.aether(t, 7.1e6)
	e := x.listen(t)
	e.band()
	x.f.do(func() {
		for k := range x.f.conns {
			x.f.radio[k] = true
		}
	})
	e.tune(7.072e6, map[string]any{"mod": "usb", "low_cut": 300, "high_cut": 3000})
	until(t, "2000 Hz", e.hears(2000))
	x.f.do(func() { x.f.all("interlock tx_client_handle=0x%s state=TRANSMITTING", h) })
	count := func() int { e.mu.Lock(); defer e.mu.Unlock(); return len(e.pcm) }
	time.Sleep(300 * time.Millisecond)
	n, start := count(), time.Now()
	for range 12 {
		x.f.do(func() { x.f.hold = true })
		time.Sleep(110 * time.Millisecond)
		x.f.do(func() { x.f.hold = false })
		time.Sleep(120 * time.Millisecond)
	}
	got, want := float64(count()-n)/kiwiRate, time.Since(start).Seconds()
	if math.Abs(got-want) > .2 {
		t.Errorf("%.2f s Ton in %.2f s", got, want)
	}
	x.f.do(func() { x.f.all("interlock state=READY") })
	time.Sleep(100 * time.Millisecond)
}
