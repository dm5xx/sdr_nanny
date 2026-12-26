package sunsdr

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Receives for 20 s from a real radio, never transmits:
// SDR_NANNY_SUNSDR=address:command port:data port
func TestLive(t *testing.T) {
	a := strings.Split(os.Getenv("SDR_NANNY_SUNSDR"), ":")
	if len(a) != 3 || net.ParseIP(a[0]) == nil {
		t.Skip("SDR_NANNY_SUNSDR is not set")
	}
	r := New(a[0])
	r.Ctrl, _ = strconv.Atoi(a[1])
	r.Stream, _ = strconv.Atoi(a[2])
	stop, done := make(chan struct{}), make(chan struct{})
	up := make(chan struct{}, 10)
	var n, calls, silent int
	var first, last time.Time
	var pause time.Duration
	go func() {
		defer close(done)
		r.Run(func(x []int16) {
			now := time.Now()
			if calls++; calls == 1 {
				first = now
			} else {
				pause = max(pause, now.Sub(last))
			}
			last = now
			n += len(x)
			for _, v := range x {
				if v != 0 {
					return
				}
			}
			silent++ // lost packets are replaced by silence
		}, func(on bool) {
			if on {
				up <- struct{}{}
			}
		}, stop)
	}()
	select {
	case <-up:
		time.Sleep(20 * time.Second)
	case <-time.After(15 * time.Second):
		t.Error("no connection")
	}
	r.mu.Lock()
	state := r.state
	r.mu.Unlock()
	close(stop)
	<-done
	t.Log(state)
	if calls == 0 {
		t.Fatal("no samples")
	}
	t.Logf("%.4f of the nominal rate, %d of %d packets silent, longest pause %v, connections %d", float64(n)/last.Sub(first).Seconds()/Out,
		silent, calls, pause, len(up)+1)
}
