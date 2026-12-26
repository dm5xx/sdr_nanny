// Command rx888flex turns an RX888 mk2 on USB into a FlexRadio on the network,
// so AetherSDR can use it.
//
// Copyright (C) 2026. Licence: GPL-3.0-or-later, see LICENSE and NOTICE.md.
package main

import (
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"rx888flex/airspyhf"
	"rx888flex/dsp"
	"rx888flex/firmware"
	"rx888flex/flex"
	"rx888flex/rig"
	"rx888flex/rx888"
	"rx888flex/sdrplay"
	"rx888flex/sim"
	"rx888flex/sound"
	"rx888flex/sunsdr"
)

var build = "dev"

// hw adapts the real device to the server's view of a front end.
type hw struct{ *rx888.Device }

func (h hw) NetGain() float64      { return math.Float64frombits(h.Net.Load()) }
func (h hw) FullScaleDBm() float64 { return rx888.FullScaleDBm }
func (h hw) GainRange() (int, int) { return rx888.GainMin, rx888.GainMax }

// program is one set of options: what main itself needs, and the rest as functions.
type program struct {
	conf                *string
	ver, sounds, bench  *bool
	app, describe, save *bool // for the window (app/)
	directory, update   *string
	simulate            *bool
	measure             func()
	check               func() error // do the options fit together?
	// run works until quit is closed and leaves every device in a safe state; ready gets the server early on.
	run func(quit <-chan struct{}, ready func(*flex.Server)) error
}

func main() {
	fs := flag.NewFlagSet("sdr-nanny", flag.ExitOnError)
	p := define(fs)
	fs.Parse(os.Args[1:])
	err := readConfig(fs, *p.conf)
	if err == nil && fs.NArg() > 0 { // e.g. "-rx888 false": everything after it was ignored
		err = fmt.Errorf("unverständliche Angabe %q beim Start (Schreibweise: -name=wert)", fs.Arg(0))
	}
	switch {
	case *p.ver:
		fmt.Println("SDR-Nanny", build, runtime.GOOS, runtime.GOARCH)
		return
	case *p.describe:
		describe(confPath(*p.conf), *p.simulate)
		return
	case *p.save:
		saveChanges(confPath(*p.conf), *p.simulate)
		return
	case *p.directory != "":
		printDirectory(*p.directory)
		return
	case *p.update != "":
		runUpdate(*p.update)
		return
	case *p.sounds:
		fmt.Println("Wiedergabe (…-audio):")
		for _, n := range sound.Names() {
			fmt.Println("  " + n)
		}
		fmt.Println("Aufnahme (ic…-rx):")
		for _, n := range sound.InNames() {
			fmt.Println("  " + n)
		}
		return
	}
	log.SetFlags(log.Ltime)
	debug.SetGCPercent(200)
	// Before anything can transmit: unasked, Go lets Windows end the process at logoff without any cleanup.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	if *p.app {
		var to io.Writer = os.Stderr
		if d := os.Getenv("SDR_NANNY_RECORD"); d != "" { // see sunsdr/record.go
			if f, e := os.OpenFile(filepath.Join(d, "protokoll.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); e == nil {
				to = io.MultiWriter(os.Stderr, f)
			}
		}
		os.Exit(serveApp(p, err, sig, os.Stdin, os.Stdout, to))
	}
	if err != nil {
		fatal(err)
	}
	if *p.bench {
		if err := dsp.SelfTest(); err != nil {
			fatal(err)
		}
		p.measure()
		return
	}
	quit := make(chan struct{})
	go func() { <-sig; close(quit) }()
	if err := p.run(quit, func(*flex.Server) {}); err != nil {
		fatal(err)
	}
}

