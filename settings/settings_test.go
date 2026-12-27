package settings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = "# Kopf\nrx888      = true\nrx888-gain = auto        # -30..34 dB\n#ftdx10      = COM5      # Enhanced\n#ftdx10-tx    = true\n# Senden = nur mit Vorsicht\n"

func TestSetKeepsComments(t *testing.T) {
	f := Parse(sample)
	for k, v := range map[string]string{"rx888-gain": "12", "ftdx10": "COM7", "call": "X"} {
		if err := f.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	f.Unset("rx888")
	m := Parse(f.Text()).Values()
	if m["rx888-gain"] != "12" || m["ftdx10"] != "COM7" || m["call"] != "X" || len(m) != 3 {
		t.Fatalf("values %v in\n%s", m, f.Text())
	}
	for _, s := range []string{"# Kopf", "# -30..34 dB", "# Enhanced", "#ftdx10-tx", "# Senden = nur mit Vorsicht"} {
		if !strings.Contains(f.Text(), s) {
			t.Errorf("%q is lost in\n%s", s, f.Text())
		}
	}
	if n := strings.Count(f.Text(), "ftdx10 "); n != 1 {
		t.Errorf("ftdx10 appears %d times", n)
	}
}

func TestSetRefusesHash(t *testing.T) {
	if Parse("").Set("call", "a#b") == nil {
		t.Error("a value with # would be cut off when read")
	}
}

func TestSaveKeepsOldFileWhenCheckFails(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sdr-nanny.conf")
	os.WriteFile(p, []byte(sample), 0o644)
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Set("rx888", "false")
	err = f.Save(p, func(tmp string) error { return errors.New(tmp + ", Zeile 1: nein") })
	if err == nil || strings.Contains(err.Error(), ".neu") {
		t.Errorf("error %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != sample {
		t.Error("the file was changed")
	}
	if err := f.Save(filepath.Join(filepath.Dir(p), "fehlt", "x"), nil); err == nil || !strings.Contains(err.Error(), "Ransomware") {
		t.Errorf("unverständlich: %v", err)
	}
	if err := blocked(p, errors.New("Platte voll")); strings.Contains(err.Error(), "Ransomware") {
		t.Errorf("irreführend: %v", err)
	}
	if err := f.Save(p, nil); err != nil {
		t.Fatal(err)
	}
	if g, _ := Load(p); g.Values()["rx888"] != "false" {
		t.Error("not saved")
	}
	if _, err := os.Stat(p + ".neu"); err == nil {
		t.Error("the temporary file is left")
	}
}

func TestApply(t *testing.T) {
	d := map[string]string{"rx888": "true", "ftdx10": "", "ftdx10-tx": "false", "web": ":8073"}
	f := Parse("rx888 = 0\nftdx10 = COM5 # Enhanced\n#ftdx10-tx = true\n")
	if err := f.Apply(map[string]string{"rx888": "true", "ftdx10": "", "ftdx10-tx": "true", "web": ""}, d); err != nil {
		t.Fatal(err)
	}
	m := f.Values()
	if w, ok := m["web"]; !ok || w != "" || m["ftdx10-tx"] != "true" || len(m) != 2 {
		t.Errorf("file is now\n%s", f.Text())
	}
	if f.Apply(map[string]string{"quatsch": "1"}, d) == nil {
		t.Error("an unknown option was accepted")
	}
}

func TestDisableUnknown(t *testing.T) {
	f := Parse("# Kopf\nquatsch = 1\nUnsinn\nrx888 = true # ja\n")
	d := map[string]string{"rx888": "true"}
	if u := f.Unknown(d); len(u) != 2 {
		t.Fatalf("unknown: %q", u)
	}
	f.Disable(d)
	if len(f.Unknown(d)) != 0 || !strings.Contains(f.Text(), "#quatsch = 1") || f.Values()["rx888"] != "true" {
		t.Errorf("file is now\n%s", f.Text())
	}
}

// TestRenamed: a file of version 3.13 goes on working, and is written with the new names.
func TestRenamed(t *testing.T) {
	f := Parse("flexradio-bridge = true # für andere\nflexradio-bridge-port = 9000\n")
	if v := f.Values(); v["openwebrx-server"] != "true" || v["openwebrx-server-port"] != "9000" || len(v) != 2 {
		t.Errorf("%v", v)
	}
}
