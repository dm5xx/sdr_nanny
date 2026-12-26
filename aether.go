package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"rx888flex/airspyhf"
	"rx888flex/flex"
	"rx888flex/rig"
	"rx888flex/sunsdr"
	"rx888flex/update"
)

// aetherDevice is what AetherSDR's controls do with one kind of device, whether it is connected or not.
type aetherDevice struct {
	Maker, Title, Switch string // Maker and Switch as in settings.Group; empty: receivers on the internet
	Map                  []flex.MappingInfo
}

// aetherDevices lists every device this program supports, for the page "AetherSDR" of the window.
func aetherDevices() []aetherDevice {
	only := func(maker, title, key string) aetherDevice {
		return aetherDevice{maker, title, key, flex.DeviceMappings(flex.Samples, nil)}
	}
	l := []aetherDevice{only("RX888", "RX888", "rx888"), only("SDRplay", "SDRplay", "sdrplay-on")}
	for _, m := range airspyhf.Models {
		l = append(l, only("Airspy", m.Name, m.Key))
	}
	l = append(l, aetherDevice{"Internet", "KiwiSDR und Web-888", "", flex.DeviceMappings(flex.InternetReceiver, nil)},
		aetherDevice{"Yaesu", "FTDX10", "ftdx10-on", flex.DeviceMappings(flex.NoReception, &flex.Offer{Rig: &rig.FTDX10{}, Controls: rig.ControlNames, Mic: true})})
	sun := sunsdr.New("")
	var controls []string
	for k := range sun.Controls() {
		controls = append(controls, k)
	}
	l = append(l, aetherDevice{"Expert Electronics", "SunSDR2 PRO", "sunsdr-on", flex.DeviceMappings(flex.Samples, &flex.Offer{Rig: sun, Controls: controls, Mic: true})})
	for _, m := range rig.IcomModels {
		l = append(l, aetherDevice{"Icom", m.Name, strings.ToLower(m.Name) + "-on",
			flex.DeviceMappings(flex.OwnReceiver, &flex.Offer{Rig: &rig.Icom{Model: m}, Controls: rig.ControlNames, Mic: true})})
	}
	return l
}

// runUpdate is one step of an update for the window: "look" only asks, "fetch" gets a newer release ready, "install" puts it in place while
// the engine is stopped. SDR_NANNY_UPDATE_URL names another server (tests); the signature has to be right there, too.
func runUpdate(step string) {
	var a struct {
		update.Manifest
		Newer bool // than this program
		Ready bool // waits to be installed; after "install": is installed
		Error string
	}
	exe, err := os.Executable()
	if err == nil {
		var c *update.Client
		c, err = update.New(filepath.Dir(exe), build, os.Getenv("SDR_NANNY_UPDATE_URL"), func(ctx context.Context, engine string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			o, err := exec.CommandContext(ctx, engine, "-version").Output()
			f := strings.Fields(string(o)) // SDR-Nanny 3.8.0 windows amd64
			if err != nil || len(f) < 2 {
				return "", errors.Join(err, errors.New("keine Antwort"))
			}
			window := filepath.Join(filepath.Dir(engine), update.Window)
			if o, err := exec.CommandContext(ctx, window, "-selftest").CombinedOutput(); err != nil {
				return "", fmt.Errorf("%s: %w %s", update.Window, err, o)
			}
			return f[1], nil
		})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute) // a slow line
		defer cancel()
		switch {
		case err != nil:
		case !update.Released(build): // a build of a developer
		case step == "fetch":
			a.Manifest, a.Ready, err = c.Fetch(ctx)
			a.Newer = a.Ready
		case step == "look":
			if a.Manifest, err = c.Latest(ctx); err == nil {
				a.Newer = update.Newer(a.Version, build)
			}
		case step == "install":
			a.Version, err = c.Install(ctx)
			a.Ready = err == nil
		default:
			err = errors.New("look, fetch oder install")
		}
	}
	if err != nil {
		a.Error = err.Error()
	}
	json.NewEncoder(os.Stdout).Encode(a)
}
