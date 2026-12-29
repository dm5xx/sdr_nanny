package rig

import (
	"strings"
	"testing"
	"time"
)

func TestFTDX10Aside(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", st: "1"}
	r, wait, events := startYaesu(t, f)
	hint := func() string { return strings.Join(r.Hints(), "|") }
	r.PTT(true)
	wait("Ablehnung gemeldet", func() bool { e := events(); return e[len(e)-1] == "false" })
	if !strings.Contains(hint(), "SPLIT ist") {
		t.Fatal(hint())
	}
	f.with(func() { f.st = "" })
	wait("Hinweis weg", func() bool { return hint() == "" })
	f.with(func() { f.st = "1" })
	r.AntennaTuner(true) // it transmits, too
	wait("Tuner abgelehnt", func() bool { return hint() != "" })
	f.with(func() { f.st, f.clar = "", "+000001" }) // the clarifier is on, but at 0
	if len(f.log) != 0 {
		t.Fatal(f.log)
	}
	wait("wieder frei", func() bool { return hint() == "" })
	r.PTT(true)
	wait("sendet", func() bool { return len(f.keyed()) == 1 })
}

// A radio that has told once and is too busy to tell now is no reason to transmit.
func TestFTDX10AsideStays(t *testing.T) {
	for _, no := range []string{"?", "-"} {
		t.Run(no, func(t *testing.T) {
			f := &fakeYaesu{hz: 7100000, mode: "1", st: "1"}
			r, wait, events := startYaesu(t, f)
			for i := range 4 {
				n := len(events())
				r.PTT(true)
				wait("Ablehnung gemeldet", func() bool { return len(events()) > n })
				f.with(func() { f.st = no })
				if l := f.keyed(); len(l) > 0 {
					t.Fatal(i, l)
				}
			}
			f.with(func() { f.st = "0" })
			wait("wieder frei", func() bool { return len(r.Hints()) == 0 })
			r.PTT(true)
			wait("sendet", func() bool { return len(f.keyed()) == 1 })
		})
	}
}

// A radio that does not tell may transmit as before, in time, and the user is told.
func TestFTDX10AsideUnknown(t *testing.T) {
	for _, no := range []string{"?", "-"} {
		t.Run(no, func(t *testing.T) {
			f := &fakeYaesu{hz: 7100000, mode: "1", st: no, ft: no, clar: no}
			r, wait, events := startYaesu(t, f)
			for i := range 3 {
				r.PTT(true)
				began := time.Now()
				wait("sendet", func() bool { return len(f.keyed()) == i+1 })
				if d := time.Since(began); d > 700*time.Millisecond {
					t.Error("langsam:", i, d)
				}
				r.PTT(false)
				wait("Empfang", func() bool { e := events(); return e[len(e)-1] == "false" })
			}
			if h := strings.Join(r.Hints(), "|"); !strings.Contains(h, "verrät nicht") {
				t.Error(h)
			}
			if f.ids != 1 {
				t.Error("Verbindung verloren")
			}
		})
	}
}

// A radio that is busy while the session starts is asked again: "?" costs no time.
func TestFTDX10AsideBusyStart(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", st: "?"}
	r, wait, events := startYaesu(t, f)
	wait("Hinweis", func() bool { return strings.Contains(strings.Join(r.Hints(), "|"), "verrät nicht") })
	time.Sleep(time.Second) // the questions at the start are over
	f.with(func() { f.st = "1" })
	n := len(events())
	r.PTT(true)
	wait("Ablehnung gemeldet", func() bool { return len(events()) > n })
	if l := f.keyed(); len(l) > 0 {
		t.Fatal(l)
	}
}

func TestAsideOf(t *testing.T) {
	for _, c := range []struct {
		cmd, a   string
		free, ok bool
	}{{"ST", "0", true, true}, {"ST", "2", false, true}, {"ST", "", true, false}, {"FT", "0", true, true}, {"FT", "1", false, true}, {"FT", "x", true, false},
		{"IF", "001007100000+0120102000000", true, false}, {"IF", "001007100000+012010200000", true, true}, {"IF", "001007100000-012001200000", false, true}, {"IF", "001007100000+000001200000", true, true}} {
		if why, ok := asideOf(c.cmd, c.a); ok != c.ok || (why == "") != c.free {
			t.Errorf("%+v: %q %v", c, why, ok)
		}
	}
}

func TestFTDX10Filter(t *testing.T) {
	f := &fakeYaesu{hz: 7100000, mode: "1", ex: map[string]string{"010112": "1", "010414": "0"}}
	r, wait, _ := startYaesu(t, f)
	is := func(lo, hi int) func() bool {
		return func() bool { c := r.Controls(); return c["filter_low"] == lo && c["filter_high"] == hi }
	}
	wait("gelesen", is(100, 2900))
	r.SetControl("filter_low", 150) // one step in AetherSDR
	if !is(200, 2800)() {
		t.Error(r.Controls())
	}
	wait("geschrieben", func() (ok bool) { f.with(func() { ok = f.ex["010112"] == "2" }); return })
	r.Follow(7100000, "DIGU")
	wait("Menü der Digimodes", is(50, 3050))
	r.SetControl("filter_high", 2700)
	wait("geschrieben", func() (ok bool) { f.with(func() { ok = f.ex["010414"] == "3" && f.ex["010112"] == "2" }); return })
	f.with(func() { f.ex["010414"] = "4" })
	wait("am Gerät verstellt", is(400, 2600))
	r.PTT(true)
	wait("sendet", func() bool { return len(f.keyed()) == 1 })
	r.SetControl("filter_low", 50)
	time.Sleep(500 * time.Millisecond)
	f.with(func() {
		if f.ex["010414"] != "4" {
			t.Error("beim Senden verstellt")
		}
	})
	r.PTT(false)
	wait("danach", func() (ok bool) { f.with(func() { ok = f.ex["010414"] == "0" }); return })
	r.Follow(7100000, "CW")
	wait("keiner in CW", func() bool { _, has := r.Controls()["filter_low"]; return !has })
}

func TestNextPair(t *testing.T) {
	for _, c := range [][4]int{{0, 0, 100, 1}, {1, 0, 150, 2}, {1, 0, 50, 0}, {0, 0, 0, 0}, {4, 0, 450, 4}, {1, 1, 2950, 0}, {1, 1, 2850, 2}, {0, 1, 2600, 4}, {0, 0, 310, 3}, {2, 0, 200, 2}} {
		if at := nextPair(c[0], c[1], c[2]); at != c[3] {
			t.Errorf("%v: %d", c, at)
		}
	}
}
