package rig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"rx888flex/flex"
	"strings"
	"sync"
	"time"
)

// IcomModel is what differs between the supported radios. The menu items are
// the numbers of command 1A 05, from the command tables of the Icom manuals
// (IC-7300 full manual p. 19-3 ff., IC-7851 p. 18-5 ff., IC-7800 p. 14-3 ff.,
// CI-V reference guides of the IC-7610, IC-7760 and IC-7110, the last a preliminary one);
// 0 = the radio has no such item.
type IcomModel struct {
	Name      string // also the name of the transmit antenna
	Addr      byte   // default CI-V address
	MaxHz     float64
	usbSend   int // line of the USB port that keys the transmitter: 0 off, 1 DTR, 2 RTS, 3/4 second port
	usbKey    int // the same for CW
	modOff    int // modulation input of the voice modes
	modData   int // modulation input of the data mode
	modUSB    byte
	timeOut   int  // time-out timer, 0 = off
	usbIF     int  // what the USB sound card sends: 0 audio, 1 IF
	usbAF     int  // level of that audio
	scope     int  // points of a spectrum line, 0 = none over CI-V
	HasUSBKey bool // the CAT port has a line for CW
	lan       lanItems
}

var IcomModels = []IcomModel{
	{Name: "IC7300", Addr: 0x94, MaxHz: 74.8e6, usbSend: 78, usbKey: 79, modOff: 66, modData: 67, modUSB: 3, timeOut: 29, usbIF: 59, usbAF: 60, scope: 475, HasUSBKey: true},
	{Name: "IC7110", Addr: 0xBA, MaxHz: 74.8e6, usbSend: 130, usbKey: 131, modOff: 127, modData: 128, modUSB: 1, timeOut: 43, usbIF: 111, usbAF: 112, scope: 475, HasUSBKey: true},
	{Name: "IC7610", Addr: 0x98, MaxHz: 60e6, usbSend: 95, usbKey: 96, modOff: 91, modData: 92, modUSB: 3, timeOut: 31, usbIF: 80, usbAF: 82, scope: 689, HasUSBKey: true},
	{Name: "IC7760", Addr: 0xB2, MaxHz: 60e6, usbSend: 133, usbKey: 134, modOff: 129, modData: 130, modUSB: 1, timeOut: 56, usbIF: 103, usbAF: 105, scope: 689, HasUSBKey: true},
	{Name: "IC7851", Addr: 0x8E, MaxHz: 60e6, usbSend: 160, usbKey: 161, modOff: 63, modData: 64, modUSB: 8, timeOut: 111, usbIF: 50, usbAF: 52, scope: 689, HasUSBKey: true,
		lan: lanItems{modOff: 63, modData: 64, mod: 9, timeOut: 111, af: 56, stereo: true}},
	{Name: "IC7800", Addr: 0x6A, MaxHz: 60e6,
		lan: lanItems{modOff: 31, modData: 32, mod: 8, timeOut: 200, rxRate: 214, txRate: 218, txOn: 217}}, // firmware 3.00 or later
}

type civMode struct {
	code byte
	data bool
}

var toIcom = map[string]civMode{"LSB": {0, false}, "USB": {1, false}, "AM": {2, false}, "SAM": {2, false}, "CW": {3, false},
	"RTTY": {4, false}, "FM": {5, false}, "NFM": {5, false}, "CWL": {7, false}, "DIGL": {0, true}, "DIGU": {1, true}, "DFM": {5, true}}

var fromIcom = map[civMode]string{{0, false}: "LSB", {1, false}: "USB", {2, false}: "AM", {2, true}: "AM", {3, false}: "CW",
	{4, false}: "RTTY", {8, false}: "RTTY", {5, false}: "FM", {7, false}: "CWL", {0, true}: "DIGL", {1, true}: "DIGU", {5, true}: "DFM"}

// sameMode tells whether two names mean the same at the radio.
func sameMode(a, b string) bool {
	x, ok := toIcom[a]
	y, ok2 := toIcom[b]
	return ok && ok2 && x == y
}

