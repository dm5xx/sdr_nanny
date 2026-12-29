// Package rig drives a transceiver that follows the transmit slice.
package rig

import (
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"rx888flex/flex"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Yaesu mode characters of the MD0 command and their SmartSDR names.
var toYaesu = map[string]byte{"LSB": '1', "USB": '2', "CW": '3', "CWL": '7', "FM": '4', "NFM": 'B', "DFM": 'A',
	"AM": '5', "SAM": '5', "RTTY": '6', "DIGL": '8', "DIGU": 'C'}
var fromYaesu = map[byte]string{'1': "LSB", '2': "USB", '3': "CW", '7': "CWL", '4': "FM", 'B': "NFM", 'A': "DFM",
	'5': "AM", 'D': "AM", '6': "RTTY", '9': "RTTY", '8': "DIGL", 'C': "DIGU", 'E': "DIGU"}

// FTDX10 speaks Yaesu CAT (FA, MD0, TX) on the radio's enhanced COM port.
type FTDX10 struct {
	Port    string
	Baud    int
	TXLimit time.Duration // longest single transmission
	CWPort  string        // the "Standard COM Port": its DTR line is the CW key
	WantUSB bool          // the PC microphone needs the USB modulation input
	// Changed reports a frequency or mode set at the radio itself.
	Changed func(hz float64, mode string)
	// Keyed reports the radio going to transmit or back, whoever keyed it.
	Keyed func(on bool)

	controls

	mu       sync.Mutex
	wantHz   float64 // 0 = nothing to send
	wantMode string
	goalHz   float64 // the slice's frequency and mode, wherever the radio is
	goalMode string
	key      bool // we want the radio keyed
	keyGen   int  // counts key requests
	online   bool
	tx       bool
	hz       float64
	mode     string
	wake     chan struct{}
	open     func(string, int) (io.ReadWriteCloser, error)
	watts    int
	wantW    int
	hints    []string
	atu      int  // antenna tuner: 1 start, 2 off, 0 nothing to do
	undone   bool // a start was taken back before it went out
	after    leave
	tuning   bool // only Run: the antenna tuner was started and its end not seen yet
	out      output
	noMeter  bool // it did not answer in the last transmission
	noALC    int  // only Run: times in a row it did not tell its ALC
	bpf      txBPF
	aside    string         // why it would transmit beside its dial, for the user
	noAside  bool           // it does not tell
	mute     map[string]int // only Run: questions of aside in a row without an answer
	owed     bool           // only Run: we keyed and the radio has not been seen on receive since

	kmu  sync.Mutex
	line keyLine
	down bool
}

// keyLine is the modem line that keys CW.
type keyLine interface {
	Set(down bool) error
	Close() error
}

func (r *FTDX10) kick() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Follow sets the radio to a frequency and mode; it returns at once.
func (r *FTDX10) Follow(hz float64, mode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	hz = float64(int64(hz + .5))
	r.goalHz, r.goalMode = hz, mode
	if !r.online || hz < 30e3 || hz > 75e6 {
		return
	}
	// The latest wish counts, also when it is to stay where the radio is.
	if hz != r.hz {
		r.wantHz = hz
	} else {
		r.wantHz = 0
	}
	if _, ok := toYaesu[mode]; ok {
		if r.wantMode = mode; mode == r.mode || mode == "SAM" && r.mode == "AM" {
			r.wantMode = ""
		}
	}
	if r.wantHz != 0 || r.wantMode != "" {
		r.kick()
	}
}

// PTT keys or unkeys the radio. Keying fails when the radio is away or would
// transmit on another frequency than the slice.
func (r *FTDX10) PTT(on bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on && (!r.online || r.goalHz < 30e3 || r.goalHz > 75e6) {
		return false
	}
	if on && !r.key {
		r.keyGen++
	}
	r.key = on
	r.kick()
	return true
}

// Key sets the CW key; false means there is no key line.
func (r *FTDX10) Key(down bool) bool {
	r.kmu.Lock()
	defer r.kmu.Unlock()
	if r.line == nil {
		return false
	}
	if down == r.down {
		return true
	}
	r.down = down
	return r.line.Set(down) == nil
}

// Power is the RF power set at the radio, in watts; 0 = unknown.
func (r *FTDX10) Power() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wantW != 0 { // on its way
		return r.wantW
	}
	return r.watts
}