// define declares the options; their names are the keys of sdr-nanny.conf.
func define(fs *flag.FlagSet) *program {
	host, _ := os.Hostname()
	conf := fs.String("config", "", "Konfigurationsdatei (sonst sdr-nanny.conf neben dem Programm)")
	name := fs.String("name", "SDR-Nanny", "Name des Radios in AetherSDR")
	call := fs.String("call", "SDR-NANNY", "Rufzeichen, das das Radio meldet")
	ip := fs.String("ip", "", "nur diese eigene IP-Adresse benutzen (sonst alle)")
	port := fs.Int("port", 4992, "TCP-Port")
	announce := fs.String("announce", "", "weitere Rechner (IP, Komma-Liste), denen das Radio gemeldet wird, z. B. über VPN")
	nsl := fs.Int("slices", 8, "höchste Zahl gleichzeitiger Slices/Panadapter (1..8)")
	web := fs.String("web", ":8073", "Adresse der Statusseite, leer = aus")
	owrx := fs.String("openwebrx", "", "OpenWebRX-Empfänger im Internet (Adressen, Komma-Liste); jeder erscheint als Web-888 auf Port 8074, 8075, …")
	kiwi := fs.String("kiwi", "", "KiwiSDR und Web-888 im Internet als RX-Antennen (NAME@Adresse, Komma-Liste)")

	useRX := newToggle(fs, "rx888", "RX888 mk2 benutzen")
	gain := fs.String("rx888-gain", "auto", "HF-Verstärkung des RX888 in dB (-30..34) oder auto")
	six := fs.Bool("rx888-6m", false, "122,88 MS/s statt 61,44 MS/s: Empfang bis 60 MHz, doppelte Rechenlast")
	ppm := fs.Float64("rx888-ppm", 0, "Frequenzkorrektur in ppm (positiv, wenn der Takt zu schnell läuft)")
	trim := fs.Float64("rx888-trim", 0, "Pegelkorrektur in dB für S-Meter und Panadapter")
	dither := fs.Bool("rx888-dither", false, "Dither des A/D-Wandlers einschalten")
	bias := fs.Bool("rx888-bias", false, "Fernspeisung (Bias-T) am HF-Eingang einschalten")
	fw := fs.String("rx888-firmware", "", "andere Firmware-Datei für den RX888")

	rspOn := newToggle(fs, "sdrplay-on", "SDRplay benutzen (sonst, sobald sdrplay gesetzt ist)")
	rsp := fs.String("sdrplay", "", "SDRplay-Empfänger: duo, rsp1, rsp2, dx, auto oder die Seriennummer")
	rspAnt := fs.String("sdrplay-ant", "A", "Eingang: A, B (50 Ohm), HiZ (RSPduo, RSP2) oder C (RSPdx)")
	rspGain := fs.String("sdrplay-gain", "auto", "HF-Verstärkung des SDRplay in dB (-40..40) oder auto")
	rspTrim := fs.Float64("sdrplay-trim", 0, "Pegelkorrektur des SDRplay in dB")
	rspPPM := fs.Float64("sdrplay-ppm", 0, "Frequenzkorrektur des SDRplay in ppm")

	airspys := make([]airspyFlags, len(airspyhf.Models))
	for i, m := range airspyhf.Models {
		airspys[i].define(fs, m)
	}

	flexOn := newToggle(fs, "flexradio-on", "echtes FlexRadio durchreichen (sonst, sobald flexradio gesetzt ist)")
	flexAddr := fs.String("flexradio", "", "echtes FlexRadio: auto oder die IP-Adresse; es erscheint in AetherSDR als zweites Radio")
	flexPort := fs.Int("flexradio-port", 4994, "TCP-Port, auf dem AetherSDR das FlexRadio hier findet")
	bridgeOn := fs.Bool("flexradio-bridge", false, "das durchgereichte FlexRadio auch als OpenWebRX anbieten; Hörer folgen dem Panadapter von AetherSDR")
	bridgePort := fs.Int("flexradio-bridge-port", 8063, "TCP-Port für OpenWebRX-Hörer und Browser")
	bridgeUsers := fs.Int("flexradio-bridge-users", 4, "höchste Zahl gleichzeitiger OpenWebRX-Hörer (1..16)")
	flexRecord := fs.Bool("flexradio-record", false, "Gespräch mit dem FlexRadio ohne persönliche Angaben aufzeichnen")

	ftdxOn := newToggle(fs, "ftdx10-on", "FTDX10 benutzen (sonst, sobald ftdx10 gesetzt ist)")
	ftdx := fs.String("ftdx10", "", "FTDX10: CAT-Schnittstelle (COM5; der Enhanced COM Port)")
	catRate := fs.Int("ftdx10-cat-rate", 38400, "CAT-Rate wie im Gerätemenü")
	txOn := fs.Bool("ftdx10-tx", false, "Senden über den FTDX10 erlauben (ohne das folgt er nur)")
	txLimit := fs.Int("ftdx10-tx-limit", 180, "längste Sendedauer in Sekunden, danach schaltet das Programm auf Empfang")
	cwPort := fs.String("ftdx10-cw", "", "Schnittstelle für die CW-Tastung (COM6; der Standard COM Port)")
	micOut := fs.String("ftdx10-audio", "", "Wiedergabegerät für das Sende-Audio (Teil des Namens, z. B. USB AUDIO CODEC)")
	micGain := fs.Float64("ftdx10-audio-gain", -12, "Pegel des Sende-Audios in dB")

	icoms := make([]icomFlags, len(rig.IcomModels))
	for i, m := range rig.IcomModels {
		icoms[i].define(fs, m)
	}

	sunOn := newToggle(fs, "sunsdr-on", "SunSDR2 PRO benutzen (sonst, sobald sunsdr gesetzt ist)")
	sun := fs.String("sunsdr", "", "SunSDR2 PRO im Netz: auto (suchen) oder seine IP-Adresse")
	sunCtrl := fs.Int("sunsdr-port", sunsdr.CtrlPort, "UDP-Port des SunSDR für Befehle")
	sunData := fs.Int("sunsdr-data-port", sunsdr.StreamPort, "UDP-Port des SunSDR für Daten")
	sunAnt := fs.Int("sunsdr-ant", 1, "Antennenbuchse des SunSDR: 1 oder 2, zum Senden und beim Start auch zum Empfang")
	sunPPM := fs.Float64("sunsdr-ppm", 0, "Frequenzkorrektur des SunSDR in ppm (positiv, wenn der Takt zu schnell läuft)")
	sunTX := fs.Bool("sunsdr-tx", false, "Senden über den SunSDR2 PRO erlauben")
	sunLimit := fs.Int("sunsdr-tx-limit", 180, "längste Sendedauer in Sekunden")
	sunPower := fs.Int("sunsdr-power", 20, "Sendeleistung beim Start in Prozent der Höchstleistung")
	sunPowerTrim := fs.Float64("sunsdr-power-trim", 0, "Korrektur der angezeigten Sendeleistung des SunSDR in dB")
	sunDrive := fs.Int("sunsdr-drive", 100, "Aussteuerung des Senders (Drive) beim Start in Prozent")
	sunMic := fs.Float64("sunsdr-audio-gain", 0, "Pegel des Sende-Audios in dB")
	sunGain := fs.String("sunsdr-gain", "0", "Abschwächer/Vorverstärker des SunSDR in dB: -20, -10, 0 oder 10")
	sunTrim := fs.Float64("sunsdr-trim", 0, "Pegelkorrektur des SunSDR in dB")
	sunRef := fs.Bool("sunsdr-extref", false, "externe 10-MHz-Referenz benutzen (muss angeschlossen sein)")

	along := fs.Bool("listen-along", true, "Mithörer über Web-888 und OpenWebRX hören auch, was die eigene Station sendet")
	swrLimit := fs.Float64("swr-limit", 3, "SWR, über dem eine Sendung endet und das Senden gesperrt wird, bis es im Fenster freigegeben ist (0 = aus); für Geräte, die es messen: FTDX10, SunSDR")
	sounds := fs.Bool("list-audio", false, "Wiedergabe- und Aufnahmegeräte anzeigen und beenden")
	workers := fs.Int("workers", 0, "Rechen-Threads für die FFT (0 = automatisch)")
	simulate := fs.Bool("sim", false, "Empfänger durch künstliche Signale ersetzen")
	bench := fs.Bool("bench", false, "messen, ob der Rechner schnell genug ist, und beenden")
	app := fs.Bool("app", false, "für das Fenster: Befehle und Zustand über Ein- und Ausgabe")
	desc := fs.Bool("describe", false, "für das Fenster: alle Einstellungen als JSON ausgeben und beenden")
	save := fs.Bool("save", false, "für das Fenster: Änderungen als JSON lesen, prüfen, speichern und beenden")
	dir := fs.String("directory", "", "für das Fenster: Empfänger im Internet als JSON ausgeben und beenden (cached oder new)")
	upd := fs.String("update-run", "", "für das Fenster: nach Updates fragen (look), eins holen (fetch) oder einspielen (install) und beenden")
	updates := fs.String("update", "auto", "neue Fassungen: auto (laden und einspielen), melden (nur Bescheid sagen) oder aus")
	fs.Bool("no-browser", false, "veraltet, ohne Wirkung: das Programm öffnet keinen Browser mehr")
	ver := fs.Bool("version", false, "Version anzeigen")
	rate := func() float64 {
		if *six {
			return 122.88e6
		}
		return 61.44e6
	}
	var remotes []*flex.Remote
	rxOn := func() bool { return useRX.or(*simulate) }
	check := func() (err error) {
		if *updates != "auto" && *updates != "melden" && *updates != "aus" {
			return errors.New("update: auto, melden oder aus angeben")
		}
		// Switched off means: as if nothing were configured.
		if *rsp = strings.TrimSpace(*rsp); !rspOn.or(*rsp != "") {
			*rsp = ""
		} else if *rsp == "" {
			*rsp = "auto"
		}
		if *sun = strings.TrimSpace(*sun); !sunOn.or(*sun != "") {
			*sun = ""
			if sunOn.set {
				*sunTX = false
			}
		} else if *sun == "" {
			*sun = "auto"
		}
		if *flexAddr = strings.TrimSpace(*flexAddr); !flexOn.or(*flexAddr != "") {
			*flexAddr = ""
		} else if *flexAddr == "" {
			*flexAddr = "auto"
		}
		if *flexAddr != "" && (*flexPort < 1 || *flexPort > 65535 || *flexPort == *port) {
			return errors.New("flexradio-port: ein anderer Port als der von SDR-Nanny selbst, 1 bis 65535")
		}
		if *bridgeOn && *flexAddr != "" && (*bridgePort < 1 || *bridgePort > 65535 || *bridgePort == *port || *bridgePort == *flexPort) {
			return errors.New("flexradio-bridge-port: ein Port von 1 bis 65535, den SDR-Nanny nicht schon benutzt")
		}
		if *bridgeOn && *flexAddr != "" && (*bridgeUsers < 1 || *bridgeUsers > 16) {
			return errors.New("flexradio-bridge-users: 1 bis 16 angeben")
		}
		if ftdxOn.set && !ftdxOn.on {
			*ftdx, *cwPort, *micOut, *txOn = "", "", "", false
		} else if ftdxOn.set && *ftdx == "" {
			return errors.New("FTDX10: bitte die CAT-Schnittstelle auswählen (ftdx10 = COM…)")
		}
		for i := range icoms {
			if err := icoms[i].check(); err != nil {
				return err
			}
		}
		taken := []string{"RX888", "SDRPLAY", "FTDX10", "SUNSDR", "SUNSDR-1", "SUNSDR-2"}
		for i := range airspys {
			if err := airspys[i].check(); err != nil {
				return err
			}
			taken = append(taken, airspys[i].model.Antenna)
		}
		for _, m := range rig.IcomModels {
			taken = append(taken, m.Name)
		}
		if remotes, err = flex.ParseRemotes(*kiwi, taken...); err != nil {
			return err
		}
		if (*micOut != "" || *cwPort != "" || *txOn) && *ftdx == "" {
			return errors.New("ftdx10-tx, ftdx10-cw und ftdx10-audio brauchen ftdx10 = COM…")
		}
		if *swrLimit != 0 && !(*swrLimit >= 1.5 && *swrLimit <= 10) {
			return errors.New("swr-limit: 1.5 bis 10, oder 0 für aus")
		}
		if *sun != "" && (*sunCtrl == *sunData || min(*sunCtrl, *sunData) < 1 || max(*sunCtrl, *sunData) > 65535) {
			return errors.New("sunsdr-port und sunsdr-data-port: zwei verschiedene Ports von 1 bis 65535 angeben")
		}
		if *sun != "" && *sunAnt != 1 && *sunAnt != 2 {
			return errors.New("sunsdr-ant: 1 oder 2 angeben")
		}
		if *sun != "" && !(math.Abs(*sunPPM) <= 200) {
			return errors.New("sunsdr-ppm: höchstens 200 ppm")
		}
		if *sun != "" && !(math.Abs(*sunPowerTrim) <= 10) {
			return errors.New("sunsdr-power-trim: höchstens 10 dB")
		}
		if *sunTX && *sun == "" {
			return errors.New("sunsdr-tx braucht sunsdr = auto oder die IP-Adresse des Geräts")
		}
		for _, g := range []struct {
			used bool
			gain string
		}{{rxOn(), *gain}, {*rsp != "", *rspGain}, {*sun != "", *sunGain}} {
			if _, _, err := parseGain(g.gain); g.used && err != nil {
				return err
			}
		}
		return nil
	}
	run := func(quit <-chan struct{}, ready func(*flex.Server)) (err error) {
		if err := dsp.SelfTest(); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		receivers := *flexAddr != "" || rxOn() || *rsp != "" || *sun != "" || len(remotes) > 0
		for i := range airspys {
			receivers = receivers || airspys[i].on.or(false)
		}
		for i := range icoms {
			receivers = receivers || *icoms[i].rx != ""
		}
		if !receivers {
			return errNoReceiver
		}
		rate := rate()
		icomTX := false
		for i := range icoms {
			icomTX = icomTX || *icoms[i].tx
		}
		h := fnv.New32a()
		h.Write([]byte(host + *name))
		sn := h.Sum32()
		cfg := flex.Config{
			Name: clean(*name), Callsign: clean(*call), Model: "FLEX-6700R", IP: *ip, Port: *port,
			Serial:      fmt.Sprintf("0888-%04d-6700-%04d", sn>>16%10000, sn&0xFFFF%10000),
			Announce:    strings.Split(*announce, ","),
			MaxSlices:   min(max(*nsl, 1), 8),
			ListenAlong: *along,
			SWRLimit:    *swrLimit,
		}
		if *txOn || *sunTX || icomTX {
			cfg.Model = "FLEX-6700"
		}
		log.Printf("SDR-Nanny %s", build)
		stop := make(chan struct{})
		s := flex.New(cfg)
		var used []device // they have to be left in a safe state
		start := func(name string, owed func() bool, f func()) {
			c := make(chan struct{})
			used = append(used, device{name, c, owed})
			go func() { f(); close(c) }()
		}
		// The radio must hear "receive", and the receivers be left idle, before we go.
		defer func() {
			close(stop)
			err = errors.Join(err, await(used, 8500*time.Millisecond))
			s.Close()
		}()

		type runner func(func([]int16), func(bool), <-chan struct{})
		source := func(name string, fs, trim float64, gain string, fe flex.FrontEnd, run runner, workers int, owed func() bool) *flex.Source {
			r := s.AddSource(name, fs, trim, fe, workers)
			if g, auto, _ := parseGain(gain); auto { // check has seen it
				r.SetGain(r.StartGain())
				r.EnableAutoGain()
			} else {
				r.SetGain(g)
			}
			start(name, owed, func() { run(r.Sink, r.SetOnline, stop) })
			go watchLoad(r, stop)
			return r
		}
		var hf *flex.Source // on the port of the status page
		face := func(below int, name string, r *flex.Source) {
			if *web != "" {
				go serveFace(*web, below, name, r)
			}
		}
		if rxOn() {
			var fe flex.FrontEnd
			var run runner
			if *simulate {
				d := &sim.Source{Rate: rate}
				fe, run = d, d.Run
			} else {
				img := firmware.Image
				if *fw != "" {
					b, err := os.ReadFile(*fw)
					if err != nil {
						return err
					}
					img = b
				}
				d := &rx888.Device{Rate: uint32(rate), Firmware: img, Dither: *dither, BiasTee: *bias}
				fe, run = hw{d}, d.Run
			}
			hf = source("RX888", rate*(1+*ppm*1e-6), *trim, *gain, fe, run, *workers, nil)
		}
		if *rsp != "" {
			ant := "SDRPLAY"
			if *ftdx != "" {
				ant = "FTDX10" // it sits on the transceiver's RF tap
			}
			var fe flex.FrontEnd
			var run runner
			if *simulate {
				d := &sim.IQ{Rate: sdrplay.Rate}
				var conv sdrplay.Real
				fe, run = d, func(sink func([]int16), on func(bool), stop <-chan struct{}) {
					d.Run(func(i, q []int16) { sink(conv.Convert(i, q)) }, on, stop)
				}
			} else {
				d, err := sdrplay.New(*rsp, *rspAnt, *rspPPM)
				if err != nil {
					return err
				}
				fe, run = d, d.Run
			}
			face(1, "SDRplay", source(ant, 2*sdrplay.Rate, *rspTrim, *rspGain, fe, run, 2, nil)) // the tuner corrects ppm itself
		}
		for i := range airspys {
			if f := &airspys[i]; f.on.or(false) {
				var others []airspyhf.Model
				for k := range airspys {
					if k != i && airspys[k].on.or(false) {
						others = append(others, airspys[k].model)
					}
				}
				fe, run := f.open(*simulate, others)
				face(2+i, f.model.Name, source(f.model.Antenna, airspyhf.Out, *f.trim, *f.gain, fe, run, 1, nil))
			}
		}
		if *ftdx != "" {
			t := s.AddTRX("FTDX10", *txOn)
			r := &rig.FTDX10{Port: *ftdx, Baud: *catRate, TXLimit: time.Duration(min(max(*txLimit, 5), 600)) * time.Second,
				Changed: t.Changed, Keyed: t.Keyed}
			t.SetRig(r)
			if *txOn {
				r.CWPort = *cwPort
				if r.WantUSB = *micOut != ""; r.WantUSB {
					o := &sound.Out{Name: *micOut}
					t.SetMic(o, *micGain, sound.Delay)
					go o.Run(stop)
				}
				log.Printf("FTDX10 an %s – SENDEN ERLAUBT, höchstens %d s am Stück", *ftdx, *txLimit)
			} else {
				log.Printf("FTDX10 an %s – folgt nur, Senden gesperrt (ftdx10-tx = true schaltet es frei)", *ftdx)
			}
			start("FTDX10", r.Owed, func() { r.Run(stop) })
		}
		for i := range icoms {
			if r := icoms[i].attach(s, func(src *flex.Source) { face(5+i, icoms[i].model.Name, src) }, stop); r != nil {
				start(r.Model.Name, r.Owed, func() { r.Run(stop) })
			}
		}
		if *sun != "" {
			t := s.AddTRX("SUNSDR", *sunTX)
			r := sunsdr.New(*sun)
			r.Ctrl, r.Stream = *sunCtrl, *sunData
			r.Antenna, r.TXAntenna, r.PPM, r.PowerTrim = *sunAnt, *sunAnt, *sunPPM, *sunPowerTrim
			r.Local, r.ExtRef, r.TX = *ip, *sunRef, *sunTX
			r.TXLimit = time.Duration(min(max(*sunLimit, 5), 600)) * time.Second
			r.Ready, r.Keyed = t.Ready, t.Keyed
			r.SetPower(*sunPower)
			r.SetDrive(*sunDrive)
			t.SetRig(r)
			if *sunTX {
				t.SetMic(r, *sunMic, sunsdr.Delay)
				log.Printf("SunSDR2 PRO – SENDEN ERLAUBT, höchstens %d s am Stück", *sunLimit)
			}
			face(4, "SunSDR2 PRO", source("SUNSDR", sunsdr.Out, *sunTrim, *sunGain, r, r.Run, 1, r.Owed))
		}
		if *flexAddr != "" {
			r := &flex.Relay{Radio: *flexAddr, Port: *flexPort}
			if *flexRecord {
				dir, err := os.UserCacheDir()
				if err != nil {
					return err
				}
				r.Record = filepath.Join(dir, "SDR-Nanny")
			}
			if *bridgeOn {
				r.Bridge = &flex.Bridge{Relay: r, Name: *name + " FlexRadio", Port: *bridgePort, Users: *bridgeUsers}
			}
			s.AddRelay(r)
			start("FlexRadio", r.Owed, func() { r.Run(stop) })
			if r.Bridge != nil {
				start("OpenWebRX-Port", nil, func() { r.Bridge.Run(stop) })
			}
		}
		for _, k := range remotes { // after the own receivers: these are preferred
			src := s.AddRemote(k)
			go src.Play(k.Pull, stop)
			start(k.Name, nil, func() { k.Run(stop) })
		}
		real := !*simulate || *ftdx != "" || *sun != ""
		for i := range icoms {
			real = real || *icoms[i].port != ""
		}
		if real { // a pure simulation computes a lot and has no device whose samples could get lost
			raisePriority()
		}
		if *web != "" {
			go serveWeb(*web, s, hf)
		}
		for i, u := range strings.Split(*owrx, ",") {
			if u = strings.TrimSpace(u); u != "" {
				go serveOWRX(8074+i, u)
			}
		}
		ready(s)
		errc := make(chan error, 1)
		go func() { errc <- s.Run() }()
		select {
		case <-quit:
			log.Print("beende …")
			return nil
		case err := <-errc:
			return err
		}
	}
	return &program{conf: conf, ver: ver, sounds: sounds, bench: bench, app: app, describe: desc, save: save, directory: dir, update: upd, simulate: simulate,
		measure: func() { runBench(rate(), *workers) }, check: check, run: run}
}

