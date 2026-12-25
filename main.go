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

func main() {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("sdr-nanny", flag.ExitOnError)
	conf := fs.String("config", "", "Konfigurationsdatei (sonst sdr-nanny.conf neben dem Programm)")
	name := fs.String("name", "SDR-Nanny", "Name des Radios in AetherSDR")
	call := fs.String("call", "SDR-NANNY", "Rufzeichen, das das Radio meldet")
	ip := fs.String("ip", "", "nur diese eigene IP-Adresse benutzen (sonst alle)")
	port := fs.Int("port", 4992, "TCP-Port")
	announce := fs.String("announce", "", "weitere Rechner (IP, Komma-Liste), denen das Radio gemeldet wird, z. B. über VPN")
	nsl := fs.Int("slices", 8, "höchste Zahl gleichzeitiger Slices/Panadapter (1..8)")
	web := fs.String("web", ":8073", "Adresse der Statusseite, leer = aus")
	owrx := fs.String("openwebrx", "", "OpenWebRX-Empfänger im Internet (Adressen, Komma-Liste); jeder erscheint als Web-888 auf Port 8074, 8075, …")

	useRX := fs.Bool("rx888", true, "RX888 mk2 benutzen, wenn er angeschlossen ist")
	gain := fs.String("rx888-gain", "auto", "HF-Verstärkung des RX888 in dB (-30..34) oder auto")
	six := fs.Bool("rx888-6m", false, "122,88 MS/s statt 61,44 MS/s: Empfang bis 60 MHz, doppelte Rechenlast")
	ppm := fs.Float64("rx888-ppm", 0, "Frequenzkorrektur in ppm (positiv, wenn der Takt zu schnell läuft)")
	trim := fs.Float64("rx888-trim", 0, "Pegelkorrektur in dB für S-Meter und Panadapter")
	dither := fs.Bool("rx888-dither", false, "Dither des A/D-Wandlers einschalten")
	bias := fs.Bool("rx888-bias", false, "Fernspeisung (Bias-T) am HF-Eingang einschalten")
	fw := fs.String("rx888-firmware", "", "andere Firmware-Datei für den RX888")

	rsp := fs.String("sdrplay", "", "SDRplay-Empfänger: duo, rsp1, auto oder die Seriennummer")
	rspAnt := fs.String("sdrplay-ant", "A", "Eingang des RSPduo: A, B (50 Ohm) oder HiZ")
	rspGain := fs.String("sdrplay-gain", "auto", "HF-Verstärkung des SDRplay in dB (-40..40) oder auto")
	rspTrim := fs.Float64("sdrplay-trim", 0, "Pegelkorrektur des SDRplay in dB")
	rspPPM := fs.Float64("sdrplay-ppm", 0, "Frequenzkorrektur des SDRplay in ppm")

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

	sun := fs.String("sunsdr", "", "SunSDR2 PRO im Netz: auto (suchen) oder seine IP-Adresse")
	sunTX := fs.Bool("sunsdr-tx", false, "Senden über den SunSDR2 PRO erlauben")
	sunLimit := fs.Int("sunsdr-tx-limit", 180, "längste Sendedauer in Sekunden")
	sunPower := fs.Int("sunsdr-power", 20, "Sendeleistung beim Start in Prozent der Höchstleistung")
	sunMic := fs.Float64("sunsdr-audio-gain", 0, "Pegel des Sende-Audios in dB")
	sunGain := fs.String("sunsdr-gain", "0", "Abschwächer/Vorverstärker des SunSDR in dB: -20, -10, 0 oder 10")
	sunTrim := fs.Float64("sunsdr-trim", 0, "Pegelkorrektur des SunSDR in dB")
	sunRef := fs.Bool("sunsdr-extref", false, "externe 10-MHz-Referenz benutzen (muss angeschlossen sein)")

	sounds := fs.Bool("list-audio", false, "Wiedergabe- und Aufnahmegeräte anzeigen und beenden")
	workers := fs.Int("workers", 0, "Rechen-Threads für die FFT (0 = automatisch)")
	simulate := fs.Bool("sim", false, "Empfänger durch künstliche Signale ersetzen")
	bench := fs.Bool("bench", false, "messen, ob der Rechner schnell genug ist, und beenden")
	noBrowser := fs.Bool("no-browser", false, "Statusseite nicht automatisch öffnen")
	ver := fs.Bool("version", false, "Version anzeigen")
	fs.Parse(os.Args[1:])
	if err := readConfig(fs, *conf); err != nil {
		fatal(err)
	}
	if *ver {
		fmt.Println("SDR-Nanny", build, runtime.GOOS, runtime.GOARCH)
		return
	}
	if *sounds {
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
	if err := dsp.SelfTest(); err != nil {
		fatal(err)
	}
	rate := 61.44e6
	if *six {
		rate = 122.88e6
	}
	if *bench {
		runBench(rate, *workers)
		return
	}
	icomRX := false
	for i := range icoms {
		icomRX = icomRX || *icoms[i].rx != ""
	}
	if !*useRX && *rsp == "" && *sun == "" && !icomRX {
		fatal(errors.New("kein Empfänger eingestellt: rx888, sdrplay, sunsdr oder den Empfang eines Icom (z. B. ic7300-rx) einschalten"))
	}
	if (*micOut != "" || *cwPort != "" || *txOn) && *ftdx == "" {
		fatal(errors.New("ftdx10-tx, ftdx10-cw und ftdx10-audio brauchen ftdx10 = COM…"))
	}

	icomTX := false
	for i := range icoms {
		if err := icoms[i].check(); err != nil {
			fatal(err)
		}
		icomTX = icomTX || *icoms[i].tx
	}

	h := fnv.New32a()
	h.Write([]byte(host + *name))
	sn := h.Sum32()
	cfg := flex.Config{
		Name: clean(*name), Callsign: clean(*call), Model: "FLEX-6700R", IP: *ip, Port: *port,
		Serial:    fmt.Sprintf("0888-%04d-6700-%04d", sn>>16%10000, sn&0xFFFF%10000),
		Announce:  strings.Split(*announce, ","),
		MaxSlices: min(max(*nsl, 1), 8),
	}
	if *sunTX && *sun == "" {
		fatal(errors.New("sunsdr-tx braucht sunsdr = auto oder die IP-Adresse des Geräts"))
	}
	if *txOn || *sunTX || icomTX {
		cfg.Model = "FLEX-6700"
	}
	log.Printf("SDR-Nanny %s", build)
	stop := make(chan struct{})
	s := flex.New(cfg)
	var ended []chan struct{} // devices that have to be left in a safe state
	start := func(f func()) {
		c := make(chan struct{})
		ended = append(ended, c)
		go func() { f(); close(c) }()
	}

	type runner func(func([]int16), func(bool), <-chan struct{})
	source := func(name string, fs, trim float64, gain string, fe flex.FrontEnd, run runner, workers int) {
		r := s.AddSource(name, fs, trim, fe, workers)
		if strings.EqualFold(gain, "auto") {
			r.SetGain(r.StartGain())
			r.EnableAutoGain()
		} else {
			g, err := strconv.ParseFloat(strings.Replace(gain, ",", ".", 1), 64)
			if err != nil {
				fatal(fmt.Errorf("Verstärkung %q ist weder eine Zahl noch auto", gain))
			}
			r.SetGain(g)
		}
		start(func() { run(r.Sink, r.SetOnline, stop) })
		go watchLoad(r, stop)
	}
	if *useRX {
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
					fatal(err)
				}
				img = b
			}
			d := &rx888.Device{Rate: uint32(rate), Firmware: img, Dither: *dither, BiasTee: *bias}
			fe, run = hw{d}, d.Run
		}
		source("RX888", rate*(1+*ppm*1e-6), *trim, *gain, fe, run, *workers)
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
				fatal(err)
			}
			fe, run = d, d.Run
		}
		source(ant, 2*sdrplay.Rate, *rspTrim, *rspGain, fe, run, 2) // the tuner corrects ppm itself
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
		start(func() { r.Run(stop) })
	}
	for i := range icoms {
		if r := icoms[i].attach(s, stop); r != nil {
			start(func() { r.Run(stop) })
		}
	}
	if *sun != "" {
		t := s.AddTRX("SUNSDR", *sunTX)
		r := sunsdr.New(*sun)
		r.Local, r.ExtRef, r.TX = *ip, *sunRef, *sunTX
		r.TXLimit = time.Duration(min(max(*sunLimit, 5), 600)) * time.Second
		r.Ready, r.Keyed = t.Ready, t.Keyed
		r.SetPower(*sunPower)
		t.SetRig(r)
		if *sunTX {
			t.SetMic(r, *sunMic, sunsdr.Delay)
			log.Printf("SunSDR2 PRO – SENDEN ERLAUBT, höchstens %d s am Stück", *sunLimit)
		}
		source("SUNSDR", sunsdr.Out, *sunTrim, *sunGain, r, r.Run, 1)
	}
	raisePriority()
	if *web != "" {
		go serveWeb(*web, s, runtime.GOOS == "windows" && !*noBrowser)
	}
	for i, u := range strings.Split(*owrx, ",") {
		if u = strings.TrimSpace(u); u != "" {
			go serveOWRX(8074+i, u)
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	errc := make(chan error, 1)
	go func() { errc <- s.Run() }()
	var err error
	select {
	case <-sig:
		log.Print("beende …")
	case err = <-errc:
	}
	// The radio must hear "receive", and the receivers be left idle, before we go.
	close(stop)
	late := time.After(5 * time.Second)
	for _, c := range ended {
		select {
		case <-c:
		case <-late:
		}
	}
	if err != nil {
		fatal(err)
	}
	s.Close()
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

// readConfig applies "name = value" lines for every option not on the command
// line. Without -config, a missing file is fine.
func readConfig(fs *flag.FlagSet, path string) error {
	files := []string{path}
	if path == "" {
		files = nil
		if e, err := os.Executable(); err == nil {
			files = []string{filepath.Join(filepath.Dir(e), "sdr-nanny.conf")}
		}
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
