// Package sunsdr drives a SunSDR2 PRO directly over the network, without
// ExpertSDR. The protocol is not published; what is used here was found out and
// tested on real radios by the projects ArtemisSDR (K0KOZ) and solsdr (N0GQ).
package sunsdr

import (
	"encoding/binary"
	"encoding/hex"
	"math"
)

const (
	magicPRO = 0x01
	magicDX  = 0x32

	CtrlPort   = 50001 // commands, as delivered; our own port has to be the same one
	StreamPort = 50002 // samples, both ways

	opOff       = 0x02
	opPreamp    = 0x05
	opMOX       = 0x06
	opCompanion = 0x08
	opFreq      = 0x09
	opAntenna   = 0x15 // measured on a PRO, receiving: 1 and 2 are the HF sockets, 0 and 3 none
	opDrive     = 0x17
	opAlive     = 0x18

	iqRX = 0xFE // samples from the radio, silence to it
	iqTX = 0xFD // samples to transmit

	pktSamples = 200
	pktHeader  = 10
	pktSize    = pktHeader + 6*pktSamples

	RXRate = 312500.0
	TXRate = 39062.5 // whatever the receive rate is
)

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// initSequence brings the radio up: one receiver at 312.5 kS/s. extRef selects
// an external 10 MHz reference, which has to be connected then.
func initSequence(extRef bool, antenna int) [][]byte {
	var o [][]byte
	for _, s := range []string{
		"01ff1d00040000000000010000000000000000000000",
		"01ff1b00040000000000010000000000000000000000",
		"01ff0500040000000000010000000000000082000000",
		"01ff1900040000000000010000000000000072000000",
		"01ff2100040000000000010000000000000001000000",
		"01ff01003200000000000100000000000000140000001400000014000000140000001400000014000000140000001400000000000000010003000300000000000000c008",
		"01ff1700040000000000010000000000000000000000",
		"01ff1e00040000000000010000000000000000000000",
		"01ff1500040000000000010000000000000000000000",
		"01ff07001a00000000000100000000000000000000000000000000000000007f7f7f7f7f7f7f7f7f7f7f7f7f",
		"01ff2400040000000000010000000000000001000000",
		"01ff20003400000000000100000000000000010000000100000001000000000000006400000000000000000000001e000000bc02000007000000640000002c01000064000000",
		"01ff2600040000000000010000000000000000000000",
		"01ff27001000000000000100000000000000dc460300b6d20000dc460300b6d20000",
		"01ff22000c00000000000100000000000000000000000084d71700000000",
	} {
		p := unhex(s)
		if p[2] == opAntenna {
			p[18] = byte(antenna)
		}
		o = append(o, p)
	}
	if extRef {
		o[0][18] = 1
	}
	return o
}

// config switches the radio's signal path; without it a keyed radio makes no
// modulated output.
func config(tx bool) []byte {
	b := unhex("01ff20003400000000000100000000000000010000000100000001000000000000006400000000000000000000001e000000bc02000007000000640000002c01000064000000")
	if tx {
		b[18], b[26] = 0, 0 // as ExpertSDR3 sends it to a PRO, recorded 2026-12-25
	}
	return b
}

func command(op byte, payload []byte) []byte {
	b := make([]byte, 18, 18+len(payload))
	b[0], b[1], b[2] = magicPRO, 0xFF, op
	binary.LittleEndian.PutUint16(b[4:], uint16(len(payload)))
	b[10] = 1
	return append(b, payload...)
}

func u32(op byte, v uint32) []byte { return command(op, binary.LittleEndian.AppendUint32(nil, v)) }

func freq(op byte, hz float64) []byte {
	return command(op, binary.LittleEndian.AppendUint64(nil, uint64(math.Round(hz*10))))
}

// probe asks every radio of a family to report.
func probe(family byte) []byte {
	b := make([]byte, 24)
	b[0], b[1], b[3] = family, 0xFF, 0x1A
	var s uint32
	for i := 0; i < 22; i += 2 {
		s += uint32(b[i]) | uint32(b[i+1])<<8
		s = s&0xFFFF + s>>16
	}
	binary.LittleEndian.PutUint16(b[22:], ^uint16(s))
	return b
}

// wakeUp is a wake-on-LAN packet: the network part of a switched-off radio sleeps.
func wakeUp() []byte {
	b := []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	for range 16 {
		b = append(b, 0x00, 0xEE, 0x00, 0x00, 0x00, 0x7D)
	}
	return b
}

func i24(b []byte) float32 {
	return float32(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24) >> 8)
}

func putI24(b []byte, v float32) {
	x := int32(math.Round(float64(min(max(v, -1), 1)) * 8388607))
	b[0], b[1], b[2] = byte(x), byte(x>>8), byte(x>>16)
}

func iqHeader(b []byte, op byte, seq uint16) {
	b[0], b[1], b[2], b[3], b[4], b[5] = magicPRO, 0xFF, op, 0xFF, 0xB0, 0x04
	binary.LittleEndian.PutUint16(b[6:], seq)
	if b[8], b[9] = 1, 0; op == iqTX {
		b[8], b[9] = 2, 1
	}
}
