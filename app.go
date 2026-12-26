package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"io"
	"log"
	"os"
	"sync"
	"time"

	"rx888flex/flex"
	"rx888flex/settings"
	"rx888flex/sound"
)

// This file is the program's side of the window (app/, C++ with Qt). The window starts this program with -app and
// talks JSON lines: commands on stdin, state on stdout, the log on stderr. The end of stdin, also after a crash of
// the window, ends this program the safe way: every radio goes to receive.

// appCommand is one line from the window.
type appCommand struct {
	Gain *struct {
		Name string
		Gain *float64 // null: automatic
	}
	Drive *struct {
		Name  string
		Drive int // percent
	}
	Audio *struct {
		Name  string
		Audio float64 // dB
	}
	Level *struct {
		Name string
		On   bool // false gives it up
	}
	Unlock string // the transmitter to release after too high a SWR
	Quit   bool
}

// appState is one line to the window.
type appState struct {
	Info   *flex.Info       `json:",omitempty"`
	Slices []flex.SliceInfo `json:",omitempty"`
	Error  string           `json:",omitempty"` // the program ends because of it
}

const appInterval = 400 * time.Millisecond

// serveApp runs the engine for the window and returns the exit code. bad is an error of the configuration. A signal
// (Windows logs off or shuts down) ends it like the end of in.
func serveApp(p *program, bad error, sig <-chan os.Signal, in io.Reader, out, logTo io.Writer) int {
	lines := newLossyWriter(logTo)
	defer lines.close()
	log.SetOutput(lines)
	var mu sync.Mutex
	send := func(s appState) {
		mu.Lock()
		defer mu.Unlock()
		json.NewEncoder(out).Encode(s)
	}
	if bad != nil {
		send(appState{Error: bad.Error()})
		return 1
	}
	quit := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(quit) }) }
	go func() { <-sig; stop() }()
	server := make(chan *flex.Server, 1)
	go func() {
		defer stop()
		var s *flex.Server
		r := bufio.NewScanner(in)
		for r.Scan() {
			var c appCommand
			if err := json.Unmarshal(r.Bytes(), &c); err != nil {
				log.Printf("[fenster] unverständlicher Befehl: %v", err)
				continue
			}
			if c.Quit {
				return
			}
			if c.Gain != nil || c.Drive != nil || c.Audio != nil || c.Level != nil || c.Unlock != "" {
				if s == nil {
					select {
					case s = <-server:
					default:
						continue
					}
				}
				if c.Gain != nil {
					s.Gain(c.Gain.Name, c.Gain.Gain)
				}
				if a := c.Audio; a != nil {
					s.SetAudio(a.Name, a.Audio)
				}
				if c.Unlock != "" {
					s.Unlock(c.Unlock)
				}
				if l := c.Level; l != nil {
					s.Level(l.Name, l.On)
				}
				if d := c.Drive; d != nil {
					s.SetDrive(d.Name, d.Drive)
				}
			}
		}
	}()
	ended := make(chan struct{})
	defer close(ended)
	err := p.run(quit, func(s *flex.Server) {
		server <- s
		go func() {
			for {
				i := s.Info()
				send(appState{Info: &i, Slices: i.Detail})
				select {
				case <-ended:
					return
				case <-time.After(appInterval):
				}
			}
		}()
	})
	if err != nil {
		send(appState{Error: err.Error()})
		return 1
	}
	return 0
}

// lossyWriter never makes the radio wait for a window that does not read: then lines are lost.
type lossyWriter struct {
	c    chan []byte
	done chan struct{}
}

func newLossyWriter(w io.Writer) *lossyWriter {
	l := &lossyWriter{make(chan []byte, 1000), make(chan struct{})}
	go func() {
		defer close(l.done)
		for b := range l.c {
			if b == nil {
				return
			}
			w.Write(b)
		}
	}()
	return l
}

func (l *lossyWriter) Write(b []byte) (int, error) {
	select {
	case l.c <- append([]byte{}, b...):
	default:
	}
	return len(b), nil
}

// close waits a moment for the last lines. Later ones are dropped, not a panic.
func (l *lossyWriter) close() {
	select {
	case l.c <- nil:
	default:
	}
	select {
	case <-l.done:
	case <-time.After(time.Second):
	}
}

// description is everything the settings page needs.
type description struct {
	Version, Conf, Error    string
	Groups                  []settings.Group
	Defaults, Values        map[string]string
	Serial, Outputs, Inputs []string
	Unknown                 []string // lines of the file the program refuses
	AetherSDR               string   // the release this program was checked against
	Aether                  []aetherDevice
}

func defaults() map[string]string {
	m := map[string]string{}
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	define(fs)
	fs.VisitAll(func(f *flag.Flag) { m[f.Name] = f.DefValue })
	return m
}

// describe works with a broken configuration, too: the window is there to repair it.
func describe(conf string, simulate bool) {
	d := description{Version: build, Conf: conf, Groups: settings.Groups(), Defaults: defaults(), Values: map[string]string{},
		Serial: serialPorts(), Outputs: sound.Names(), Inputs: sound.InNames(),
		AetherSDR: flex.AetherVersion, Aether: aetherDevices()}
	f, err := settings.Load(conf)
	if err != nil {
		d.Error = err.Error()
	} else {
		d.Unknown = f.Unknown(d.Defaults)
		for k, v := range f.Values() {
			if def, known := d.Defaults[k]; known {
				d.Values[k] = settings.Normal(v, def)
			}
		}
	}
	switches(d.Values, simulate)
	json.NewEncoder(os.Stdout).Encode(d)
}

// saveChanges reads {"key": "value"} and answers {"Error": ""}.
func saveChanges(conf string, simulate bool) {
	changes := map[string]string{}
	err := json.NewDecoder(os.Stdin).Decode(&changes)
	var f *settings.File
	if err == nil {
		f, err = settings.Load(conf)
	}
	if err == nil {
		d := defaults()
		f.Disable(d)
		err = f.Apply(changes, d)
	}
	if err == nil {
		err = f.Save(conf, func(path string) error { return checkConfig(path, simulate) })
	}
	var a struct{ Error string }
	if err != nil {
		a.Error = err.Error()
	}
	json.NewEncoder(os.Stdout).Encode(a)
}

// checkConfig tries a configuration file on its own, without starting anything.
func checkConfig(path string, simulate bool) error {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	p := define(fs)
	if err := readConfig(fs, path); err != nil {
		return err
	}
	*p.simulate = simulate
	return p.check()
}
