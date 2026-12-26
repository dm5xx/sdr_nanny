package flex

import (
	"encoding/binary"
	"log"
	"math"
	"net"
	"strings"
	"time"

	"rx888flex/internal/xiph/opus"
)

// Transmit audio from the client: the PC microphone comes as Opus on the
// remote_audio_tx stream, digital modes as float32 stereo or int16 mono on the
// dax_tx stream. A FlexRadio takes both on UDP port 4991.

const (
	pccOpus   = 0x8005
	pccDaxInt = 0x0123 // int16 mono, 24 kHz

	txPort = 4991
)

// Mic takes 48 kHz mono transmit audio.
type Mic interface {
	Write(x []float32)
	Reset()
	State() string
}

type txAudio struct {
	out   Mic
	gain  float32       // guarded by Server.mu
	delay time.Duration // audio still on its way to the transmitter at unkey

	// about the current transmission, for the log; guarded by Server.mu
	began     time.Time
	got, lost int     // packets played and refused
	why       string  // of the last one refused
	peak      float32 // before the limiter
	raw       float32 // highest as it came in, see levelling
	level     vu      // for the client's meter

	// only the UDP reader touches these
	txDecoder
	decFor *session
	bad    int
}

// txDecoder makes 48 kHz mono of a client's transmit audio.
type txDecoder struct {
	dec *opus.Decoder
	up  upsampler
}

// pcm returns nil for a packet of another kind.
func (a *txDecoder) pcm(pcc uint16, p []byte) (pcm []float32, err error) {
	switch pcc {
	case pccOpus:
		if a.dec == nil {
			a.dec, _ = opus.NewDecoder(2)
		}
		o, err := a.dec.Decode(p)
		if err != nil {
			a.dec = nil
			return nil, err
		}
		pcm = o[0]
		for i, v := range o[1] {
			pcm[i] = .5 * (pcm[i] + v)
		}
	case pccAudio:
		m := make([]float32, len(p)/8)
		for i := range m {
			m[i] = .5 * (math.Float32frombits(binary.BigEndian.Uint32(p[8*i:])) + math.Float32frombits(binary.BigEndian.Uint32(p[8*i+4:])))
		}
		pcm = a.up.run(m)
	case pccDaxInt:
		m := make([]float32, len(p)/2)
		for i := range m {
			m[i] = float32(int16(binary.BigEndian.Uint16(p[2*i:]))) / 32768
		}
		pcm = a.up.run(m)
	}
	return pcm, nil
}

// sane takes out what must never go on the air.
func sane(x []float32) {
	for i, v := range x {
		if v != v || v > 8 || v < -8 {
			x[i] = 0
		}
	}
}

func (s *Server) readTX(c *net.UDPConn) {
	b := make([]byte, 4096)
	for {
		n, from, err := c.ReadFromUDP(b)
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
				time.Sleep(time.Millisecond)
				continue
			}
		}
		if !s.relay.datagram(txPort, from, b[:n]) {
			s.txPacket(b[:n], from.IP)
		}
	}
}

// txPacket plays one packet, provided its sender is the one transmitting.
func (s *Server) txPacket(b []byte, from net.IP) {
	if len(b) <= vitaHeader || binary.BigEndian.Uint32(b[8:]) != 0x1C2D {
		return
	}
	id, pcc := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint16(b[14:])
	if id&0x0F == 4 && pcc == pccAudio { // key edges; the same come over TCP, later if a packet was lost there
		f := strings.Fields(strings.TrimRight(string(b[vitaHeader:]), "\x00"))
		s.mu.Lock()
		defer s.mu.Unlock()
		for x := range s.sessions {
			if x.peer.Equal(from) && x.txStream()+2 == id && len(f) > 2 && f[0] == "cw" && (f[1] == "key" || f[1] == "ptt") {
				if f[1] == "key" {
					x.cwCmd(f)
				}
				return
			}
		}
		return
	}
	s.mu.Lock()
	x, t := s.txBy, s.txT
	ok := s.tuned == nil && x != nil && t != nil && t.mic != nil && x.peer.Equal(from) && id&^1 == x.txStream() && (pcc == pccOpus && !x.txDax && x.mic == "PC" || pcc != pccOpus && x.txDax && x.daxTx == 2)
	var gain float32
	if x != nil && t != nil && t.mic != nil && x.peer.Equal(from) {
		gain = t.mic.gain
		if ok {
			t.mic.got++
		} else {
			t.mic.lost++
			t.mic.why = refusal(x, id, pcc)
		}
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	a := t.mic
	p := b[vitaHeader:]
	if a.decFor != x {
		a.dec, a.decFor = nil, x
	}
	pcm, err := a.pcm(pcc, p)
	if err != nil {
		if a.bad++; a.bad == 1 {
			log.Printf("[audio] Mikrofon-Paket nicht lesbar: %v", err)
		}
		return
	}
	if pcm == nil {
		return
	}
	sane(pcm)
	s.air.audio(t, pcm)
	var peak, raw float32
	y := make([]float32, len(pcm))
	for i, v := range pcm {
		raw = max(raw, v, -v)
		y[i] = v * gain
		peak = max(peak, y[i], -y[i])
	}
	s.mu.Lock()
	a.peak, a.raw = max(a.peak, peak), max(a.raw, raw)
	a.level.add(y, time.Now())
	s.mu.Unlock()
	a.out.Write(y)
}

// refusal says in the user's words why a packet of transmit audio is not played.
func refusal(x *session, id uint32, pcc uint16) string {
	switch {
	case id&^1 != x.txStream():
		return "er gehört zu einem anderen Datenstrom"
	case pcc == pccOpus && x.txDax:
		return "Ton kommt vom Mikrofon, in AetherSDR ist aber DAX eingeschaltet"
	case pcc == pccOpus:
		return "Ton kommt vom Mikrofon, als Quelle ist aber " + x.mic + " statt PC gewählt"
	case !x.txDax:
		return "Ton kommt von einem Digimode-Programm, in AetherSDR ist aber DAX beim Senden aus"
	}
	return "ein anderes AetherSDR hat den DAX-Sendekanal"
}

// report tells after a transmission what became of the audio; the caller holds Server.mu.
func (a *txAudio) report(name string) {
	if a.began.IsZero() {
		return
	}
	sec := time.Since(a.began).Seconds()
	a.began = time.Time{}
	switch {
	case a.got == 0 && a.lost == 0:
		log.Printf("[%s] Sendung %.1f s: AetherSDR hat keinen Ton geschickt", name, sec)
	case a.got == 0:
		log.Printf("[%s] Sendung %.1f s: Ton verworfen, %s", name, sec, a.why)
	case a.peak == 0:
		log.Printf("[%s] Sendung %.1f s: %d Tonpakete, aber alle still", name, sec, a.got)
	default:
		log.Printf("[%s] Sendung %.1f s: %d Tonpakete, Spitze %.0f dBFS", name, sec, a.got, 20*math.Log10(float64(a.peak)))
	}
}

// upsampler doubles the rate, 24 to 48 kHz, flat to about 9 kHz.
type upsampler struct{ z [12]float32 }

func (u *upsampler) run(x []float32) []float32 {
	y := make([]float32, 0, 2*len(x))
	for _, v := range x {
		copy(u.z[:], u.z[1:])
		u.z[11] = v
		var s float32
		for i := range u.z { // the odd taps of the half-band filter
			s += 2 * halfTaps[2*i] * u.z[i]
		}
		y = append(y, s, 2*halfTaps[11]*u.z[6])
	}
	return y
}
