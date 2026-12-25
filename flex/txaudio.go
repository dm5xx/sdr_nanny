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
	gain  float32
	delay time.Duration // audio still on its way to the transmitter at unkey

	// only the UDP reader touches these
	dec    *opus.Decoder
	decFor *session
	up     upsampler
	bad    int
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
		s.txPacket(b[:n], from.IP)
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
	ok := x != nil && t != nil && t.mic != nil && x.peer.Equal(from) && id&^1 == x.txStream() && (pcc == pccOpus && !x.txDax && x.mic == "PC" || pcc != pccOpus && x.txDax && x.daxTx == 2)
	s.mu.Unlock()
	if !ok {
		return
	}
	a := t.mic
	p := b[vitaHeader:]
	var pcm []float32
	switch pcc {
	case pccOpus:
		if a.dec == nil || a.decFor != x {
			a.dec, _ = opus.NewDecoder(2)
			a.decFor = x
		}
		o, err := a.dec.Decode(p)
		if err != nil {
			if a.bad++; a.bad == 1 {
				log.Printf("[audio] Mikrofon-Paket nicht lesbar: %v", err)
			}
			a.dec = nil
			return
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
	default:
		return
	}
	y := make([]float32, len(pcm))
	for i, v := range pcm {
		if v != v || v > 8 || v < -8 { // never send garbage on the air
			v = 0
		}
		y[i] = v * a.gain
	}
	a.out.Write(y)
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
