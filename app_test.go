package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"rx888flex/flex"
	"strings"
	"testing"
	"time"

	"rx888flex/settings"
)

// Every option is either in the window or left out on purpose.
func TestWindowKnowsEveryOption(t *testing.T) {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	define(fs)
	known := map[string]bool{"config": true, "sim": true, "bench": true, "version": true, "list-audio": true, "no-browser": true, "app": true, "describe": true, "save": true, "directory": true, "update-run": true}
	for _, g := range settings.Groups() {
		if g.Switch != "" {
			o := fs.Lookup(g.Switch)
			if o == nil || o.DefValue != "" || known[g.Switch] {
				t.Errorf("%s: %q is no switch", g.Title, g.Switch)
			}
			if g.Connection != "" && fs.Lookup(g.Connection) == nil {
				t.Errorf("%s: %q does not exist", g.Title, g.Connection)
			}
			known[g.Switch] = true
		}
		for _, f := range g.Fields {
			o := fs.Lookup(f.Key)
			if o == nil {
				t.Errorf("the window offers %q, the program does not know it", f.Key)
				continue
			}
			if known[f.Key] {
				t.Errorf("%q appears twice", f.Key)
			}
			known[f.Key] = true
			b, ok := o.Value.(interface{ IsBoolFlag() bool })
			if isBool := ok && b.IsBoolFlag(); isBool != (f.Kind == settings.Switch) {
				t.Errorf("%q has the wrong kind", f.Key)
			}
			if f.Transmit != strings.HasSuffix(f.Key, "-tx") {
				t.Errorf("%q: Transmit is wrong", f.Key)
			}
			if f.Transmit && o.DefValue != "false" {
				t.Errorf("%q must be off by default", f.Key)
			}
		}
	}
	fs.VisitAll(func(f *flag.Flag) {
		if !known[f.Name] {
			t.Errorf("option %q is missing in settings.Groups", f.Name)
		}
	})
}

