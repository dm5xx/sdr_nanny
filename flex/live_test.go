package flex

import (
	"math"
	"os"
	"testing"
	"time"

	"rx888flex/dsp"
)

// TestLive visits a real receiver: KIWI_LIVE=http://host:8073 go test ./flex -run TestLive -v
func TestLive(t *testing.T) {
	addr := os.Getenv("KIWI_LIVE")
	if addr == "" {
		t.Skip("KIWI_LIVE nennt keinen Empfänger")
	}
	l, err := ParseRemotes(addr)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{MaxSlices: 1})
	k := l[0]
	s.AddRemote(k)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { k.Run(stop); close(done) }()
	out := make([]float32, 480)
	db := make([]float32, 800)
	silent, sum, n := 0, 0.0, 0
	for i := range 50 * 25 {
		k.Listen(dsp.RxParams{Freq: 7.1e6, Mode: "LSB", Lo: -2900, Hi: -100}, 0)
		k.Spectrum(7.1e6, 200e3, db)
		k.Pull(out)
		time.Sleep(20 * time.Millisecond)
		if i > 50*12 {
			var e float64
			for _, v := range out {
				e += float64(v * v)
			}
			if e == 0 {
				silent++
			}
			sum, n = sum+e, n+len(out)
		}
	}
	state, level := k.State(), k.Level()
	k.mu.Lock()
	lo, hi, held := k.lo, k.hi, int(k.play.Held()*1000)
	k.mu.Unlock()
	t.Logf("%s | S-Meter %.1f dBm, Audio %.4f rms, %d stille Blöcke, Zeile %.0f..%.0f Hz, Mitte %.0f dBm, Vorrat %d ms",
		state, level, math.Sqrt(sum/float64(n)), silent, lo, hi, db[400], held)
	close(stop)
	<-done
	if sum == 0 || db[400] < -190 || lo > 7e6 || hi < 7.2e6 {
		t.Error("kein Ton oder kein Bild")
	}
}