// PowerAfter is written when the session ends, behind "receive".
func (r *FTDX10) PowerAfter(w int) { r.mu.Lock(); r.after.after(w, r.wantW); r.mu.Unlock() }

func (r *FTDX10) SetPower(w int) {
	r.mu.Lock()
	r.wantW = min(max(w, 5), 100)
	r.after.wish(r.wantW)
	r.mu.Unlock()
	r.kick()
}

// AntennaTuner works the tuner like the TUNE button at the radio.
func (r *FTDX10) AntennaTuner(start bool) {
	r.mu.Lock()
	r.undone = !start && (r.undone || r.atu == 1)
	if r.atu = 2; start {
		r.atu = 1
	}
	r.mu.Unlock()
	r.kick()
}

// CAT commands of the controls, CAT Operation Reference Manual: MG, PL and ML1 000 to 100,
// PR0 1 = off 2 = on, ML0 000 or 001.
var yaesuControls = map[string]string{flex.MicLevel: "MG", flex.Proc: "PR0", flex.ProcLevel: "PL", flex.Monitor: "ML0", flex.MonLevel: "ML1"}

// settle is what the radio gets for its relays and its power amplifier, whatever it answers:
// after a new frequency before it transmits, after a transmission before its power is changed.
const settle = 150 * time.Millisecond

var errNoAnswer = errors.New("keine Antwort")

func (r *FTDX10) tickControls(p io.ReadWriter) error {
	return r.tick(func(name string, v int) error {
		s := fmt.Sprintf("%s%03d", yaesuControls[name], v)
		switch name {
		case flex.Proc:
			s = fmt.Sprintf("PR0%d", v+1)
		case flex.ProcLevel:
			s = fmt.Sprintf("PL%03d", procPercent(v))
		}
		_, err := ask(p, s, false)
		return err
	}, func(name string) (int, bool, error) {
		a, err := ask(p, yaesuControls[name], true)
		if errors.Is(err, errNoAnswer) {
			return 0, false, nil // a dead link shows at the next question for the frequency
		}
		if err != nil {
			return 0, false, err
		}
		v, e := strconv.Atoi(a)
		switch name {
		case flex.Proc:
			v--
		case flex.ProcLevel:
			v = procStep(v)
		}
		return v, e == nil, nil
	})
}

// Hints are menu settings that keep something from working.
func (r *FTDX10) Hints() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := append([]string(nil), r.hints...)
	if r.aside != "" {
		h = append(h, r.aside)
	}
	if r.noAside {
		h = append(h, "Das Gerät verrät nicht, ob SPLIT oder TX CLAR an ist – vor dem Senden selbst prüfen, dass beides aus ist")
	}
	if r.noMeter {
		h = append(h, noMeterHint)
	}
	return h
}

// check reads the menu settings that matter; it changes none.
func (r *FTDX10) check(p io.ReadWriter) {
	var h []string
	is := func(item string) string { v, _ := ask(p, "EX"+item, true); return v }
	if r.WantUSB {
		if is("010113") == "0" {
			h = append(h, "Nur für SSB mit dem PC-Mikrofon, nicht für FT8: SSB MOD SOURCE steht auf MIC – auf REAR stellen (RADIO SETTING, MODE SSB)")
		}
		if is("010114") == "0" {
			h = append(h, "Nur für SSB mit dem PC-Mikrofon, nicht für FT8: REAR SELECT steht auf DATA – auf USB stellen (RADIO SETTING, MODE SSB)")
		}
	}
	if r.CWPort != "" {
		if v := is("020116"); v != "" && v != "3" {
			h = append(h, "PC KEYING ist nicht auf DTR gestellt – ohne das keine CW-Tastung (CW SETTING, MODE CW)")
		}
	}
	if v := is("030116"); r.WantUSB && v == "00" {
		h = append(h, "Die Sendezeitbegrenzung TX TIME OUT TIMER ist aus – bitte einschalten (OPERATION SETTING, GENERAL)")
	}
	for _, t := range h {
		log.Printf("[ftdx10] Einstellung am Gerät: %s", t)
	}
	r.mu.Lock()
	r.hints = h
	r.mu.Unlock()
}

