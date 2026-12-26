package sunsdr

import (
	"encoding/binary"
	"net"
	"testing"
)

// A slow clock is made up for, and a late answer to another command confirms nothing.
func TestTuneCorrectsAndWantsItsOwnAnswer(t *testing.T) {
	lo := net.IPv4(127, 0, 0, 1)
	radio, err := net.ListenUDP("udp4", &net.UDPAddr{IP: lo})
	if err != nil {
		t.Fatal(err)
	}
	defer radio.Close()
	c, err := listen("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got := make(chan uint64, 10)
	go func() {
		b := make([]byte, 100)
		for {
			n, a, err := radio.ReadFromUDP(b)
			if err != nil {
				return
			}
			late := append([]byte{}, b[:18]...)
			late[2] = opAlive
			radio.WriteToUDP(late, a)
			if b[2] == opFreq {
				got <- binary.LittleEndian.Uint64(b[18:n])
				radio.WriteToUDP(b[:18], a)
			}
		}
	}()
	l := &link{ctrl: c, to: radio.LocalAddr().(*net.UDPAddr), ppm: -16.9}
	if !l.do(freq(opFreq, 1)) || l.do(u32(opDrive, 5)) {
		t.Error("an answer to another command has counted")
	}
	<-got
	l.tune(10e6)
	if hz := float64(<-got) / 10; hz != 10000169 {
		t.Errorf("tuned to %.1f", hz)
	}
}