// device is one that works until the program ends; owed, if it can transmit, tells afterwards that it may still do so.
type device struct {
	name string
	done <-chan struct{}
	owed func() bool
}

// await waits for the devices and names those of which nobody knows that they are on receive.
func await(l []device, limit time.Duration) error {
	late := time.After(limit)
	var bad []string
	for _, d := range l {
		select {
		case <-d.done:
		default:
			select {
			case <-d.done:
			case <-late:
				late = closed // for the others, too
				log.Printf("%s wird nicht rechtzeitig fertig", d.name)
				if d.owed != nil {
					bad = append(bad, d.name)
				}
				continue
			}
		}
		if d.owed != nil && d.owed() {
			bad = append(bad, d.name)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s: Empfang nicht bestätigt – bitte am Gerät nachsehen, ob es noch sendet", strings.Join(bad, ", "))
	}
	return nil
}

var closed = func() <-chan time.Time { c := make(chan time.Time); close(c); return c }()

// parseGain reads a gain setting: a number in dB or "auto".
func parseGain(s string) (db float64, auto bool, err error) {
	if strings.EqualFold(s, "auto") {
		return 0, true, nil
	}
	if db, err = strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64); err != nil {
		err = fmt.Errorf("Verstärkung %q ist weder eine Zahl noch auto", s)
	}
	return
}

