package rig

import (
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"time"

	"rx888flex/flex"
)

// What decides where and how wide the FTDX10 transmits, besides VFO-A and the mode.

// asideAsks are split, the VFO that transmits, and the clarifier (CAT Operation Reference Manual: ST, FT, IF).
var asideAsks = []string{"ST", "FT", "IF"}

const told = -1 // in FTDX10.mute: it has answered this question before

// lookAside finds out whether the radio would transmit elsewhere than on VFO-A. A radio that has
// never told is not kept from transmitting, but the user is told; one that has told before and does
// not now is refused. Run asks at the start of a session, so that a silent one is known before the first press.
func (r *FTDX10) lookAside(p io.ReadWriter) error {
	if r.mute == nil {
		r.mute = map[string]int{}
	}
	why, silent := "", false
	for _, c := range asideAsks {
		if r.mute[c] >= 2 { // never answered
			silent = true
			continue
		}
		a, err := ask(p, c, true)
		if err == nil && a == "" { // "?" is also what a busy radio says
			time.Sleep(30 * time.Millisecond)
			a, err = ask(p, c, true)
		}
		if err != nil && !errors.Is(err, errNoAnswer) {
			return err
		}
		w, ok := asideOf(c, a)
		if err != nil || !ok {
			if r.mute[c] == told {
				if why == "" {
					why = "Das Gerät sagt gerade nicht, ob SPLIT oder TX CLAR an ist – Senden gesperrt, bis es antwortet"
				}
				continue
			}
			if err != nil { // only silence costs time, "?" may be asked again
				r.mute[c]++
			}
			silent = true
			continue
		}
		r.mute[c] = told
		if why == "" {
			why = w
		}
	}
	r.mu.Lock()
	if why != "" && why != r.aside {
		log.Printf("[ftdx10] %s", why)
	}
	r.aside, r.noAside = why, silent
	r.mu.Unlock()
	return nil
}

func (r *FTDX10) isAside() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.aside != "" }

// Aside tells that the radio, keyed by its operator, transmits somewhere else than on the dial.
func (r *FTDX10) Aside() bool { return r.isAside() }

// asideOf reads one answer; "" is fine, false not an answer.
func asideOf(cmd, a string) (why string, ok bool) {
	const no = " – Senden gesperrt, bitte am Gerät ausschalten"
	switch cmd {
	case "ST":
		if len(a) != 1 || a[0] < '0' || a[0] > '2' {
			return "", false
		}
		if a != "0" {
			return "SPLIT ist am Gerät an" + no + " (Split geht in AetherSDR mit einem zweiten Slice)", true
		}
	case "FT":
		if a != "0" && a != "1" {
			return "", false
		}
		if a == "1" {
			return "Das Gerät sendet mit VFO-B – Senden gesperrt, bitte am Gerät auf VFO-A stellen", true
		}
	case "IF": // memory channel 3, frequency 9, clarifier sign and 4 digits, RX CLAR, TX CLAR, mode, ...
		if len(a) != 25 {
			return "", false
		}
		off, err := strconv.Atoi(a[12:17])
		if err != nil || a[18] != '0' && a[18] != '1' {
			return "", false
		}
		if a[18] == '1' && off != 0 {
			return fmt.Sprintf("TX CLAR ist am Gerät an (%+d Hz)", off) + no + " (dafür gibt es XIT in AetherSDR)", true
		}
	}
	return "", true
}

// ready tells whether the radio would transmit where the slice is, see inPlace.
func (r *FTDX10) ready(p io.ReadWriter, until time.Time, ptt bool) (ok, again bool, err error) {
	if err = r.lookAside(p); err != nil {
		return false, false, err
	}
	if r.isAside() {
		return false, false, nil
	}
	return r.inPlace(p, until, ptt)
}

// The transmit filter is a menu setting for each kind of mode, one of five pairs (menu TX BPF SEL).
var (
	bpfPairs = [][2]int{{50, 3050}, {100, 2900}, {200, 2800}, {300, 2700}, {400, 2600}}
	bpfItems = map[string]string{"LSB": "010112", "USB": "010112", "AM": "010212", "SAM": "010212", "DIGL": "010414", "DIGU": "010414"}
)

// txBPF is guarded by FTDX10.mu.
type txBPF struct {
	item  string // the menu item of the present mode, "" = it has none
	known bool   // at is what the radio has
	at    int    // index in bpfPairs
	want  bool   // at has to be written
	miss  int    // questions in a row without an answer
	turn  int
}

// YaesuControls are the controls of the FTDX10; the filter only in SSB, AM and digital modes.
var YaesuControls = append(append([]string(nil), ControlNames...), flex.FilterLow, flex.FilterHigh)

func (r *FTDX10) Controls() map[string]int {
	m := r.controls.Controls()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bpf.known {
		if m == nil {
			m = map[string]int{}
		}
		m[flex.FilterLow], m[flex.FilterHigh] = bpfPairs[r.bpf.at][0], bpfPairs[r.bpf.at][1]
	}
	return m
}

func (r *FTDX10) SetControl(name string, v int) {
	edge := 0
	switch name {
	case flex.FilterHigh:
		edge = 1
	case flex.FilterLow:
	default:
		r.controls.SetControl(name, v)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := &r.bpf; b.known {
		if at := nextPair(b.at, edge, v); at != b.at {
			b.at, b.want = at, true
		}
	}
}

// nextPair is the pair for an edge moved to hz: the nearest one, but never the present one, or
// the small steps of AetherSDR would not get anywhere.
func nextPair(at, edge, hz int) int {
	now := bpfPairs[at][edge]
	if hz == now {
		return at
	}
	best, dist := at, 1<<30
	for i, p := range bpfPairs {
		if (p[edge] > now) != (hz > now) || p[edge] == now {
			continue
		}
		if d := max(p[edge]-hz, hz-p[edge]); d < dist {
			best, dist = i, d
		}
	}
	return best
}

func (r *FTDX10) Effect(name string) string {
	if name == flex.FilterLow {
		return "Sendefilter am Gerät (Menü TX BPF SEL), getrennt für SSB, AM und Digimodes: 50–3050, 100–2900, 200–2800, 300–2700 oder 400–2600 Hz; beide Grenzen ändern sich gemeinsam"
	}
	return r.controls.Effect(name)
}

// tickBPF writes the filter the user has chosen or reads it, only while nothing transmits.
func (r *FTDX10) tickBPF(p io.ReadWriter) error {
	r.mu.Lock()
	b := &r.bpf
	if item := bpfItems[r.mode]; item != b.item {
		*b = txBPF{item: item}
	}
	item, at, want := b.item, b.at, b.want
	b.want = false
	b.turn++
	idle := item == "" || !want && (b.miss >= 3 || b.known && b.turn%5 != 0)
	r.mu.Unlock()
	if idle {
		return nil
	}
	if want {
		_, err := ask(p, "EX"+item+strconv.Itoa(at), false)
		return err
	}
	a, err := ask(p, "EX"+item, true)
	if err != nil && !errors.Is(err, errNoAnswer) {
		return err
	}
	v, e := strconv.Atoi(a)
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case b.want: // moved meanwhile
	case err != nil || e != nil || v < 0 || v >= len(bpfPairs):
		if b.miss++; b.miss >= 3 {
			b.known = false
		}
	default:
		b.known, b.at, b.miss = true, v, 0
	}
	return nil
}