func TestCheckConfig(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = old[:1]
	for text, bad := range map[string]string{
		"": "", "rx888-gain = auto": "", "rx888 = true\nrx888-gain = laut": "Verstärkung", "sdrplay-gain =": "", "no-browser = true": "", "rx888 = false": "",
		"rx888 = ja": "true oder false", "kiwi = A@b.example, A@c.example": "schon vergeben", "kiwi = RX888@b.example": "schon vergeben", "ftdx10-on = true": "CAT-Schnittstelle",
		"ftdx10-on = false\nftdx10-tx = true": "", "ic7300-on = true": "CI-V-Schnittstelle", "sdrplay-on = true": "", "airspyhf = true\nairspyhf-serial = quer": "Seriennummer", "discovery = true": "",
		"sunsdr = auto\nsunsdr-port = 50002": "verschiedene Ports", "sunsdr = auto\nsunsdr-ant = 3": "1 oder 2", "sunsdr = auto\nsunsdr-ppm = 1000": "200 ppm", "sunsdr = auto\nsunsdr-power-trim = -16": "10 dB", "sunsdr = auto\nsunsdr-data-port = 70000": "verschiedene Ports", "sunsdr = auto\nsunsdr-port = 51001\nsunsdr-data-port = 51002": "",
		"ftdx10-tx = true": "ftdx10 = COM", "sunsdr-tx = true": "sunsdr = auto", "quatsch = 1": "unbekannte Einstellung", "swr-limit = 1": "swr-limit", "swr-limit = 0": "",
		"ic7300 = COM7\nic7300-addr = zz": "CI-V-Adresse", "ic7851-on = true": "ic7851-lan", "ic7851-lan = 10.0.0.9": "ic7851-lan-user", "ic7300-lan = 10.0.0.9": "unbekannte Einstellung",
		"ic7851-lan = 10.0.0.9\nic7851-lan-user = a\nic7851-lan-password = b": "", "ic7800-lan = 10.0.0.9\nic7800-lan-user = a\nic7800-lan-password = b\nic7800-cw = DTR": "kein DTR", "slices = viele": "Zeile 1",
	} {
		p := filepath.Join(t.TempDir(), "x.conf")
		os.WriteFile(p, []byte(text), 0o644)
		err := checkConfig(p, false)
		if bad == "" && err != nil || bad != "" && (err == nil || !strings.Contains(err.Error(), bad)) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// Nothing is searched unasked, and old files keep what they had.
func TestSwitches(t *testing.T) {
	for text, want := range map[string]string{
		"": "", "ftdx10 = COM5": "ftdx10-on", "ftdx10 = COM5\nftdx10-on = false": "", "ic7851-lan = 10.0.0.9": "ic7851-on", "rx888 = true\nsunsdr = auto": "rx888 sunsdr-on", "discovery = true": "discovery",
		"rx888 = TRUE\nftdx10 = COM5\nftdx10-on = 1": "rx888 ftdx10-on", "ftdx10 = COM5\nftdx10-on = 0": "",
	} {
		v := settings.Parse(text).Values()
		switches(v, false)
		on := ""
		for _, g := range settings.Groups() {
			if g.Switch != "" && v[g.Switch] == "true" {
				on += " " + g.Switch
			}
		}
		if strings.TrimSpace(on) != want {
			t.Errorf("%q: %q", text, on)
		}
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		p := define(fs)
		file := filepath.Join(t.TempDir(), "x.conf")
		os.WriteFile(file, []byte(text), 0o644)
		if err := readConfig(fs, file); err != nil {
			t.Fatal(err)
		}
		if want != "" {
			continue // would start looking
		}
		if err := p.run(make(chan struct{}), func(*flex.Server) {}); err != errNoReceiver {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// The window depends on both: an error arrives as a line, and the end of stdin ends the engine.
func TestServeApp(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old; log.SetOutput(os.Stderr) }()
	var out, logs bytes.Buffer
	if code := serveApp(&program{}, errors.New("kaputt"), nil, strings.NewReader(""), &out, &logs); code != 1 || !strings.Contains(out.String(), `"Error":"kaputt"`) {
		t.Fatalf("code %d, output %s", code, out.String())
	}
	out.Reset()
	p := &program{run: func(quit <-chan struct{}, ready func(*flex.Server)) error {
		select {
		case <-quit:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("the end of stdin was not noticed")
		}
	}}
	if code := serveApp(p, nil, nil, strings.NewReader("Unsinn\n"), &out, &logs); code != 0 {
		t.Fatal(out.String())
	}
	sig := make(chan os.Signal, 1)
	sig <- os.Interrupt
	open, w := io.Pipe() // stdin stays open: Windows logs off
	defer w.Close()
	if code := serveApp(p, nil, sig, open, &out, &logs); code != 0 {
		t.Fatal(out.String())
	}
	if !strings.Contains(logs.String(), "unverständlicher Befehl") {
		t.Errorf("log %q", logs.String())
	}
}

// Every device with a switch has its picture of AetherSDR, and the pictures name real switches.
func TestAetherDevices(t *testing.T) {
	want := map[string]bool{"": true} // the receivers on the internet
	for _, g := range settings.Groups() {
		if g.Switch != "" && g.Switch != "flexradio-on" { // there AetherSDR does what it does at any FlexRadio
			want[g.Switch] = true
		}
	}
	for _, d := range aetherDevices() {
		if !want[d.Switch] || len(d.Map) < 10 {
			t.Errorf("%s: switch %q, %d entries", d.Title, d.Switch, len(d.Map))
		}
		delete(want, d.Switch)
	}
	if len(want) > 0 {
		t.Error("no picture for", want)
	}
}

// A device that does not end, or not on receive, is named; a receiver alone is no reason for alarm.
func TestAwait(t *testing.T) {
	done, never := make(chan struct{}), make(chan struct{})
	close(done)
	yes, no := func() bool { return true }, func() bool { return false }
	if err := await([]device{{"A", done, no}, {"B", done, nil}, {"C", never, nil}}, 10*time.Millisecond); err != nil {
		t.Error(err)
	}
	err := await([]device{{"A", never, no}, {"B", done, no}, {"C", never, no}, {"D", done, yes}}, 10*time.Millisecond)
	if err == nil || !strings.HasPrefix(err.Error(), "A, C, D: ") {
		t.Error(err)
	}
}