// guard is a state in which the radio would transmit elsewhere than it shows.
type guard struct {
	cmd  []byte
	name string

	answered, unknown bool
	misses            int
}

func guards() []*guard {
	return []*guard{
		{cmd: []byte{0x0F}, name: "SPLIT ist an"},
		{cmd: []byte{0x21, 0x02}, name: "ΔTX ist an"},
		{cmd: []byte{0x07, 0xD2}, name: "Der Zweitempfänger (SUB) ist gewählt"}, // refused by the IC-7300, which has none
	}
}

// ask tells whether the state is on; sure is false if the radio does not say.
func (g *guard) ask(b *civBus) (on, sure bool, err error) {
	if g.unknown {
		return false, true, nil
	}
	d, err := b.ask(g.cmd...)
	switch {
	case err == nil && len(d) > 0:
		g.answered = true
		return d[0] != 0, true, nil
	case err != nil && !errors.Is(err, errRefused) && !errors.Is(err, errSilent):
		return false, false, err
	}
	// One lost answer must not open the guard for good.
	if g.misses++; !g.answered && (errors.Is(err, errRefused) || g.misses >= 3) {
		g.unknown = true
		return false, true, nil
	}
	return false, false, nil
}

// hasData tells whether the data mode exists for a mode code.
func hasData(code byte) bool { return code <= 2 || code == 5 }

// civPort is a serial port whose modem lines can key CW.
type civPort interface {
	io.ReadWriteCloser
	Line(rts bool) keyLine // closing the line leaves the port open
}

// Icom speaks CI-V.
type Icom struct {
	Model   IcomModel
	Port    string
	Baud    int
	Addr    byte          // 0 = the model's default
	TX      bool          // transmitting is allowed; only then the settings for it matter
	TXLimit time.Duration // longest single transmission
	CW      string        // "DTR" or "RTS" of the CAT port, or another port whose DTR keys
	WantUSB bool          // the audio goes to the radio's USB sound card
	LAN     *IcomLAN      // instead of Port, and of the sound card
	Changed func(hz float64, mode string)
	Keyed   func(on bool)
	RX      *IcomRX // see Receive; nil = transmit only

	controls

	mu        sync.Mutex
	atu       int     // antenna tuner: 1 start, 2 off, 0 nothing to do
	undone    bool    // a start was taken back before it went out
	after     leave   // percent
	wantHz    float64 // 0 = nothing to send
	wantMode  string
	wantPwr   int // percent, 0 = nothing to send
	key       bool
	keyGen    int // counts key requests
	online    bool
	tx        bool
	hz        float64
	mode      string
	pwr       int
	hints     []string
	goalHz    float64 // where the slice is: the only place to transmit
	goalMode  string
	blocks    []string // why the radio would transmit elsewhere
	noSplit   bool     // the radio does not tell whether split is on
	cwErr     string
	scopeHint string
	wake      chan struct{}
	open      func(string, int) (civPort, error)

	kmu  sync.Mutex
	line keyLine
	down bool

	tuning bool // only Run: the antenna tuner was started and its end not seen yet
	owed   bool // only Run: we keyed and the radio has not confirmed receive since
}

func (r *Icom) say(f string, a ...any) {
	log.Printf("[%s] %s", strings.ToLower(r.Model.Name), fmt.Sprintf(f, a...))
}

func (r *Icom) kick() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// HasScope reports whether the radio sends the lines of its spectrum.
func (m IcomModel) HasScope() bool { return m.scope > 0 }

// Follow sets the radio to a frequency and mode; it returns at once.
func (r *Icom) Follow(hz float64, mode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	hz = float64(int64(hz + .5))
	r.goalHz, r.goalMode = hz, mode
	if !r.online || hz < 30e3 || hz > r.Model.MaxHz {
		return
	}
	if hz != r.hz {
		r.wantHz = hz
	} else {
		r.wantHz = 0
	}
	if _, ok := toIcom[mode]; ok {
		if r.wantMode = mode; sameMode(mode, r.mode) {
			r.wantMode, r.mode = "", mode // the radio knows no difference, e.g. AM and SAM
		}
	}
	if r.wantHz != 0 || r.wantMode != "" {
		r.kick()
	}
}

