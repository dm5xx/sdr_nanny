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
	known := map[string]bool{"config": true, "sim": true, "bench": true, "version": true, "list-audio": true, "no-browser": true, "app": true, "describe": true, "save": true}
	for _, g := range settings.Groups() {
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
		"": "", "rx888-gain = auto": "", "rx888-gain = laut": "Verstärkung", "sdrplay-gain =": "", "no-browser = true": "", "rx888 = false": "kein Empfänger",
		"ftdx10-tx = true": "ftdx10 = COM", "sunsdr-tx = true": "sunsdr = auto", "quatsch = 1": "unbekannte Einstellung",
		"ic7300 = COM7\nic7300-addr = zz": "CI-V-Adresse", "slices = viele": "Zeile 1",
	} {
		p := filepath.Join(t.TempDir(), "x.conf")
		os.WriteFile(p, []byte(text), 0o644)
		err := checkConfig(p)
		if bad == "" && err != nil || bad != "" && (err == nil || !strings.Contains(err.Error(), bad)) {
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
