package rx888

import (
	"bytes"
	"math"
	"testing"

	"rx888flex/firmware"
)

// bootROM imitates the FX3 boot loader's memory command.
type bootROM struct {
	usbDev
	mem  map[uint32]byte
	jump uint32
	big  int
}

func (b *bootROM) Control(in bool, req uint8, val, idx uint16, data []byte) error {
	a := uint32(idx)<<16 | uint32(val)
	if len(data) == 0 {
		b.jump = a
	}
	b.big = max(b.big, len(data))
	for i := range data {
		if in {
			data[i] = b.mem[a+uint32(i)]
		} else {
			b.mem[a+uint32(i)] = data[i]
		}
	}
	return nil
}

func TestFirmware(t *testing.T) {
	r := &bootROM{mem: map[uint32]byte{}}
	if err := upload(r, firmware.Image); err != nil {
		t.Fatal(err)
	}
	big := r.big
	secs, entry, _ := parseImage(firmware.Image)
	n := 0
	for _, s := range secs {
		got := make([]byte, len(s.data))
		r.Control(true, 0, uint16(s.addr), uint16(s.addr>>16), got)
		if !bytes.Equal(got, s.data) {
			t.Error("section differs")
		}
		n += len(s.data)
	}
	if r.jump != entry || entry == 0 || big > 4096 {
		t.Error("jump", r.jump, entry, big)
	}
	t.Logf("%d sections, %d bytes, entry %#x", len(secs), n, entry)
	bad := bytes.Clone(firmware.Image)
	bad[1000] ^= 1
	if upload(r, bad) == nil {
		t.Error("corrupt image accepted")
	}
}

func TestGain(t *testing.T) {
	prev := -1e9
	for g := float64(GainMin); g <= GainMax; g++ {
		vga, att, a := splitGain(g)
		if math.Abs(a-g) > .3 || a < prev || att < 0 || att > 63 || vga > 255 {
			t.Errorf("gain %v: vga %d att %d actual %.2f", g, vga, att, a)
		}
		prev = a
	}
}