func (r *FTDX10) Online() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.online }

// Dial is where the radio stands.
func (r *FTDX10) Dial() (float64, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hz, r.mode, r.online && r.hz > 0 && r.mode != ""
}

func (r *FTDX10) State() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case !r.online:
		return "nicht verbunden (" + r.Port + ")"
	case r.tx:
		return fmt.Sprintf("SENDET %.3f kHz %s", r.hz/1e3, r.mode)
	}
	return fmt.Sprintf("%.3f kHz %s", r.hz/1e3, r.mode)
}

// Run talks to the radio until stop closes, and leaves it unkeyed.
func (r *FTDX10) Run(stop <-chan struct{}) {
	defer func() {
		if r.Owed() { // the last chance
			if p, err := r.open(r.Port, r.Baud); err == nil {
				r.unkey(p)
				p.Close()
			}
		}
	}()
	r.mu.Lock()
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	if r.open == nil {
		r.open = openSerial
	}
	if r.Baud == 0 {
		r.Baud = 38400
	}
	if r.TXLimit <= 0 {
		r.TXLimit = 3 * time.Minute
	}
	r.mu.Unlock()
	said := false
	for {
		p, err := r.open(r.Port, r.Baud)
		if err == nil {
			if r.CWPort != "" {
				l, e := openKey(r.CWPort)
				if e != nil {
					log.Printf("[ftdx10] CW-Tastung nicht möglich: %v", e)
				} else {
					r.kmu.Lock()
					r.line, r.down = l, false
					r.kmu.Unlock()
				}
			}
			err = r.session(p, stop)
			r.kmu.Lock()
			if r.line != nil {
				r.line.Set(false)
				r.line.Close()
				r.line = nil
			}
			r.kmu.Unlock()
			p.Close()
		}
		r.mu.Lock()
		was := r.tx
		r.online, r.tx, r.key, r.wantHz, r.wantMode = false, false, false, 0, ""
		r.watts, r.wantW, r.hints, r.atu, r.undone = 0, 0, nil, 0, false
		r.reset()
		r.bpf, r.aside, r.noAside, r.mute = txBPF{}, "", false, nil
		r.mu.Unlock()
		if was && r.Keyed != nil {
			r.Keyed(false)
		}
		select {
		case <-stop:
			return
		default:
		}
		if err != nil && !said {
			log.Printf("[ftdx10] %v – neuer Versuch alle 3 s", err)
			said = true
		} else if err == nil {
			said = false
		}
		select {
		case <-stop:
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// ask sends one command and, if it is a query, returns the answer
// without the command letters and the semicolon.
func ask(p io.ReadWriter, cmd string, answer bool) (string, error) {
	if _, err := io.WriteString(p, cmd+";"); err != nil {
		return "", err
	}
	if !answer {
		return "", nil
	}
	var buf []byte
	b := make([]byte, 64)
	for tries := 0; tries < 4; {
		n, err := p.Read(b)
		if n == 0 && err != nil && err != io.EOF {
			return "", err
		}
		if n == 0 {
			tries++
			continue
		}
		buf = append(buf, b[:n]...)
		for {
			i := strings.IndexByte(string(buf), ';')
			if i < 0 {
				break
			}
			a := string(buf[:i])
			buf = buf[i+1:]
			if strings.HasPrefix(a, cmd) {
				return a[len(cmd):], nil
			}
			if a == "?" && (strings.HasPrefix(cmd, "EX") || strings.HasPrefix(cmd, "RM") || slices.Contains(asideAsks, cmd) || slices.Contains(slices.Collect(maps.Values(yaesuControls)), cmd)) {
				return "", nil // no such menu item or control in this firmware
			}
		}
	}
	return "", fmt.Errorf("%w auf %s; (Gerät an? CAT-Rate wie im Menü?)", errNoAnswer, cmd)
}

// unkey repeats "receive" until the radio confirms it.
func (r *FTDX10) unkey(p io.ReadWriter) {
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if r.tuning {
			ask(p, "AC000", false)
		}
		if _, err := ask(p, "TX0", false); err != nil {
			return
		}
		tx, err := ask(p, "TX", true)
		if err != nil {
			return
		}
		if tx == "0" || tx == "2" && !r.tuning { // 2: the operator transmits, or the tuner
			r.owed, r.tuning = false, false
			return
		}
	}
}

// Owed tells, once Run has ended, that the radio may still be transmitting for us.
func (r *FTDX10) Owed() bool { return r.owed || r.tuning }

// dial reads frequency and mode; an unknown mode is "".
func dial(p io.ReadWriter) (hz float64, mode string, err error) {
	fa, err := ask(p, "FA", true)
	if err != nil {
		return 0, "", err
	}
	md, err := ask(p, "MD0", true)
	if err != nil {
		return 0, "", err
	}
	f, _ := strconv.ParseInt(fa, 10, 64) // leading zeros, not octal
	if len(md) == 1 {
		mode = fromYaesu[md[0]]
	}
	return float64(f), mode, nil
}

// inPlace reads back whether the radio is where the slice is. Until the given
// time it may still be changing over. A request that has been withdrawn or
// overtaken by a new wish ends the wait: the session looks at it again.
func (r *FTDX10) inPlace(p io.ReadWriter, until time.Time, ptt bool) (ok, again bool, err error) {
	for {
		hz, mode, err := dial(p)
		if err != nil {
			return false, false, err
		}
		r.mu.Lock()
		again = ptt && !r.key || r.wantHz != 0 || r.wantMode != ""
		ok = hz == r.goalHz && (mode == r.goalMode || mode == "AM" && r.goalMode == "SAM")
		r.mu.Unlock()
		if ok || again || !time.Now().Before(until) {
			return ok && !again, again, nil
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func (r *FTDX10) session(p io.ReadWriteCloser, stop <-chan struct{}) (err error) {
	// Whatever happens, the last thing the radio hears from us is "receive".
	defer func() {
		io.WriteString(p, "TX0;")
		if r.Owed() {
			r.unkey(p)
		}
		r.mu.Lock()
		w := r.after.w
		r.mu.Unlock()
		if w != 0 && !r.Owed() { // never more power for a radio that may still transmit
			time.Sleep(settle) // on receive first
			fmt.Fprintf(p, "PC%03d;", min(max(w, 5), 100))
		}
	}()
	ask(p, "AI0", false)
	id, err := ask(p, "ID", true)
	if err != nil {
		return err
	}
	log.Printf("[ftdx10] verbunden an %s, Geräte-ID %s", r.Port, id)
	// The link may have broken while transmitting, or this program been killed: first of all receive.
	tx, err := ask(p, "TX", true)
	if err != nil {
		return err
	}
	if tx == "1" || r.Owed() {
		log.Print("[ftdx10] vielleicht noch auf Sendung – schalte das Gerät auf Empfang")
		r.owed = r.owed || tx == "1"
		if r.unkey(p); r.Owed() {
			log.Print("[ftdx10] das Gerät bestätigt den Empfang nicht – bitte sofort nachsehen!")
		} else if r.Keyed != nil {
			r.Keyed(false)
		}
	}
	var keyedAt time.Time // when we keyed; zero = we did not
	r.mu.Lock()
	if r.wantW == 0 {
		r.wantW = r.after.w // the last session could not restore it
		r.after.after(0, r.wantW)
	}
	done := r.keyGen // the last request that keyed, was refused or taken back
	r.mu.Unlock()
	var hold time.Time         // ignore the dial until then, our own change is on its way
	var moved, ended time.Time // the last frequency written, the last end of a transmission
	r.noALC = 0
	r.check(p)
	for range 2 {
		if err = r.lookAside(p); err != nil {
			return err
		}
	}
	var tuner time.Time // when the antenna tuner was started, zero if it is not working
	misses := 0         // of the output meters
	stopped := false    // it was told to stop, the server waits for the end
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for n := 0; ; n++ {
		r.mu.Lock()
		key, gen, w := r.key, r.keyGen, r.wantW
		if r.Owed() && keyedAt.IsZero() && tuner.IsZero() {
			w = 0 // later: no other power for a radio that should be on receive and is not
		}
		if time.Since(ended) < settle {
			w = 0
		}
		if w != 0 {
			r.watts, r.wantW = w, 0
		}
		missed := !key && gen != done && keyedAt.IsZero() && !r.tx
		r.mu.Unlock()
		if missed { // released before we keyed: the server still counts on us
			done = gen
			if r.Keyed != nil {
				r.Keyed(false)
			}
		}
		if w != 0 {
			if _, err = ask(p, fmt.Sprintf("PC%03d", w), false); err != nil {
				return err
			}
			r.mu.Lock()
			r.after.wrote(w)
			r.mu.Unlock()
		}
		if (w != 0 || n%2 == 0) && !key {
			a, err := ask(p, "PC", true)
			if err != nil {
				return err
			}
			v, _ := strconv.Atoi(a)
			r.mu.Lock()
			r.watts = v
			r.mu.Unlock()
		}

		if !keyedAt.IsZero() && (!key || time.Since(keyedAt) > r.TXLimit) {
			if key {
				log.Printf("[ftdx10] Sendezeit von %v überschritten – zurück auf Empfang", r.TXLimit)
				r.mu.Lock()
				r.key = false
				r.mu.Unlock()
			}
			if _, err = ask(p, "TX0", false); err != nil {
				return err
			}
			keyedAt = time.Time{}
		}
		r.mu.Lock()
		off := r.atu == 2
		if off {
			r.atu = 0
			stopped = stopped || r.undone || !tuner.IsZero()
			r.undone = false
		}
		if r.atu == 1 && r.tx { // somebody transmits at the radio; its end is reported anyway
			r.atu = 0
		}
		r.mu.Unlock()
		if off {
			if _, err = ask(p, "AC000", false); err != nil {
				return err
			}
		}
		// Never retune a transmitting radio.
		if r.mu.Lock(); !r.tx && keyedAt.IsZero() {
			hz, mode, atu := r.wantHz, r.wantMode, r.atu
			r.atu = 0 // 2 has been done above
			r.wantHz, r.wantMode = 0, ""
			if hz != 0 {
				r.hz = hz
			}
			if mode != "" {
				r.mode = mode
			}
			r.mu.Unlock()
			if mode != "" {
				if _, err = ask(p, "MD0"+string(toYaesu[mode]), false); err != nil {
					return err
				}
				hold = time.Now().Add(600 * time.Millisecond)
			}
			if hz != 0 {
				if _, err = ask(p, fmt.Sprintf("FA%09d", int64(hz)), false); err != nil {
					return err
				}
				moved = time.Now()
				hold = time.Now().Add(600 * time.Millisecond)
			}
			if !key && atu == 0 && n%3 == 0 {
				if err = r.tickControls(p); err != nil {
					return err
				}
				if err = r.tickBPF(p); err != nil {
					return err
				}
				if n%15 == 0 && r.isAside() { // corrected at the radio meanwhile?
					if err = r.lookAside(p); err != nil {
						return err
					}
				}
			}
			if atu == 1 && !key { // it transmits: only where the slice is
				time.Sleep(time.Until(moved.Add(settle)))
				ok, again, err := r.ready(p, hold, false)
				if err != nil {
					return err
				}
				if ok {
					r.tuning = true
					if _, err = ask(p, "AC002", false); err != nil {
						return err
					}
					tuner = time.Now()
				} else if again {
					r.mu.Lock()
					switch r.atu {
					case 0:
						r.atu = 1
					case 2: // taken back meanwhile
						r.undone = true
					}
					r.mu.Unlock()
				} else if r.Keyed != nil {
					r.Keyed(false)
				}
			}
			if key {
				time.Sleep(time.Until(moved.Add(settle)))
				ok, again, err := r.ready(p, hold, true)
				if err != nil {
					return err
				}
				if ok {
					r.owed = true
					if _, err = ask(p, "TX1", false); err != nil {
						return err
					}
					keyedAt, done, misses = time.Now(), gen, 0
				} else if !again {
					done = gen
					if !r.isAside() {
						log.Printf("[ftdx10] Senden nicht möglich: Frequenz oder Betriebsart am Gerät anders als im Slice")
					}
					r.mu.Lock()
					if r.keyGen == gen {
						r.key = false
					}
					r.mu.Unlock()
					if r.Keyed != nil {
						r.Keyed(false)
					}
				}
			}
		} else {
			r.mu.Unlock()
		}

		f, m, err := dial(p)
		if err != nil {
			return err
		}
		txs, err := ask(p, "TX", true)
		if err != nil {
			return err
		}
		now := txs != "0" && txs != ""
		if !now && !keyedAt.IsZero() && time.Since(keyedAt) > time.Second {
			// Refused, or ended at the radio: there the press is given up already.
			r.mu.Lock()
			if !r.tx {
				log.Printf("[ftdx10] das Gerät geht nicht auf Senden")
			}
			if r.keyGen == done {
				r.key = false
			}
			r.mu.Unlock()
			if _, err = ask(p, "TX0", false); err != nil {
				return err
			}
			keyedAt = time.Time{}
		}
		if txs == "1" && keyedAt.IsZero() && r.owed { // our TX0 got lost
			if _, err = ask(p, "TX0", false); err != nil {
				return err
			}
		}
		tuned := stopped && !now
		if tuned {
			tuner, stopped = time.Time{}, false
		}
		if !tuner.IsZero() && !now && time.Since(tuner) > 600*time.Millisecond {
			a, err := ask(p, "AC", true)
			if err != nil {
				return err
			}
			if tuned = !strings.HasSuffix(a, "2"); tuned {
				tuner = time.Time{}
			}
		}
		r.mu.Lock()
		// The server ignores the dial during a transmission, so what is turned
		// then has to wait: reported once, it would never be reported again.
		settled := time.Now().After(hold) && !now
		first := !r.online
		turned := !first && settled && r.wantHz == 0 && r.wantMode == "" &&
			(f != r.hz || m != r.mode) && f > 0 && m != ""
		edge := now != r.tx
		r.online, r.tx = true, now
		// Only what is reported counts as known, or it would never be reported.
		if (first || turned) && f > 0 && m != "" {
			r.hz, r.mode = f, m
		}
		r.mu.Unlock()
		// The server waits for the end even if the radio never transmitted.
		over := !now && (edge && tuner.IsZero() && !stopped || tuned || r.owed && keyedAt.IsZero())
		if over {
			ended = time.Now()
		}
		if over && txs == "0" {
			r.owed = false
		}
		if txs == "0" && tuner.IsZero() {
			r.tuning = false
		}
		// Back to receive comes before the dial, transmit after it.
		if over && r.Keyed != nil {
			r.Keyed(false)
		}
		if (turned || first) && r.Changed != nil && f > 0 && m != "" {
			r.Changed(f, m)
		}
		if edge && now && r.Keyed != nil {
			r.Keyed(true)
		}
		r.mu.Lock()
		ending := !keyedAt.IsZero() && !r.key // that comes first
		r.mu.Unlock()
		if !now {
			misses = 0 // the next transmission, also one keyed at the radio, asks again
		}
		if now && !ending && tuner.IsZero() {
			if err = r.readOutput(p, &misses); err != nil {
				return err
			}
		}
		select {
		case <-stop:
			return nil
		case <-t.C:
		case <-r.wake:
		}
	}
}
