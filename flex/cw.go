package flex

import (
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func logf(f string, a ...any) { log.Printf(f, a...) }

// CW from the client, as a FlexRadio takes it: text on "cwx send", and single
// key edges with time stamps on the netcw stream (paddle or straight key at the
// operator's computer). Both end up on the transceiver's key line.

var morseCode = map[rune]string{
	'A': ".-", 'B': "-...", 'C': "-.-.", 'D': "-..", 'E': ".", 'F': "..-.", 'G': "--.", 'H': "....", 'I': "..", 'J': ".---",
	'K': "-.-", 'L': ".-..", 'M': "--", 'N': "-.", 'O': "---", 'P': ".--.", 'Q': "--.-", 'R': ".-.", 'S': "...", 'T': "-",
	'U': "..-", 'V': "...-", 'W': ".--", 'X': "-..-", 'Y': "-.--", 'Z': "--..",
	'0': "-----", '1': ".----", '2': "..---", '3': "...--", '4': "....-", '5': ".....", '6': "-....", '7': "--...", '8': "---..", '9': "----.",
	'.': ".-.-.-", ',': "--..--", '?': "..--..", '/': "-..-.", '=': "-...-", '*': "-...-", '+': ".-.-.", '-': "-....-", ':': "---...",
	'(': "-.--.", ')': "-.--.-", '\'': ".----.", '"': ".-..-.", '@': ".--.-.", '!': "-.-.--", ';': "-.-.-.", '_': "..--.-",
	'&': ".-...", '$': "...-.-", '#': "...-.-",
	'Ä': ".-.-", 'Ö': "---.", 'Ü': "..--", 'ß': "...--..",
}

const (
	cwLead    = 40 * time.Millisecond // evens out the network between paddle and radio
	cwMaxDown = 10 * time.Second      // a key held longer has lost its "up"
)

type cwEdge struct {
	at   time.Time
	down bool
}

type cwChar struct {
	c rune
	n int // index reported when it has been sent
}

type keyer struct {
	s *Server

	mu    sync.Mutex
	x     *session
	text  []cwChar
	edges []cwEdge
	next  int // index of the next character queued
	wpm   int
	hang  time.Duration
	gen   int // bumped by flush: whatever is being sent stops
	wake  chan struct{}

	cwClock

	manual atomic.Bool // the operator keyed; it is not for us to unkey
}

// cwClock is the time base of a netcw stream.
type cwClock struct {
	base   time.Time
	last   uint16
	acc    int64
	lastAt time.Time
	index  int64
}

// at is when an edge with these time stamps is due; false for one that has come before. idle: no other edge is waiting.
func (k *cwClock) at(now time.Time, m map[string]string, idle bool) (time.Time, bool) {
	at := now
	if ts, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(m["time"]), "0x"), 16, 16); err == nil {
		if i, err := strconv.ParseInt(m["index"], 10, 64); err == nil {
			if i <= k.index && k.index-i < 1000 {
				return at, false
			}
			k.index = i
		}
		t := uint16(ts)
		if k.lastAt.IsZero() || now.Sub(k.lastAt) > 2500*time.Millisecond && idle {
			k.base, k.last, k.acc = now.Add(cwLead), t, 0
		}
		k.acc += int64(int16(t - k.last))
		k.last = t
		at = k.base.Add(time.Duration(k.acc) * time.Millisecond)
		if d := at.Sub(now); d > time.Second || d < -time.Second { // the clocks have parted
			k.base = k.base.Add(cwLead - d)
			at = now.Add(cwLead)
		}
	}
	k.lastAt = now
	return at, true
}

func newKeyer(s *Server) *keyer {
	return &keyer{s: s, wpm: 20, hang: 500 * time.Millisecond, wake: make(chan struct{}, 1)}
}

func (k *keyer) kick() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// flush stops keying at once.
func (k *keyer) flush() {
	k.mu.Lock()
	k.text, k.edges = nil, nil
	k.gen++
	k.mu.Unlock()
	k.manual.Store(false)
	k.kick()
}

func (k *keyer) reset() { k.mu.Lock(); k.index, k.lastAt = 0, time.Time{}; k.mu.Unlock() }

// send queues text and returns the index of its first character.
func (k *keyer) send(x *session, text string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	first := k.next
	k.x = x
	for _, c := range strings.ToUpper(text) {
		k.text = append(k.text, cwChar{c, k.next})
		k.next++
	}
	k.kick()
	return first
}

func (k *keyer) erase(n int) {
	k.mu.Lock()
	k.text = k.text[:max(len(k.text)-n, 0)]
	k.mu.Unlock()
}

// edge takes "cw key 1 time=0x1234 index=7". Every edge comes several times. The caller holds Server.mu.
func (k *keyer) edge(x *session, down bool, m map[string]string) {
	if t := k.s.txTRX(); down && t != nil && t.swrLock > 0 { // the radio may still transmit, then nobody would ask key()
		return
	}
	now := time.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	k.x = x
	at, ok := k.at(now, m, len(k.edges) == 0)
	if !ok {
		return
	}
	if n := len(k.edges); n > 0 && at.Before(k.edges[n-1].at) {
		at = k.edges[n-1].at
	}
	k.edges = append(k.edges, cwEdge{at, down})
	k.kick()
}

