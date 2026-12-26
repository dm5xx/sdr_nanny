package flex

import (
	"sync"
	"testing"
	"time"
)

func swrServer(limit float64) (*Server, *session, *TRX, *levelRig) {
	s, x, t, r := levelServer(100, -20, 1.5)
	s.cfg.SWRLimit = limit
	onAir(s, x, t, true)
	return s, x, t, r
}

func ticks(s *Server, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for range n {
		s.tickSWR()
	}
}

func press(s *Server, x *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key(x)
}

func TestSWRLock(t *testing.T) {
	s, x, trx, r := swrServer(3)
	r.swr = 3
	ticks(s, 10)
	r.swr = 5
	ticks(s, 2)
	r.swr = 2
	ticks(s, 1) // a glitch
	r.swr = 5
	ticks(s, 2)
	if !r.key || trx.swrLock != 0 {
		t.Fatal("zu früh abgeschaltet")
	}
	r.swr = 0 // a pause in speech
	ticks(s, 1)
	r.swr = 5
	ticks(s, 1)
	if r.key || trx.swrLock != 5 {
		t.Fatalf("sendet weiter: %v, %v", r.key, trx.swrLock)
	}
	trx.Keyed(false)
	if press(s, x) || r.key {
		t.Fatal("gesperrt, sendet aber")
	}
	clear(s.slices)
	if s.Info().TRX[0].Locked == "" || s.Unlock("Y") || !s.Unlock("X") || s.Unlock("X") || s.Info().TRX[0].Locked != "" {
		t.Fatal("Freigabe")
	}
	s.slices[0] = &slice{sess: x, trx: trx, tx: true}
	if !press(s, x) {
		t.Fatal("freigegeben, sendet aber nicht")
	}
}

func TestSWRNoLock(t *testing.T) {
	s, _, trx, r := swrServer(0) // switched off
	r.swr = 9
	ticks(s, 20)
	if !r.key || trx.swrLock != 0 {
		t.Error("abgeschaltet trotz Grenze 0")
	}
	s, _, trx, r = swrServer(3)
	r.swr, s.atuOf = 9, &atuRun{trx}
	ticks(s, 20)
	if !r.key || trx.swrLock != 0 {
		t.Error("beim Abstimmen abgeschaltet")
	}
	s, x, trx, r := swrServer(3)
	r.swr = 9
	ticks(s, 2)
	trx.Keyed(false)
	press(s, x)
	s.txOn.Store(true)
	ticks(s, 2) // counted anew for each transmission
	if !r.key || trx.swrLock != 0 {
		t.Error("über zwei Sendungen gezählt")
	}
}

// One high value that the radio does not renew, for example because an answer got lost.
func TestSWRFrozen(t *testing.T) {
	s, _, trx, r := swrServer(3)
	r.swr, r.frozen = 99, true
	ticks(s, 20)
	if trx.swrLock != 0 {
		t.Error("derselbe Messwert mehrfach gezählt")
	}
}

func TestLevelLocks(t *testing.T) {
	s, x, trx, r := levelServer(100, -8, 9)
	s.cfg.SWRLimit = 3
	s.Level("X", true)
	onAir(s, x, trx, true)
	play(s, trx, .5, 30*time.Second)
	if r.key || trx.swrLock != 9 || s.level != nil || trx.level.Done != 0 {
		t.Errorf("getastet %v, gesperrt %v", r.key, trx.swrLock)
	}
}

type paddleRig struct {
	testRig
	mu   sync.Mutex
	down bool
	n    int
}

func (r *paddleRig) Key(down bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if down && !r.down {
		r.n++
	}
	r.down = down
	return true
}
func (r *paddleRig) Output() (float64, float64, time.Time, bool) { return 50, 9, time.Now(), true }
func (r *paddleRig) state() (bool, int)                          { r.mu.Lock(); defer r.mu.Unlock(); return r.down, r.n }

// With break-in the radio goes on transmitting as long as the key line is worked, and never reports receive.
func TestSWRLockPaddle(t *testing.T) {
	s, x, trx, _, _ := tuneServer("CW")
	s.cfg.SWRLimit = 3
	r := &paddleRig{}
	trx.rig = r
	go s.cw.run()
	defer close(s.stop)
	edge := func(down bool) {
		s.mu.Lock()
		s.cw.edge(x, down, map[string]string{})
		s.mu.Unlock()
	}
	edge(true)
	time.Sleep(50 * time.Millisecond)
	trx.Keyed(true)
	time.Sleep(50 * time.Millisecond)
	if down, _ := r.state(); !down {
		t.Fatal("Taste nicht gedrückt")
	}
	for range swrReadings {
		time.Sleep(20 * time.Millisecond)
		ticks(s, 1)
	}
	time.Sleep(50 * time.Millisecond)
	down, before := r.state()
	if down || trx.swrLock == 0 {
		t.Fatalf("gesperrt mit %v, Taste noch gedrückt: %v", trx.swrLock, down)
	}
	for i := range 10 {
		edge(i%2 == 0)
		time.Sleep(20 * time.Millisecond)
	}
	if down, n := r.state(); down || n != before {
		t.Errorf("%d Zeichen trotz Sperre, Taste %v", n-before, down)
	}
}