// watchLoad tells the log when the machine or the USB link cannot keep up.
func watchLoad(r *flex.Source, stop <-chan struct{}) {
	var was bool
	var b0, l0 int64
	for {
		select {
		case <-stop:
			return
		case <-time.After(10 * time.Second):
		}
		on, b, l := r.Load()
		if n := b - b0; was && on && n > 0 {
			if l > l0 {
				log.Printf("[%s] Rechner zu langsam: %.1f %% der Daten verworfen", r.Name, 100*float64(l-l0)/float64(n))
			}
			if got := float64(n) * dsp.Hop / 10; got < .97*r.FS {
				log.Printf("[%s] nur %.0f %% der Daten angekommen – USB-Buchse, Kabel und Hub prüfen", r.Name, 100*got/r.FS)
			}
		}
		was, b0, l0 = on, b, l
	}
}

func clean(s string) string {
	s = strings.Join(strings.Fields(s), "_")
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' || r == '=' || r == '|' || r == ',' {
			return -1
		}
		return r
	}, s)
}

// confPath is the file named with -config, else the one next to the program.
func confPath(path string) string {
	if path != "" {
		return path
	}
	if e, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(e), "sdr-nanny.conf")
	}
	return "sdr-nanny.conf"
}

// readConfig applies "name = value" lines for every option not on the command
// line. Without -config, a missing file is fine.
func readConfig(fs *flag.FlagSet, path string) error {
	files := []string{path}
	if path == "" {
		files = []string{confPath("")}
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			if path != "" {
				return err
			}
			continue
		}
		for n, l := range strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
			l, _, _ = strings.Cut(l, "#")
			if l = strings.TrimSpace(l); l == "" {
				continue
			}
			k, v, ok := strings.Cut(l, "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if !ok || fs.Lookup(k) == nil || k == "config" {
				return fmt.Errorf("%s, Zeile %d: unbekannte Einstellung %q", p, n+1, l)
			}
			if set[k] {
				continue
			}
			if err := fs.Set(k, v); err != nil {
				return fmt.Errorf("%s, Zeile %d: %w", p, n+1, err)
			}
		}
		return nil
	}
	return nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "Fehler:", err)
	if runtime.GOOS == "windows" { // a double-clicked window would vanish
		fmt.Fprintln(os.Stderr, "\nMit der Eingabetaste schließen.")
		fmt.Scanln()
	}
	os.Exit(1)
}

func runBench(rate float64, workers int) {
	fmt.Printf("Teste %d Sekunden mit 4 Slices und 2 Panadaptern bei %.2f MS/s …\n", 5, rate/1e6)
	one, all := dsp.Bench(rate, workers, 5*time.Second)
	fmt.Printf("Benötigt etwa %.0f %% eines Kerns; mit allen Rechen-Threads schafft der Rechner das %.1f-Fache der Echtzeit.\n", 100/one, all)
	switch {
	case all > 1.6:
		fmt.Println("Ergebnis: reicht gut aus.")
	case all > 1.15:
		fmt.Println("Ergebnis: reicht knapp. Nichts Rechenintensives nebenher laufen lassen.")
	default:
		fmt.Println("Ergebnis: reicht nicht für störungsfreien Empfang.")
	}
}
