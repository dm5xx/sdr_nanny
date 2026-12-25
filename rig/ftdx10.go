// Package rig drives a transceiver that follows the transmit slice.
package rig

import (
	"fmt"
	"io"
	"log"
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

	mu       sync.Mutex
	wantHz   float64 // 0 = nothing to send
	wantMode string
	key      bool // we want the radio keyed
	online   bool
	tx       bool
	hz       float64
	mode     string
	wake     chan struct{}
	open     func(string, int) (io.ReadWriteCloser, error)
	watts    int
	wantW    int
	hints    []string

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
	if !r.online || hz < 30e3 || hz > 75e6 {
		return
	}
	// The latest wish counts, also when it is to stay where the radio is.
	if hz = float64(int64(hz + .5)); hz != r.hz {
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

// PTT keys or unkeys the radio. Keying fails when the radio is away.
func (r *FTDX10) PTT(on bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on && !r.online {
		return false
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
func (r *FTDX10) Power() int { r.mu.Lock(); defer r.mu.Unlock(); return r.watts }

func (r *FTDX10) SetPower(w int) {
	r.mu.Lock()
	r.wantW = min(max(w, 5), 100)
	r.mu.Unlock()
	r.kick()
}

// Hints are menu settings that keep something from working.
func (r *FTDX10) Hints() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hints...)
}

// check reads the menu settings that matter; it changes none.
func (r *FTDX10) check(p io.ReadWriter) {
	var h []string
	is := func(item string) string { v, _ := ask(p, "EX"+item, true); return v }
	if r.WantUSB {
		if is("010113") == "0" {
			h = append(h, "SSB MOD SOURCE steht auf MIC – für das PC-Mikrofon auf REAR stellen (RADIO SETTING, MODE SSB)")
		}
		if is("010114") == "0" {
			h = append(h, "REAR SELECT steht auf DATA – auf USB stellen (RADIO SETTING, MODE SSB)")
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
		r.watts, r.wantW, r.hints = 0, 0, nil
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
			if a == "?" && strings.HasPrefix(cmd, "EX") {
				return "", nil // no such menu item in this firmware
			}
		}
	}
	return "", fmt.Errorf("keine Antwort auf %s; (Gerät an? CAT-Rate wie im Menü?)", cmd)
}

func (r *FTDX10) session(p io.ReadWriteCloser, stop <-chan struct{}) (err error) {
	// Whatever happens, the last thing the radio hears from us is "receive".
	defer func() { io.WriteString(p, "TX0;") }()
	ask(p, "AI0", false)
	id, err := ask(p, "ID", true)
	if err != nil {
		return err
	}
	log.Printf("[ftdx10] verbunden an %s, Geräte-ID %s", r.Port, id)
	var keyedAt time.Time // when we keyed; zero = we did not
	var hold time.Time    // ignore the dial until then, our own change is on its way
	r.check(p)
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for n := 0; ; n++ {
		r.mu.Lock()
		key, w := r.key, r.wantW
		r.wantW = 0
		r.mu.Unlock()
		if w != 0 {
			if _, err = ask(p, fmt.Sprintf("PC%03d", w), false); err != nil {
				return err
			}
		}
		if (w != 0 || n%8 == 0) && !key {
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
		// Never retune a transmitting radio.
		if r.mu.Lock(); !r.tx && keyedAt.IsZero() {
			hz, mode := r.wantHz, r.wantMode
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
				hold = time.Now().Add(600 * time.Millisecond)
			}
			if key {
				if _, err = ask(p, "TX1", false); err != nil {
					return err
				}
				keyedAt = time.Now()
			}
		} else {
			r.mu.Unlock()
		}

		fa, err := ask(p, "FA", true)
		if err != nil {
			return err
		}
		md, err := ask(p, "MD0", true)
		if err != nil {
			return err
		}
		txs, err := ask(p, "TX", true)
		if err != nil {
			return err
		}
		f, _ := strconv.ParseInt(fa, 10, 64) // leading zeros, not octal
		m := ""
		if len(md) == 1 {
			m = fromYaesu[md[0]]
		}
		now := txs != "0" && txs != ""
		r.mu.Lock()
		moved := r.online && time.Now().After(hold) && r.wantHz == 0 && r.wantMode == "" &&
			(float64(f) != r.hz || m != r.mode) && f > 0 && m != ""
		first := !r.online
		edge := now != r.tx
		r.online, r.tx = true, now
		if settled := time.Now().After(hold); f > 0 && settled {
			r.hz = float64(f)
		}
		if settled := time.Now().After(hold); m != "" && settled {
			r.mode = m
		}
		r.mu.Unlock()
		if (moved || first) && r.Changed != nil && f > 0 && m != "" {
			r.Changed(float64(f), m)
		}
		if edge && r.Keyed != nil {
			r.Keyed(now)
		}
		select {
		case <-stop:
			return nil
		case <-t.C:
		case <-r.wake:
		}
	}
}
