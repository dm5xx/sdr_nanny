package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rx888flex/airspyhf"
	"rx888flex/directory"
	"rx888flex/flex"
	"rx888flex/settings"
	"rx888flex/sim"
)

// The program looks only for devices that are switched on. Each has a switch;
// one that is not mentioned in the configuration counts as on if its
// connection is configured, as it was before there were switches.

// toggle is a switch that knows whether anybody has touched it.
type toggle struct{ set, on bool }

func (t *toggle) IsBoolFlag() bool { return true }
func (t *toggle) String() string {
	if t == nil || !t.set {
		return ""
	}
	return strconv.FormatBool(t.on)
}
func (t *toggle) Set(s string) (err error) {
	if t.on, err = strconv.ParseBool(s); err != nil {
		return errors.New("true oder false erwartet")
	}
	t.set = true
	return nil
}
func (t *toggle) or(other bool) bool {
	if t.set {
		return t.on
	}
	return other
}

func newToggle(fs *flag.FlagSet, key, usage string) *toggle {
	t := &toggle{}
	fs.Var(t, key, usage)
	return t
}

var errNoReceiver = errors.New("Noch kein Empfänger eingeschaltet. Auf der Seite „Geräte“ einen einschalten oder auf der Weltkarte einen auswählen.")

// airspyFlags are the settings of one Airspy.
type airspyFlags struct {
	model        airspyhf.Model
	on           *toggle
	serial, gain *string
	trim, ppm    *float64
	number       uint64
}

func (f *airspyFlags) define(fs *flag.FlagSet, m airspyhf.Model) {
	f.model = m
	f.on = newToggle(fs, m.Key, m.Name+" benutzen")
	f.serial = fs.String(m.Key+"-serial", "", "Seriennummer, falls mehrere angesteckt sind")
	f.gain = fs.String(m.Key+"-gain", "auto", "HF-Verstärkung in dB (-48..6) oder auto")
	f.trim = fs.Float64(m.Key+"-trim", 0, "Pegelkorrektur in dB für S-Meter und Panadapter")
	f.ppm = fs.Float64(m.Key+"-ppm", 0, "Frequenzkorrektur in ppm")
}

func (f *airspyFlags) check() (err error) {
	if !f.on.or(false) {
		return nil
	}
	if f.number, err = airspyhf.ParseSerial(*f.serial); err != nil {
		return fmt.Errorf("%s-serial: %w", f.model.Key, err)
	}
	_, _, err = parseGain(*f.gain)
	return err
}

func (f *airspyFlags) open(simulate bool, others []airspyhf.Model) (flex.FrontEnd, func(func([]int16), func(bool), <-chan struct{})) {
	if !simulate {
		d := airspyhf.New(f.model, f.number, *f.ppm)
		d.Others = others
		return d, d.Run
	}
	d := &sim.IQ{Rate: airspyhf.Rate, Use: 300e3, Show: 330e3}
	return d, d.RunReal(airspyhf.Out)
}

// switches fills in what the window shows for switches the file does not mention.
func switches(values map[string]string, simulate bool) {
	for _, g := range settings.Groups() {
		if values[g.Switch] = settings.Normal(values[g.Switch], "false"); g.Switch == "" {
			delete(values, "")
			continue
		}
		if values[g.Switch] != "" {
			continue
		}
		on := g.Switch == "rx888" && simulate || g.Connection != "" && (values[g.Connection] != "" || values[g.Connection+"-lan"] != "")
		values[g.Switch] = strconv.FormatBool(on)
	}
}

// printDirectory answers the map of the window. SDR_NANNY_DIRECTORY names a
// file that is used instead of the internet (tests).
func printDirectory(how string) {
	var a struct {
		Parts []directory.Part
		Error string `json:",omitempty"`
	}
	if f := os.Getenv("SDR_NANNY_DIRECTORY"); f != "" {
		b, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(b, &a.Parts)
		}
		if err != nil {
			a.Error = err.Error()
		}
	} else {
		cache, err := os.UserCacheDir()
		if err == nil {
			cache = filepath.Join(cache, "SDR-Nanny", "receivers.json")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		a.Parts = directory.Get(ctx, cache, strings.EqualFold(how, "new"))
	}
	json.NewEncoder(os.Stdout).Encode(a)
}