// PTT keys or unkeys the radio. Keying fails when the radio is away or would
// transmit on another frequency than the slice.
func (r *Icom) PTT(on bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on && (!r.online || len(r.blocks) > 0 || r.goalHz < 30e3 || r.goalHz > r.Model.MaxHz) {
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
func (r *Icom) Key(down bool) bool {
	r.kmu.Lock()
	defer r.kmu.Unlock()
	if r.line == nil {
		return false
	}
	if down == r.down {
		return true
	}
	if r.line.Set(down) != nil {
		r.line.Close() // openLine tries again
		r.line = nil
		return false
	}
	r.down = down
	return true
}

// Power is the position of the RF power control in percent; 0 = unknown.
func (r *Icom) Power() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wantPwr != 0 { // on its way
		return r.wantPwr
	}
	return r.pwr
}

// PowerAfter is written when the session ends, behind "receive".
func (r *Icom) PowerAfter(p int) { r.mu.Lock(); r.after.after(p, r.wantPwr); r.mu.Unlock() }

func (r *Icom) SetPower(p int) {
	r.mu.Lock()
	r.wantPwr = min(max(p, 1), 100)
	r.after.wish(r.wantPwr)
	r.mu.Unlock()
	r.kick()
}

// AntennaTuner works the tuner like the TUNER button at the radio.
func (r *Icom) AntennaTuner(start bool) {
	r.mu.Lock()
	r.undone = !start && (r.undone || r.atu == 1)
	if r.atu = 2; start {
		r.atu = 1
	}
	r.mu.Unlock()
	r.kick()
}

// CI-V commands of the controls, the same in all models.
var icomControls = map[string][]byte{flex.MicLevel: {0x14, 0x0B}, flex.Proc: {0x16, 0x44}, flex.ProcLevel: {0x14, 0x0E}, flex.Monitor: {0x16, 0x45}, flex.MonLevel: {0x14, 0x15}}

func (r *Icom) tickControls(b *civBus) error {
	return r.tick(func(name string, v int) error {
		c := bytes.Clone(icomControls[name])
		if c[0] == 0x16 {
			c = append(c, byte(v))
		} else {
			if name == flex.ProcLevel {
				v = procPercent(v)
			}
			c = append(c, civLevel((v*255+50)/100)...)
		}
		if err := b.set(c...); err != nil && !errors.Is(err, errRefused) {
			return err
		}
		return nil
	}, func(name string) (int, bool, error) {
		c := icomControls[name]
		d, err := b.ask(c...)
		if err != nil {
			if !errors.Is(err, errRefused) && !errors.Is(err, errSilent) {
				return 0, false, err
			}
			return 0, false, nil
		}
		if c[0] == 0x16 {
			if len(d) != 1 {
				return 0, false, nil
			}
			return min(int(d[0]), 1), true, nil
		}
		v, ok := parseCivLevel(d)
		v = (v*100 + 127) / 255
		if name == flex.ProcLevel {
			v = procStep(v)
		}
		return v, ok, nil
	})
}

func (r *Icom) Hints() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := append([]string(nil), r.hints...)
	for _, t := range r.blocks {
		h = append(h, t+" – Senden ist gesperrt, weil das Gerät auf einer anderen Frequenz senden würde als der Slice")
	}
	if r.scopeHint != "" {
		h = append(h, r.scopeHint)
	}
	if r.cwErr != "" {
		h = append(h, "CW-Tastung nicht möglich: "+r.cwErr)
	}
	if r.TX && r.noSplit {
		h = append(h, "Das Gerät verrät nicht, ob SPLIT an ist – vor dem Senden selbst prüfen, dass SPLIT aus ist")
	}
	return h
}

func (r *Icom) Online() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.online }

// Dial is where the radio stands.
func (r *Icom) Dial() (float64, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hz, r.mode, r.online && r.hz > 0 && r.mode != ""
}

