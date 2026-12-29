package flex

import (
	"math"
	"time"

	"rx888flex/dsp"
)

// The own signal in the panadapter of a receiver that hears nothing, or not much, of what the station transmits. It is
// laid over what the receiver delivers. What passes through here is drawn from its samples (airing). Of a transmission
// made at the radio itself only place, width and measured power are known: a line in CW, else an even block.

const (
	ownFull    = 100.0       // watts at the height of full scale
	ownLeast   = .5          // watts, below it nothing is drawn
	ownPatient = time.Second // so long samples may take to arrive before the block is drawn instead
)

// drawnSignal is a transmission of which there are no samples: Hz on the air, dB of full scale.
type drawnSignal struct {
	lo, hi float64
	db     float32
}

// recent copies the last samples of what by transmits, ok if there are any.
func (o *airing) recent(by any, x []complex64) (hz float64, ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	if by == nil || !o.on || o.by != by || !o.got || !o.cw() && now.Sub(o.fed) > 500*time.Millisecond {
		return 0, false
	}
	o.extend(now)
	if o.wr < int64(len(x)) {
		return 0, false
	}
	for i := range x {
		x[i] = o.buf[(o.wr-int64(len(x)-i))&int64(len(o.buf)-1)]
	}
	if hz = o.hz; o.mode == "RTTY" {
		hz += o.mark
	}
	return hz, true
}

// silent tells where by transmits something that does not come through here.
func (o *airing) silent(by any, wait time.Duration) (hz float64, mode string, lo, hi float64, ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.on || o.by != by || o.got || time.Since(o.since) < wait {
		return
	}
	lo, hi = o.band()
	return o.hz, o.mode, lo, hi, true
}

// onAir is the transceiver of ours that transmits, whoever keyed it; nil: none. The caller holds mu, as below.
func (s *Server) onAir() *TRX {
	if !s.txOn.Load() {
		return nil
	}
	if s.txT != nil {
		return s.txT
	}
	return s.hand
}

// drawn is the signal of t if it is made at the radio.
func (s *Server) drawn(t *TRX) *drawnSignal {
	if t == nil {
		return nil
	}
	w, _, ok := s.shown(t)
	if !ok || w < ownLeast {
		return nil
	}
	if a, has := t.rig.(aside); has && a.Aside() {
		return nil
	}
	wait := ownPatient
	if s.txT == nil {
		wait = 0 // keyed at the radio: nothing will come
	}
	hz, mode, lo, hi, ok := s.air.silent(t, wait)
	if !ok {
		return nil
	}
	if c, has := t.rig.(Mapper); has && hi != lo {
		v := c.Controls()
		if a, b := float64(v[FilterLow]), float64(v[FilterHigh]); b > a && a >= 0 {
			switch mode {
			case "USB", "DIGU":
				lo, hi = a, b
			case "LSB", "DIGL":
				lo, hi = -b, -a
			}
		}
	}
	return &drawnSignal{hz + lo, hz + hi, float32(min(0, 10*math.Log10(w/ownFull)))}
}

// render writes the span centred on c; a line is at least one point wide.
func (d *drawnSignal) render(c, span float64, db []float32) {
	step := span / float64(len(db))
	at := func(hz float64) int { return int(math.Floor((hz - c + span/2) / step)) }
	a, b := at(d.lo), at(d.hi)
	for i := range db {
		db[i] = -200
		if i >= a && i <= b {
			db[i] = d.db
		}
	}
}

// afresh tells whether a panadapter shows something else from now on, so that its averages begin anew: self, the
// receiver's own radio draws itself; onAir, one of ours transmits. Not whether anything is drawn: speech has pauses.
func afresh(self, onAir bool) bool { return self || onAir }

// aside is a Rig that knows that it transmits on another frequency than that of the slice.
type aside interface{ Aside() bool }

// overlay draws the own signal for one panadapter.
type overlay struct {
	spec *dsp.OwnSpec
	x    []complex64
	db   []float32
}

// over lays the signal of t over db; top is what full scale is in db. False: there is none.
func (o *overlay) over(air *airing, t *TRX, d *drawnSignal, c, span float64, db []float32, top float32) bool {
	if t == nil {
		return false
	}
	if o.spec == nil {
		o.spec, o.x = dsp.NewOwnSpec(airRate), make([]complex64, dsp.OwnSamples)
	}
	if len(o.db) != len(db) {
		o.db = make([]float32, len(db))
	}
	if hz, ok := air.recent(t, o.x); ok {
		o.spec.Write(o.x)
		if !o.spec.Render(c-hz, span, o.db) {
			return false
		}
	} else if d != nil {
		d.render(c, span, o.db)
	} else {
		return false
	}
	for i, v := range o.db {
		db[i] = max(db[i], v+top)
	}
	return true
}
