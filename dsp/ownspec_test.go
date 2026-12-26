package dsp

import (
	"math"
	"sync"
	"testing"
	"time"
)

func TestOwnSpec(t *testing.T) {
	const fs, tone, c, span = 39062.5, 1500.0, 5000.0, 100e3
	o := NewOwnSpec(fs)
	out := make([]float32, 1000)
	x := make([]complex64, ownN+100)
	for i := range x {
		s, k := math.Sincos(2 * math.Pi * tone * float64(i) / fs)
		x[i] = complex(float32(k/2), float32(s/2))
	}
	o.Write(x[:200])
	if o.Render(c, span, out) {
		t.Fatal("a spectrum of next to nothing")
	}
	o.Write(x[200:])
	if !o.Render(c, span, out) {
		t.Fatal("no spectrum")
	}
	at := 0
	for i, v := range out {
		if v > out[at] {
			at = i
		}
	}
	if hz := c - span/2 + (float64(at)+.5)*span/1000; math.Abs(hz-tone) > 100 || math.Abs(float64(out[at])+6) > 1 {
		t.Fatalf("%.1f dB at %.0f Hz", out[at], hz)
	}
	if out[0] > -190 || out[999] > -190 {
		t.Fatalf("something outside the bandwidth: %v, %v", out[0], out[999])
	}
	if o.Reset(); o.Render(c, span, out) {
		t.Fatal("the last transmission is still there")
	}
}

func TestOwnSpecAge(t *testing.T) {
	o := NewOwnSpec(39062.5)
	out := make([]float32, 100)
	o.Write(make([]complex64, ownN))
	if !o.Render(0, 1e4, out) {
		t.Fatal("no spectrum")
	}
	time.Sleep(ownStale + 50*time.Millisecond)
	if o.Render(0, 1e4, out) {
		t.Fatal("a transmission that has broken off is still shown")
	}
}

// The transmit loop writes: it has a packet to answer every 5 ms and must not queue behind the panadapters.
func TestOwnSpecWriteDoesNotWait(t *testing.T) {
	o := NewOwnSpec(39062.5)
	o.Write(make([]complex64, ownN))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := make([]float32, 8192)
			for {
				select {
				case <-stop:
					return
				default:
					o.Render(0, 3e5, out)
				}
			}
		}()
	}
	x := make([]complex64, 200)
	var sum time.Duration
	const n = 100
	for range n {
		time.Sleep(5 * time.Millisecond)
		at := time.Now()
		o.Write(x)
		sum += time.Since(at)
	}
	close(stop)
	wg.Wait()
	t.Logf("a write takes %v on average", sum/n)
	if sum/n > 500*time.Microsecond {
		t.Fatalf("writing waits %v on average for the display", sum/n)
	}
}
