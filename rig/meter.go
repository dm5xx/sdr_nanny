package rig

import (
	"errors"
	"io"
	"log"
	"strconv"
	"time"
)

// The FTDX10's own meters while it transmits. CAT Operation Reference Manual: RM4 = ALC, RM5 = PO, RM6 = SWR,
// answer P1, three digits 0 to 255, "000". The manual gives no scale. Power: measured with a
// wattmeter at an FTDX10 (7 MHz, CW, 2026-12-29). SWR: points of Hamlib users at an FTDX101D (rigs/yaesu/ftdx10.h),
// compared with our own radio only up to 1.2.
var (
	yaesuWatts = [][2]float64{{0, 0}, {38, 5.3}, {56, 10}, {87, 20.2}, {150, 50}, {207, 100}}
	yaesuSWR   = [][2]float64{{0, 1}, {26, 1.2}, {52, 1.5}, {89, 2}, {126, 3}, {173, 4}, {236, 5}, {255, 25}}
)

const noMeterHint = "Das Gerät meldet Leistung und SWR nicht – der SWR-Schutz ist ohne Wirkung"

// yaesuALC is the raw value at the right end of the ALC zone. At our FTDX10 27 was read as half the zone (CW) and
// 25 as 60 % (SSB), so it lies between 42 and 54; 43 is what another program uses.
const yaesuALC = 43

const enoughWatts = 2 // below it the SWR means nothing, as in the pauses of speech

type output struct {
	watts, swr float64
	alc        float64 // 0 to 1, -1 = not told
	at         time.Time
}

// scale interpolates between measured points and stays at the last one.
func scale(p [][2]float64, raw float64) float64 {
	for i := 1; i < len(p); i++ {
		if a, b := p[i-1], p[i]; raw <= b[0] {
			return a[1] + (b[1]-a[1])*(raw-a[0])/(b[0]-a[0])
		}
	}
	return p[len(p)-1][1]
}

// Output is what the radio measures while it transmits.
func (r *FTDX10) Output() (watts, swr float64, at time.Time, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.tx || time.Since(r.out.at) > time.Second {
		return 0, 0, time.Time{}, false
	}
	return r.out.watts, r.out.swr, r.out.at, true
}

// ALC is how far the radio's ALC meter deflects.
func (r *FTDX10) ALC() (float64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.out.alc, r.tx && time.Since(r.out.at) <= time.Second && r.out.alc >= 0
}

// readOutput asks for the meters. A radio that fails to answer three times in a row is not asked again in
// this transmission, because waiting for it delays its end.
func (r *FTDX10) readOutput(p io.ReadWriter, misses *int) error {
	if *misses >= 3 {
		return nil
	}
	defer func() {
		none := *misses >= 3
		r.mu.Lock()
		changed := none != r.noMeter && (none || *misses == 0)
		if changed {
			r.noMeter = none
		}
		r.mu.Unlock()
		if changed && none {
			log.Printf("[ftdx10] %s", noMeterHint)
		}
	}()
	var raw [2]float64
	for i, c := range []string{"RM5", "RM6"} {
		a, err := ask(p, c, true)
		if errors.Is(err, errNoAnswer) {
			*misses++
			return nil
		}
		if err != nil {
			return err
		}
		v, e := strconv.Atoi(a[:min(3, len(a))])
		if e != nil {
			*misses++
			return nil
		}
		raw[i] = float64(v)
	}
	*misses = 0
	o := output{watts: scale(yaesuWatts, raw[0]), alc: -1}
	if r.noALC < 3 {
		a, err := ask(p, "RM4", true)
		if err != nil && !errors.Is(err, errNoAnswer) {
			return err
		}
		if v, e := strconv.Atoi(a[:min(3, len(a))]); err == nil && e == nil {
			o.alc, r.noALC = min(1, float64(v)/yaesuALC), 0
		} else {
			r.noALC++
		}
	}
	o.at = time.Now()
	if o.watts >= enoughWatts {
		o.swr = scale(yaesuSWR, raw[1])
	}
	r.mu.Lock()
	r.out = o
	r.mu.Unlock()
	return nil
}