// run is the keyer's own goroutine.
func (k *keyer) run() {
	var t *TRX     // whose key we hold
	keyed := false // we switched to transmit, so we switch back
	var idle time.Time
	up := func() {
		if t != nil {
			t.key(false)
		}
	}
	defer up()
	// ready makes the radio transmit and waits until it does.
	ready := func(x *session, gen int) bool {
		s := k.s
		s.mu.Lock()
		if !s.cwMode() {
			s.mu.Unlock()
			return false
		}
		t = s.txTRX()
		if s.txBy != x {
			if !s.key(x) {
				s.mu.Unlock()
				return false
			}
			keyed = true
		}
		s.mu.Unlock()
		for i := 0; i < 250 && !s.txOn.Load(); i++ {
			time.Sleep(2 * time.Millisecond)
		}
		return s.txOn.Load() && k.current(gen)
	}
	for {
		k.mu.Lock()
		gen, x, hang := k.gen, k.x, k.hang
		dit := time.Duration(float64(1200*time.Millisecond) / float64(k.wpm))
		var ch *cwChar
		var ed *cwEdge
		if len(k.edges) > 0 {
			ed = &k.edges[0]
		} else if len(k.text) > 0 {
			c := k.text[0]
			ch, k.text = &c, k.text[1:]
		}
		k.mu.Unlock()
		switch {
		case ed != nil:
			if ed.down && !k.s.txOn.Load() {
				w := time.Now()
				if !ready(x, gen) {
					k.drop(gen)
					continue
				}
				k.shift(time.Since(w)) // the whole rhythm waits for the transmitter
			}
			if !k.wait(k.firstAt(gen), gen) {
				up()
				continue
			}
			k.mu.Lock()
			if gen != k.gen || len(k.edges) == 0 {
				k.mu.Unlock()
				up()
				continue
			}
			down := k.edges[0].down
			k.edges = k.edges[1:]
			more := len(k.edges) > 0
			k.mu.Unlock()
			if t != nil {
				t.key(down)
			}
			idle = time.Now()
			if down && !more { // wait for the matching "up"
				for !k.pending(gen) && time.Since(idle) < cwMaxDown {
					k.pause(idle.Add(cwMaxDown), gen)
				}
				if !k.pending(gen) || !k.current(gen) { // held too long, or flushed
					up()
				}
			}
			continue
		case ch != nil:
			if !ready(x, gen) {
				k.drop(gen)
				k.s.mu.Lock()
				if k.s.sessions[x] {
					x.status("cwx sent=%d", k.end())
				}
				k.s.mu.Unlock()
				continue
			}
			at := time.Now()
			if idle.After(at) {
				at = idle // the gap after the previous character
			}
			ok := k.wait(at, gen)
			if code := morseCode[ch.c]; code == "" { // a space: 7 dits with the 3 already waited
				at = at.Add(4 * dit)
			} else {
				for _, e := range code {
					n := time.Duration(1)
					if e == '-' {
						n = 3
					}
					if !ok {
						break
					}
					t.key(true)
					at = at.Add(n * dit)
					ok = k.wait(at, gen)
					t.key(false)
					at = at.Add(dit)
					ok = ok && k.wait(at, gen)
				}
				at = at.Add(2 * dit)
			}
			idle = at
			if ok {
				k.s.mu.Lock()
				if k.s.sessions[x] {
					x.status("cwx sent=%d", ch.n)
				}
				k.s.mu.Unlock()
			}
			continue
		}
		// nothing to send
		if keyed {
			if d := time.Until(idle.Add(hang)); d > 0 {
				k.pause(time.Now().Add(d), gen)
				select {
				case <-k.s.stop:
					return
				default:
				}
				continue
			}
			keyed = false
			k.s.mu.Lock()
			if k.s.txBy == x && !k.busy() && !k.manual.Load() {
				k.s.unkey()
			}
			k.s.mu.Unlock()
			continue
		}
		up()
		select {
		case <-k.wake:
		case <-k.s.stop:
			return
		}
	}
}

func (k *keyer) current(gen int) bool { k.mu.Lock(); defer k.mu.Unlock(); return gen == k.gen }
func (k *keyer) busy() bool           { k.mu.Lock(); defer k.mu.Unlock(); return len(k.edges)+len(k.text) > 0 }
func (k *keyer) end() int             { k.mu.Lock(); defer k.mu.Unlock(); return max(k.next-1, 0) }

// pending: there is another edge, or everything was called off.
func (k *keyer) pending(gen int) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return gen != k.gen || len(k.edges) > 0
}

func (k *keyer) drop(gen int) {
	k.mu.Lock()
	if gen == k.gen {
		k.text, k.edges = nil, nil
	}
	k.mu.Unlock()
}

