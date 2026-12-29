package main

import (
	"flag"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"rx888flex/flex"
	"rx888flex/rig"
	"rx888flex/sound"
)

// icomFlags are the settings of one Icom; all models have the same ones.
type icomFlags struct {
	model                 rig.IcomModel
	on                    *toggle
	key                   string // prefix of the settings, e.g. ic7300
	port, addr, cw, audio *string
	rate, limit           *int
	tx                    *bool
	gain, trim            *float64
	rx                    *string
	civ                   byte
	lan, user, password   *string // only of radios with a network server
}

func (f *icomFlags) define(fs *flag.FlagSet, m rig.IcomModel) {
	f.model, f.key = m, strings.ToLower(m.Name)
	n := m.Name
	f.on = newToggle(fs, f.key+"-on", n+" benutzen (sonst, sobald "+f.key+" gesetzt ist)")
	f.port = fs.String(f.key, "", n+": Schnittstelle für CI-V (COM7)")
	f.rate = fs.Int(f.key+"-rate", 19200, "CI-V-Rate wie im Gerätemenü")
	f.addr = fs.String(f.key+"-addr", "", fmt.Sprintf("CI-V-Adresse des Geräts, hexadezimal (sonst %02X)", m.Addr))
	f.tx = fs.Bool(f.key+"-tx", false, "Senden über den "+n+" erlauben (ohne das folgt er nur)")
	f.limit = fs.Int(f.key+"-tx-limit", 180, "längste Sendedauer in Sekunden, danach schaltet das Programm auf Empfang")
	f.cw = fs.String(f.key+"-cw", "", "CW-Tastung: DTR oder RTS der CI-V-Schnittstelle oder eine eigene Schnittstelle (COM8)")
	f.audio = fs.String(f.key+"-audio", "", "Wiedergabegerät für das Sende-Audio (Teil des Namens)")
	f.rx = fs.String(f.key+"-rx", "", "Aufnahmegerät mit dem Empfangston des Geräts (Teil des Namens); macht den "+n+" auch zum Empfänger")
	f.trim = fs.Float64(f.key+"-trim", 0, "Pegelkorrektur in dB für S-Meter und Panadapter")
	if m.HasLAN() {
		f.lan = fs.String(f.key+"-lan", "", n+" über das Netzwerk statt "+f.key+": IP-Adresse des Geräts")
		f.user = fs.String(f.key+"-lan-user", "", "Benutzername, wie im Gerät unter Network User eingetragen")
		f.password = fs.String(f.key+"-lan-password", "", "Kennwort dazu; es steht lesbar in der sdr-nanny.conf")
	} else {
		f.lan, f.user, f.password = new(string), new(string), new(string)
	}
	f.gain = fs.Float64(f.key+"-audio-gain", -12, "Pegel des Sende-Audios in dB")
}

// used tells whether the radio is configured, receives whether it is a receiver, too.
func (f *icomFlags) used() bool     { return *f.port != "" || *f.lan != "" }
func (f *icomFlags) receives() bool { return *f.rx != "" || *f.lan != "" }

func (f *icomFlags) check() error {
	if f.on.set && !f.on.on {
		*f.port, *f.lan, *f.tx, *f.cw, *f.audio, *f.rx = "", "", false, "", "", ""
	} else if f.on.set && !f.used() {
		if f.model.HasLAN() {
			return fmt.Errorf("%s: bitte die CI-V-Schnittstelle auswählen (%s = COM…) oder die IP-Adresse eintragen (%s-lan)", f.model.Name, f.key, f.key)
		}
		return fmt.Errorf("%s: bitte die CI-V-Schnittstelle auswählen (%s = COM…)", f.model.Name, f.key)
	}
	if !f.used() {
		if *f.tx || *f.cw != "" || *f.audio != "" || *f.rx != "" {
			return fmt.Errorf("%[1]s-tx, %[1]s-cw, %[1]s-audio und %[1]s-rx brauchen %[1]s = COM…", f.key)
		}
		return nil
	}
	if c := strings.ToUpper(*f.cw); c == "DTR" || c == "RTS" {
		if *f.lan != "" {
			return fmt.Errorf("%s-cw: über das Netzwerk gibt es kein DTR und RTS, dafür eine eigene Schnittstelle an der Tastenbuchse angeben", f.key)
		}
		if !f.model.HasUSBKey {
			return fmt.Errorf("%s-cw: der %s hat keine CW-Tastung über DTR oder RTS, dafür eine eigene Schnittstelle angeben", f.key, f.model.Name)
		}
		*f.cw = c
	}
	if *f.lan != "" && (*f.user == "" || *f.password == "") {
		return fmt.Errorf("%[1]s-lan braucht auch %[1]s-lan-user und %[1]s-lan-password, wie im Gerät unter Network User eingetragen", f.key)
	}
	if a := strings.TrimSuffix(strings.ToLower(*f.addr), "h"); a != "" {
		v, err := strconv.ParseUint(a, 16, 8)
		if err != nil || v < 1 || v > 0xDF {
			return fmt.Errorf("%s-addr: %q ist keine CI-V-Adresse (01 bis DF)", f.key, *f.addr)
		}
		f.civ = byte(v)
	}
	return nil
}

// attach adds the transceiver to the server; nil if it is not configured. face offers its receiver at a real FlexRadio, too.
func (f *icomFlags) attach(s *flex.Server, face func(*flex.Source), stop <-chan struct{}) *rig.Icom {
	if !f.used() {
		return nil
	}
	t := s.AddTRX(f.model.Name, *f.tx)
	r := &rig.Icom{Model: f.model, Port: *f.port, Baud: *f.rate, Addr: f.civ, TX: *f.tx, CW: *f.cw,
		TXLimit: time.Duration(min(max(*f.limit, 5), 600)) * time.Second, Changed: t.Changed, Keyed: t.Keyed}
	where := *f.port
	if *f.lan != "" {
		where = *f.lan
		r.LAN = &rig.IcomLAN{Addr: *f.lan, User: *f.user, Password: *f.password, TX: *f.tx}
	}
	t.SetRig(r)
	if f.receives() {
		rx := r.Receive()
		rx.Trim = *f.trim
		src := s.AddDirect(t, rx)
		rx.Online = src.SetOnline
		if f.model.HasScope() {
			face(src)
		}
		record := (&sound.In{Name: *f.rx}).Run
		if r.LAN != nil {
			record = r.LAN.Record
		}
		go src.RunAudio(record, stop)
		log.Printf("%s empfängt auch selbst (RX-Antenne %s)", f.model.Name, src.Name)
	}
	if !*f.tx {
		log.Printf("%s an %s – folgt nur, Senden gesperrt (%s-tx = true schaltet es frei)", f.model.Name, where, f.key)
		return r
	}
	if r.LAN != nil {
		t.SetMic(r.LAN, *f.gain, rig.LANDelay)
	} else if r.WantUSB = *f.audio != ""; r.WantUSB {
		o := &sound.Out{Name: *f.audio}
		t.SetMic(o, *f.gain, sound.Delay)
		go o.Run(stop)
	}
	log.Printf("%s an %s – SENDEN ERLAUBT, höchstens %v am Stück", f.model.Name, where, r.TXLimit)
	return r
}