func (r *Icom) State() string {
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

// check reads the menu settings that matter; it changes none.
func (r *Icom) check(b *civBus) error {
	var h []string
	var err error
	item := func(n int) int { // -1 = not known
		if n == 0 || err != nil {
			return -1
		}
		d, e := b.ask(0x1A, 0x05, civLevel(n)[0], civLevel(n)[1])
		if e != nil && !errors.Is(e, errRefused) {
			err = e
		}
		if v, ok := parseCivLevel(d); e == nil && ok {
			return v
		}
		if e != nil || len(d) != 1 {
			return -1
		}
		return int(d[0])
	}
	m := r.Model
	if r.LAN != nil {
		h = r.checkLAN(item)
	} else if item(m.usbSend) > 0 {
		h = append(h, "USB SEND ist nicht OFF – das Gerät könnte schon beim Öffnen der Schnittstelle senden, bitte auf OFF stellen")
	}
	if r.TX && r.LAN == nil {
		if r.WantUSB {
			if v := item(m.modOff); v >= 0 && v != int(m.modUSB) {
				h = append(h, "Der MOD-Eingang für DATA OFF steht nicht auf USB – ohne das kein PC-Mikrofon in SSB, AM und FM")
			}
			if v := item(m.modData); v >= 0 && v != int(m.modUSB) {
				h = append(h, "Der MOD-Eingang für DATA steht nicht auf USB – ohne das keine Digimodes")
			}
		}
		if want := map[string]int{"DTR": 1, "RTS": 2}[r.CW]; want != 0 {
			if v := item(m.usbKey); v >= 0 && v != want {
				h = append(h, "USB Keying (CW) steht nicht auf "+r.CW+" – ohne das keine CW-Tastung")
			}
		}
		if item(m.timeOut) == 0 {
			h = append(h, "Der Time-Out Timer ist aus – bitte einschalten, er beendet das Senden, wenn der PC abstürzt")
		}
	}
	if r.RX != nil && r.LAN == nil {
		if item(m.usbIF) == 1 {
			h = append(h, "Der Ausgang AF/IF zu USB steht auf IF – für den Empfangston auf AF stellen")
		}
		if item(m.usbAF) == 0 {
			h = append(h, "Der AF-Ausgangspegel zu USB steht auf 0 – ohne das kein Empfangston")
		}
	}
	for _, t := range h {
		r.say("Einstellung am Gerät: %s", t)
	}
	r.mu.Lock()
	r.hints = h
	r.mu.Unlock()
	return err
}

// openLine opens the CW key line, again after it has failed.
func (r *Icom) openLine(p civPort) {
	r.kmu.Lock()
	has := r.line != nil
	r.kmu.Unlock()
	if r.CW == "" || !r.TX || has {
		return
	}
	var l keyLine
	var err error
	switch r.CW {
	case "DTR", "RTS":
		l = p.Line(r.CW == "RTS")
	default:
		l, err = openKey(r.CW)
	}
	if err == nil {
		if err = l.Set(false); err != nil {
			l.Close()
		}
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	r.mu.Lock()
	news := msg != r.cwErr
	r.cwErr = msg
	r.mu.Unlock()
	if err != nil {
		if news {
			r.say("CW-Tastung nicht möglich: %v", err)
		}
		return
	}
	r.kmu.Lock()
	r.line, r.down = l, false
	r.kmu.Unlock()
}

func (r *Icom) closeLine() {
	r.kmu.Lock()
	defer r.kmu.Unlock()
	if r.line != nil {
		r.line.Set(false)
		r.line.Close()
		r.line = nil
	}
}

// Run talks to the radio until stop closes, and leaves it unkeyed.
func (r *Icom) Run(stop <-chan struct{}) {
	r.mu.Lock()
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	if r.LAN != nil {
		r.Port, r.Baud = r.LAN.Addr, 115200
		r.LAN.Stereo = r.Model.lan.stereo
		if r.open == nil {
			r.open = func(string, int) (civPort, error) {
				select {
				case <-stop: // the last chance to switch to receive, the program does not wait for long
					return r.LAN.open(nil, 3*time.Second)
				default:
					return r.LAN.open(stop, 6*time.Second)
				}
			}
		}
	}
	if r.open == nil {
		r.open = openCIV
	}
	if r.Baud == 0 {
		r.Baud = 19200
	}
	if r.Addr == 0 {
		r.Addr = r.Model.Addr
	}
	if r.TXLimit <= 0 {
		r.TXLimit = 3 * time.Minute
	}
	r.mu.Unlock()
	said := false
	for {
		p, err := r.open(r.Port, r.Baud)
		if err == nil {
			r.openLine(p)
			err = r.session(p, stop)
			r.closeLine()
			p.Close()
		}
		r.mu.Lock()
		was := r.tx || r.key
		if r.online {
			said = false
		}
		r.online, r.tx, r.key, r.noSplit, r.blocks = false, false, false, false, nil
		r.wantHz, r.wantMode, r.wantPwr, r.pwr, r.hints, r.scopeHint, r.atu, r.undone = 0, "", 0, 0, nil, "", 0, false
		r.reset()
		r.mu.Unlock()
		if was && r.Keyed != nil {
			r.Keyed(false)
		}
		if r.RX != nil {
			r.RX.clear()
			if r.RX.Online != nil {
				r.RX.Online(false)
			}
		}
		if err != nil && !said {
			r.say("%v – neuer Versuch alle 3 s", err)
			said = true
		}
		if r.owed && err != nil {
			r.say("ACHTUNG: Verbindung beim Senden verloren – am Gerät nachsehen, ob es noch sendet")
		}
		pause := 3 * time.Second
		if r.Owed() { // it may be transmitting
			pause /= 6
		}
		select {
		case <-stop:
			if r.Owed() { // the last chance
				if p, err := r.open(r.Port, r.Baud); err == nil {
					r.quiet(r.bus(p))
					p.Close()
				}
			}
			return
		case <-time.After(pause):
		}
	}
}

// Owed tells, once Run has ended, that the radio may still be transmitting for us.
func (r *Icom) Owed() bool { return r.owed || r.tuning }

// quiet ends everything that transmits, the antenna tuner, too.
func (r *Icom) quiet(b *civBus) error {
	for end := time.Now().Add(time.Second); r.tuning; time.Sleep(50 * time.Millisecond) {
		if err := b.set(0x1C, 0x01, 0x00); err != nil && !errors.Is(err, errRefused) {
			return err
		}
		d, err := b.ask(0x1C, 0x01)
		if err != nil && !errors.Is(err, errRefused) {
			return err
		}
		if err != nil || len(d) == 1 && d[0] != 2 { // refused: it has no tuner
			r.tuning = false
		} else if time.Now().After(end) {
			r.unkey(b)
			return errors.New("der Tuner bestätigt das Ende nicht – sofort am Gerät nachsehen")
		}
	}
	return r.unkey(b)
}

func (r *Icom) bus(p io.ReadWriter) *civBus {
	b := &civBus{p: p, addr: r.Addr, slow: 40 * 10 * time.Second / time.Duration(max(r.Baud, 300))}
	if r.RX != nil {
		b.scope = r.RX.frame
	}
	return b
}

// unkey switches to receive and makes sure of it.
func (r *Icom) unkey(b *civBus) error {
	// With break-in the radio stays on transmit for a moment after the last element.
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		r.Key(false) // again: the keyer may have been in the middle of an element
		err := b.set(0x1C, 0, 0)
		if err == nil {
			var d []byte
			if d, err = b.ask(0x1C, 0); err == nil && len(d) == 1 && d[0] == 0 {
				r.owed = false
				return nil
			}
		}
		if err != nil && !errors.Is(err, errRefused) {
			return err
		}
	}
	return errors.New("bestätigt das Ende der Sendung nicht – sofort am Gerät nachsehen")
}

// poll is what the radio says about itself.
func (r *Icom) poll(b *civBus) (hz float64, mode string, err error) {
	d, err := b.ask(0x03)
	if err != nil {
		return 0, "", err
	}
	if v, ok := parseCivFreq(d); ok {
		hz = float64(v)
	}
	if d, err = b.ask(0x04); err != nil || len(d) == 0 {
		return hz, "", err
	}
	m := civMode{code: d[0]}
	if hasData(m.code) {
		d, err = b.ask(0x1A, 0x06)
		if err != nil && !errors.Is(err, errRefused) {
			return hz, "", err
		}
		m.data = err == nil && len(d) > 0 && d[0] != 0
	}
	return hz, fromIcom[m], nil
}

func (r *Icom) setMode(b *civBus, mode string) error {
	m := toIcom[mode]
	if err := b.set(0x06, m.code); err != nil {
		return err
	}
	if !hasData(m.code) {
		return nil
	}
	if !m.data {
		return b.set(0x1A, 0x06, 0, 0)
	}
	fil := byte(1)
	if d, err := b.ask(0x04); err != nil {
		return err
	} else if len(d) > 1 && d[1] >= 1 && d[1] <= 3 {
		fil = d[1]
	}
	return b.set(0x1A, 0x06, 1, fil)
}

// inPlace reads back whether the radio is where the slice is.
func (r *Icom) inPlace(b *civBus) (bool, error) {
	for i := 0; ; i++ {
		hz, mode, err := r.poll(b)
		if err != nil && !errors.Is(err, errRefused) {
			return false, err
		}
		r.mu.Lock()
		ok := err == nil && hz == r.goalHz && sameMode(mode, r.goalMode)
		r.mu.Unlock()
		if ok || i == 2 {
			return ok, nil
		}
		time.Sleep(50 * time.Millisecond) // it may still be changing over
	}
}

func (r *Icom) session(p civPort, stop <-chan struct{}) (err error) {
	b := r.bus(p)
	if err = b.drain(); err != nil {
		return err
	}
	if _, err = b.ask(0x03); err != nil && !errors.Is(err, errRefused) {
		return err
	}
	// Whatever happens, the last thing the radio hears from us is "receive".
	// Only when it has confirmed that, the scope output is switched off.
	var scope scopeRun
	defer func() {
		if e := r.quiet(b); e != nil {
			r.say("Empfang nicht bestätigt: %v", e)
			return
		}
		r.mu.Lock()
		w := r.after.w
		r.mu.Unlock()
		if w != 0 {
			if e := b.set(append([]byte{0x14, 0x0A}, civLevel((w*255+50)/100)...)...); e != nil {
				r.say("Leistung nicht zurückgestellt: %v", e)
			}
		}
		scope.stop(b)
	}()
	r.say("verbunden an %s, CI-V-Adresse %02Xh", r.Port, r.Addr)
	if r.Owed() {
		r.say("schalte nach dem Verbindungsabbruch auf Empfang")
		if err = r.quiet(b); err != nil {
			return err
		}
	}
	if err = r.check(b); err != nil {
		return err
	}
	fatal := func(e error) bool { return e != nil && !errors.Is(e, errRefused) }
	var keyedAt time.Time // when we keyed; zero = we did not
	var tuner time.Time   // when the antenna tuner was started, zero if it is not working
	stopped := false      // it was told to stop, the server waits for the end
	r.mu.Lock()
	if r.wantPwr == 0 {
		r.wantPwr = r.after.w // the last session could not restore it
		r.after.after(0, r.wantPwr)
	}
	gen := r.keyGen // the last request that was tried or taken back
	r.mu.Unlock()
	watch := guards()
	// drop forgets a transmission the radio did not start or has ended itself.
	drop := func() {
		r.mu.Lock()
		if r.keyGen == gen {
			r.key = false
		}
		r.mu.Unlock()
		keyedAt = time.Time{}
	}
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for n := 0; ; n++ {
		r.mu.Lock()
		key := r.key
		missed := !key && r.keyGen != gen && keyedAt.IsZero() && !r.tx
		if missed {
			gen = r.keyGen
		}
		r.mu.Unlock()
		if missed && r.Keyed != nil {
			r.Keyed(false) // released before we keyed: the server still counts on us
		}
		if !keyedAt.IsZero() && (!key || time.Since(keyedAt) > r.TXLimit) {
			if key {
				r.say("Sendezeit von %v überschritten – zurück auf Empfang", r.TXLimit)
				if r.Keyed != nil {
					r.Keyed(false) // stops the CW keyer before the radio is asked
				}
			}
			if err = r.unkey(b); err != nil {
				return err
			}
			drop()
			if !key && !r.tx && r.Keyed != nil {
				r.Keyed(false) // never seen transmitting, so there is no edge to tell of
			}
			if key { // told above; a second end would be taken for that of an antenna tuner started since
				r.mu.Lock()
				r.tx = false
				r.mu.Unlock()
			}
			key = false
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
			if err = b.set(0x1C, 0x01, 0x00); fatal(err) {
				return err
			}
		}
		// Never retune a transmitting radio.
		r.mu.Lock()
		idle := !r.tx && keyedAt.IsZero()
		hz, mode, pwr, atu := r.wantHz, r.wantMode, r.wantPwr, 0
		if idle {
			atu, r.atu = r.atu, 0
			r.wantHz, r.wantMode, r.wantPwr = 0, "", 0
			if pwr != 0 {
				r.pwr = pwr
			}
			// Taken as done, so that Follow compares with the newest wish. If the
			// radio refuses, the poll below finds it elsewhere and tells the slice.
			if hz != 0 {
				r.hz = hz
			}
			if mode != "" {
				r.mode = mode
			}
		}
		r.mu.Unlock()
		if idle {
			refused := false
			step := func(e error, what string) error {
				if errors.Is(e, errRefused) {
					r.say("%s vom Gerät abgelehnt", what)
					refused = true
					return nil
				}
				return e
			}
			if mode != "" {
				if err = step(r.setMode(b, mode), "Betriebsart "+mode); err != nil {
					return err
				}
			}
			if hz != 0 {
				if err = step(b.set(append([]byte{0x05}, civFreq(int64(hz))...)...), fmt.Sprintf("Frequenz %.3f kHz", hz/1e3)); err != nil {
					return err
				}
			}
			if pwr != 0 {
				if err = step(b.set(append([]byte{0x14, 0x0A}, civLevel((pwr*255+50)/100)...)...), "Leistung"); err != nil {
					return err
				}
				r.mu.Lock()
				r.after.wrote(pwr)
				r.mu.Unlock()
			}
			if !key && atu == 0 && n%3 == 0 {
				if err = r.tickControls(b); err != nil {
					return err
				}
			}
			if r.RX != nil && !key {
				old := scope.hint
				if err = scope.tick(b, r.RX, n); err != nil {
					return err
				}
				if scope.hint != old {
					if scope.hint != "" {
						r.say("%s", scope.hint)
					}
					r.mu.Lock()
					r.scopeHint = scope.hint
					r.mu.Unlock()
				}
			}
			clear := true
			if atu == 1 || key || n%5 == 0 {
				var blocks []string
				for _, g := range watch {
					on, sure, e := g.ask(b)
					if e != nil {
						return e
					}
					if on {
						blocks = append(blocks, g.name)
					}
					clear = clear && sure && !on
				}
				r.mu.Lock()
				r.blocks, r.noSplit = blocks, watch[0].unknown
				r.mu.Unlock()
			}
			if atu == 1 && !key { // it transmits: only where the slice is
				ok, err := r.inPlace(b)
				if err != nil {
					return err
				}
				ok = ok && clear // split and the like, as for PTT
				if ok && !refused {
					r.tuning = true
					if err = step(b.set(0x1C, 0x01, 0x02), "Tuner"); err != nil {
						return err
					}
				}
				if !ok || refused {
					r.tuning = false
					if r.Keyed != nil {
						r.Keyed(false)
					}
				} else {
					tuner = time.Now()
				}
			}
			if n%15 == 0 {
				r.openLine(p)
			}
			if key {
				r.mu.Lock()
				gen = r.keyGen
				r.mu.Unlock()
				e := errRefused
				if !refused && clear {
					ok, pe := r.inPlace(b)
					if pe != nil {
						return pe
					}
					if ok {
						r.owed = true
						e = b.set(0x1C, 0, 1)
					}
				}
				if fatal(e) {
					return e // unclear whether it transmits: the deferred unkey sees to it
				}
				if e != nil {
					r.say("Senden nicht möglich (Frequenz oder Betriebsart anders als im Slice, Split, ΔTX, Bandgrenze oder Sendesperre am Gerät?)")
					if r.owed { // perhaps only the answer went wrong
						if err = r.unkey(b); err != nil {
							return err
						}
					}
					drop()
					if r.Keyed != nil {
						r.Keyed(false)
					}
				} else {
					keyedAt = time.Now()
				}
			}
		}

		d, err := b.ask(0x1C, 0)
		if err != nil {
			return err
		}
		now := len(d) == 1 && d[0] == 1
		r.mu.Lock()
		edge := now != r.tx
		r.tx = now
		r.mu.Unlock()
		if !now && !keyedAt.IsZero() && (edge || time.Since(keyedAt) > time.Second) {
			if !edge {
				r.say("das Gerät geht nicht auf Senden")
				if err = r.unkey(b); err != nil {
					return err
				}
				edge = true // the server has to give up, too
			}
			drop()
		}

		// Before the dial: the server ignores that during a transmission.
		if stopped && !now {
			edge, stopped, tuner = true, false, time.Time{}
		}
		if !tuner.IsZero() && !now {
			edge = false // the end is told when the tuner is ready, it may key more than once
			if time.Since(tuner) > 600*time.Millisecond {
				d, e := b.ask(0x1C, 0x01)
				if fatal(e) {
					return e
				}
				if edge = len(d) != 1 || d[0] != 2; edge {
					tuner = time.Time{}
				}
			}
		}
		if !now && tuner.IsZero() {
			r.tuning = false
		}
		if edge && r.Keyed != nil {
			r.Keyed(now)
		}

		if !now && keyedAt.IsZero() {
			hz, m, err := r.poll(b)
			if err != nil {
				return err
			}
			if n%3 == 0 || pwr != 0 {
				d, e := b.ask(0x14, 0x0A)
				if fatal(e) {
					return e
				}
				if v, ok := parseCivLevel(d); ok {
					r.mu.Lock()
					r.pwr = max((v*100+127)/255, 1)
					r.mu.Unlock()
				}
			}
			if r.RX != nil {
				if d, err = b.ask(0x15, 0x02); fatal(err) {
					return err
				}
				if v, ok := parseCivLevel(d); ok && err == nil {
					r.RX.meter(v)
				}
				if n%8 == 0 {
					if d, err = b.ask(0x14, 0x09); fatal(err) {
						return err
					}
					if v, ok := parseCivLevel(d); ok && err == nil {
						r.RX.setPitch(v)
					}
				}
			}
			r.mu.Lock()
			if sameMode(m, r.mode) {
				m = r.mode // keep the client's name for it
			}
			known := hz > 0 && m != ""
			first := !r.online
			moved := known && r.wantHz == 0 && r.wantMode == "" && (hz != r.hz || m != r.mode)
			if known && (first || moved) {
				r.hz, r.mode = hz, m
			}
			r.online = true
			r.mu.Unlock()
			if first && r.RX != nil && r.RX.Online != nil {
				r.RX.Online(true) // before Changed: a slice that comes back takes the radio's dial
			}
			if known && (first || moved) && r.Changed != nil {
				r.Changed(hz, m)
			}
		}
		if !scope.out {
			select {
			case <-stop:
				return nil
			case <-t.C:
			case <-r.wake:
			}
			continue
		}
		for wait := true; wait; { // the scope talks all the time
			select {
			case <-stop:
				return nil
			case <-t.C:
				wait = false
			case <-r.wake:
				wait = false
			default:
				if err = b.pump(); err != nil {
					return err
				}
			}
		}
	}
}