func (k *keyer) shift(d time.Duration) {
	k.mu.Lock()
	for i := range k.edges {
		k.edges[i].at = k.edges[i].at.Add(d)
	}
	k.base = k.base.Add(d)
	k.mu.Unlock()
}

func (k *keyer) firstAt(gen int) time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	if gen != k.gen || len(k.edges) == 0 {
		return time.Time{}
	}
	return k.edges[0].at
}

// wait sleeps until t; false if sending was called off meanwhile.
func (k *keyer) wait(t time.Time, gen int) bool {
	for k.current(gen) {
		d := time.Until(t)
		if d <= 0 {
			return true
		}
		time.Sleep(min(d, 20*time.Millisecond))
	}
	return false
}

// pause sleeps until t or until something happens.
func (k *keyer) pause(t time.Time, gen int) {
	tm := time.NewTimer(time.Until(t))
	defer tm.Stop()
	select {
	case <-tm.C:
	case <-k.wake:
	case <-k.s.stop:
	}
}

// cwx handles the text keyer's commands; the caller holds Server.mu.
func (x *session) cwx(f []string) (code int, body string, after []func()) {
	k := x.s.cw
	arg := func(i int) string {
		if i < len(f) {
			return f[i]
		}
		return ""
	}
	n, err := strconv.Atoi(arg(2))
	switch arg(1) {
	case "send":
		t := strings.Trim(arg(2), "\"")
		t = strings.NewReplacer("\x7f", " ", "\x1e", "\"").Replace(t)
		l := x.s.txSlice()
		if l == nil || l.sess != x || l.p.Mode != "CW" || l.trx == nil || !l.trx.TX || !l.trx.up || !l.trx.rig.Key(false) {
			return errReadOnly, "", nil
		}
		if t == "" || len(t) > 1000 {
			return errBadValue, "", nil
		}
		return 0, strconv.Itoa(k.send(x, t)) + "," + arg(3), nil
	case "wpm":
		if err != nil {
			return errBadValue, "", nil
		}
		k.setWPM(n)
		after = append(after, x.cwStatus)
	case "delay":
		if err == nil {
			k.setHang(n)
			after = append(after, x.cwStatus)
		}
	case "erase":
		if err == nil && n > 0 {
			k.erase(n)
		}
	case "clear":
		k.flush()
	case "macro":
		if arg(2) != "save" {
			return errReadOnly, "", nil // the client expands its macros itself
		}
	}
	return
}

func (k *keyer) setWPM(n int) { k.mu.Lock(); k.wpm = min(max(n, 5), 60); k.mu.Unlock() }
func (k *keyer) setHang(n int) {
	k.mu.Lock()
	k.hang = time.Duration(min(max(n, 50), 2000)) * time.Millisecond
	k.mu.Unlock()
}

func (x *session) cwStatus() {
	k := x.s.cw
	k.mu.Lock()
	w, h := k.wpm, k.hang/time.Millisecond
	k.mu.Unlock()
	x.status("cwx wpm=%d break_in_delay=%d qsk_enabled=0", w, h)
	x.transmit()
}

// cw handles "cw key|ptt|wpm|…"; the caller holds Server.mu.
func (x *session) cwCmd(f []string) (code int, after []func()) {
	s := x.s
	if len(f) < 3 {
		return
	}
	v := f[2]
	if v == "immediate" && len(f) > 3 {
		v = f[3]
	}
	n, ok := num(v)
	switch f[1] {
	case "key":
		l := s.txSlice()
		if l == nil || l.sess != x || l.p.Mode != "CW" || l.trx == nil || !l.trx.TX || !l.trx.up {
			return errReadOnly, nil
		}
		s.cw.edge(x, v == "1", kv(f[3:]))
	case "ptt":
		if v == "1" {
			if s.txBy != x && !s.key(x) {
				return errReadOnly, []func(){x.interlock}
			}
			s.cw.manual.Store(true)
		} else if s.txBy == x {
			// The last elements may still be on their way through the keyer.
			tail := s.tail
			go func() {
				for i := 0; i < 100 && s.cw.busy(); i++ {
					time.Sleep(10 * time.Millisecond)
				}
				time.Sleep(cwLead)
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.tail == tail {
					s.unkey()
				}
			}()
		}
	case "pitch":
		if ok && n >= 100 && n <= 6000 {
			x.pitch = n
			for _, l := range s.slices {
				if l.sess == x {
					l.p.Pitch = n
					l.apply()
				}
			}
		}
		after = append(after, x.transmit)
	case "wpm":
		if ok {
			s.cw.setWPM(int(n))
		}
		after = append(after, x.cwStatus)
	case "break_in_delay":
		if ok {
			s.cw.setHang(int(n))
		}
		after = append(after, x.cwStatus)
	default: // sidetone, iambic, break-in: the keyer is ours and has none of them
		after = append(after, x.transmit)
	}
	return
}
