package sdrplay

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

// TestSetInput: the offsets are those a C compiler gives for sdrplay_api.h 3.15.
func TestSetInput(t *testing.T) {
	for _, c := range []struct {
		hw byte
		s  setup
		at map[int]uint32
	}{
		{hwRSP2, setup{}, map[int]uint32{112: 0, 116: 5}},
		{hwRSP2, setup{portB: true}, map[int]uint32{112: 0, 116: 6}},
		{hwRSP2, setup{hiZ: true}, map[int]uint32{112: 1, 116: 5}},
		{hwRSPduo, setup{hiZ: true}, map[int]uint32{128: 1}},
		{hwRSP1A, setup{hiZ: true}, nil},
	} {
		mem := make([]uint64, 32)
		b := unsafe.Slice((*byte)(unsafe.Pointer(&mem[0])), 256)
		b[108], b[120] = 9, 9
		setInput(unsafe.Pointer(&make([]uint64, 8)[0]), unsafe.Pointer(&mem[0]), c.hw, c.s)
		if c.hw == hwRSP2 && (b[108] != 0 || b[120] != 0) {
			t.Error("Speisespannung oder Sperrfilter bleibt an")
		}
		b[108], b[120] = 0, 0
		for o := 0; o < 256; o += 4 {
			if v := binary.LittleEndian.Uint32(b[o:]); v != c.at[o] {
				t.Errorf("%s %+v: %d an Stelle %d", models[c.hw], c.s, v, o)
			}
		}
	}
}

func TestSetInputDx(t *testing.T) {
	for ant, s := range []setup{{}, {portB: true}, {portC: true}} {
		for _, hw := range []byte{hwRSPdx, hwRSPdx2} {
			dev, rx := make([]uint64, 8), make([]uint64, 32)
			b := unsafe.Slice((*byte)(unsafe.Pointer(&dev[0])), 64)
			for _, o := range []int{52, 53, 60, 61} {
				b[o] = 1
			}
			setInput(unsafe.Pointer(&dev[0]), unsafe.Pointer(&rx[0]), hw, s)
			for o, v := range b {
				if o == 56 && v != byte(ant) || o != 56 && v != 0 {
					t.Errorf("%s %+v: %d an Stelle %d", models[hw], s, v, o)
				}
			}
			for _, v := range rx {
				if v != 0 {
					t.Error("Kanalparameter verändert")
				}
			}
		}
	}
}
