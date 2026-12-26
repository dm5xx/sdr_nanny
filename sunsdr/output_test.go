package sunsdr

import (
	"testing"
	"time"
)

func TestOutput(t *testing.T) {
	r := New("")
	now := time.Now()
	r.report(128, now)
	if _, ok := r.output(now); ok {
		t.Fatal("a reading while receiving")
	}
	r.tx.Store(true)
	if w, ok := r.output(now.Add(time.Second)); !ok || w != 20 {
		t.Fatalf("%v W, %v", w, ok)
	}
	if w, ok := r.output(now.Add(stale + time.Second)); !ok || w != 0 {
		t.Fatalf("the radio has fallen silent: %v W, %v", w, ok)
	}
	r.now.Store(-1)
	if _, ok := r.output(now); ok {
		t.Fatal("a reading before the first report")
	}
}
