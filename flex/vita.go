package flex

import (
	"encoding/binary"
	"math"
)

// VITA-49 packets as a FlexRadio sends them. Layouts follow AetherSDR's
// PanadapterStream decoder; the packet builders were modelled on Aether-gate.
const (
	pccMeter = 0x8002
	pccFFT   = 0x8003
	pccWF    = 0x8004
	pccAudio = 0x03E3 // float32 stereo, 24 kHz

	vitaHeader = 28
	maxBins    = 700 // per datagram; keeps packets below 1500 bytes
)

type vita struct{ b []byte }

func (v *vita) begin(stream uint32, pcc uint16, seq uint8) {
	v.b = v.b[:0]
	v.u32(0x38000000 | uint32(seq&15)<<16)
	v.u32(stream)
	v.u32(0x00001C2D)
	v.u32(0x534C0000 | uint32(pcc))
	v.u32(0)
	v.u32(0)
	v.u32(0)
}

func (v *vita) u16(x uint16) { v.b = binary.BigEndian.AppendUint16(v.b, x) }
func (v *vita) u32(x uint32) { v.b = binary.BigEndian.AppendUint32(v.b, x) }
func (v *vita) u64(x uint64) { v.b = binary.BigEndian.AppendUint64(v.b, x) }

// end pads to whole words and fills in the length.
func (v *vita) end() []byte {
	for len(v.b)%4 != 0 {
		v.b = append(v.b, 0)
	}
	binary.BigEndian.PutUint16(v.b[2:], uint16(len(v.b)/4))
	return v.b
}

func (v *vita) fft(stream uint32, seq uint8, frame uint32, start, total int, px []uint16) []byte {
	v.begin(stream, pccFFT, seq)
	v.u16(uint16(start))
	v.u16(uint16(len(px)))
	v.u16(2)
	v.u16(uint16(total))
	v.u32(frame)
	for _, p := range px {
		v.u16(p)
	}
	return v.end()
}

// waterfall: frequencies are Hz * 2^20, samples are intensity * 128.
func (v *vita) waterfall(stream uint32, seq uint8, row uint32, lowHz, binHz float64, ms, black uint32, start, total int, px []int16) []byte {
	v.begin(stream, pccWF, seq)
	v.u64(uint64(int64(math.Round(lowHz * (1 << 20)))))
	v.u64(uint64(int64(math.Round(binHz * (1 << 20)))))
	v.u32(ms)
	v.u16(uint16(len(px)))
	v.u16(1)
	v.u32(row)
	v.u32(black)
	v.u16(uint16(total))
	v.u16(uint16(start))
	for _, p := range px {
		v.u16(uint16(p))
	}
	return v.end()
}

func (v *vita) audio(stream uint32, seq uint8, l, r []float32) []byte {
	v.begin(stream, pccAudio, seq)
	for i := range l {
		v.u32(math.Float32bits(l[i]))
		v.u32(math.Float32bits(r[i]))
	}
	return v.end()
}

type meterVal struct {
	id  int
	val float64
}

func (v *vita) meters(stream uint32, seq uint8, m []meterVal) []byte {
	v.begin(stream, pccMeter, seq)
	for _, x := range m {
		v.u16(uint16(x.id))
		v.u16(uint16(int16(max(-32768, min(32767, math.Round(x.val*128))))))
	}
	return v.end()
}
