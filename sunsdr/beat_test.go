package sunsdr

import (
	"math"
	"net"
	"testing"
	"time"
)

// onAir runs transmit against a socket and returns the size of all samples sent.
func onAir(t *testing.T, r *Radio, play func()) []float64 {
	t.Helper()
	far, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	far.SetReadBuffer(1 << 22)
	near, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer near.Close()
	quit, done := make(chan struct{}), make(chan struct{})
	r.mod.start()
	go func() {
		r.transmit(&link{data: near, dto: far.LocalAddr().(*net.UDPAddr)}, func(i, q []float32) {}, quit)
		close(done)
	}()
	play()
	time.Sleep(50 * time.Millisecond)
	close(quit)
	<-done
	var out []float64
	b := make([]byte, 2048)
	for {
		far.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		n, _, err := far.ReadFromUDP(b)
		if err != nil {
			return out
		}
		for p := b[pktHeader:n]; len(p) >= 6; p = p[6:] {
			out = append(out, math.Hypot(float64(i24(p)), float64(i24(p[3:])))/8388608)
		}
	}
}

// The radio gives the beat late behind a VPN. What has piled up until then must
// not stay as a delay, or the end of the transmission is cut off.
func TestLateBeat(t *testing.T) {
	r := New("127.0.0.1")
	r.mod.setMode("DIGU")
	r.Write(make([]float32, 250*fold))
	onAir(t, r, func() { r.beats <- beat{0, time.Now()} })
	if n := len(r.mod.mic); n > prefill {
		t.Errorf("%d ms of audio still waiting", n/fold)
	}
}

// Packets held up on the way and then coming at once must not change the length of CW elements.
func TestStalledBeatCW(t *testing.T) {
	r := New("127.0.0.1")
	r.mod.setMode("CW")
	z := onAir(t, r, func() {
		start := time.Now()
		held := 0
		for k := 0; k < 140; k++ {
			time.Sleep(time.Until(start.Add(time.Duration(k) * 5120 * time.Microsecond)))
			if k%12 == 5 && k > 12 { // 60 ms down, 60 ms up
				r.mod.key(k/12%2 == 1)
			}
			if k == 0 || k >= 40 && k < 60 || k >= 80 && k < 92 { // stalls: at the start, 100 ms, 60 ms
				held++
				continue
			}
			for ; held >= 0; held-- {
				r.beats <- beat{uint16(k - held), time.Now()}
			}
			held = 0
		}
	})
	var runs []float64
	from := -1
	for i, v := range z {
		if v > .45 && from < 0 {
			from = i
		} else if v <= .45 && from >= 0 {
			runs = append(runs, float64(i-from)/TXRate*1000)
			from = -1
		}
	}
	if len(runs) < 4 {
		t.Fatalf("elements: %v", runs)
	}
	for _, ms := range runs {
		if math.Abs(ms-61.4) > 8 {
			t.Errorf("elements of %.0f ms instead of 61 ms: %.0f", ms, runs)
		}
	}
}
