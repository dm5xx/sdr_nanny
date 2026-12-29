package flex

import (
	"math"
	"sort"
	"sync"
	"time"

	"rx888flex/dsp"
)

// SelfView is a Rig whose own receiver is silent while it transmits, but which
// knows the signal it makes: c and span in Hz on the air, levels in dB of full scale.
type SelfView interface {
	Transmitted(c, span float64, db []float32) bool
}

// ownTop is how far below the top of a panadapter a signal at full scale is
// drawn. The scale of the band does not reach up to the power of a transmitter.
const ownTop = 10

// selfView is the transceiver to be shown instead of r's silence, nil while there is none; the caller holds mu.
func (s *Server) selfView(r *Source) SelfView {
	if !s.txOn.Load() || s.txT == nil || r.fe == nil || any(r.fe) != any(s.txT.rig) {
		return nil
	}
	v, _ := s.txT.rig.(SelfView)
	return v
}

const maxPan = 14.745601e6 // what AetherSDR allows on a 6700

// pan is one panadapter with its waterfall. Fields are guarded by Server.mu.
type pan struct {
	id, wf         uint32
	num            int
	sess           *session
	center, span   float64 // Hz
	minDB, maxDB   float64
	xpix, ypix     int
	fps, avg       int
	wfRate         int
	blackLvl, gain int
	autoBlack      int
	extra          map[string]string
	zoomSave       float64
	quit           chan struct{}
	src            *Source
	want           string // the receiver the operator chose
}

// panLoop computes and sends frames until the pan closes.
func (s *Server) panLoop(p *pan) {
	var v vita
	var seqF, seqW uint8
	var frame, row uint32
	var db, smooth, wfAcc []float32
	var px []uint16
	var wp []int16
	var lastC, lastS float64
	var wfDue time.Time
	wfN := 0
	var src *Source
	var zoom *dsp.ZoomSpec
	wasOwn := false
	var lay overlay
	defer func() {
		if src != nil {
			src.wb.Remove(zoom.Ch)
		}
	}()
	next := time.Now()
	for {
		s.mu.Lock()
		c, span, lo, hi, w, h := p.center, p.span, p.minDB, p.maxDB, p.xpix, p.ypix
		nsrc := p.src
		fps, avg, rate := p.fps, p.avg, p.wfRate
		self, air := s.selfView(nsrc), s.onAir()
		drawn := s.drawn(air)
		s.mu.Unlock()
		if nsrc != src {
			if src != nil {
				src.wb.Remove(zoom.Ch)
			}
			src, zoom = nsrc, dsp.NewZoomSpec(nsrc.FS)
			src.wb.Add(zoom.Ch)
			smooth, wfN = nil, 0
		}
		base := src.baseHz()
		next = next.Add(time.Second / time.Duration(fps))
		if d := time.Until(next); d > 0 {
			select {
			case <-p.quit:
				return
			case <-time.After(d):
			}
		} else if d < -time.Second {
			next = time.Now()
		}
		select {
		case <-p.quit:
			return
		default:
		}
		dest := p.sess.dest.Load()
		if dest == nil || !src.online() {
			continue
		}
		if len(db) != w {
			db, smooth, wfAcc = make([]float32, w), nil, make([]float32, w)
			px, wp = make([]uint16, w), make([]int16, w)
			wfN = 0
		}
		own := self != nil && self.Transmitted(c, span, db)
		if own {
			zoom.Idle()
		} else if src.direct != nil {
			src.direct.Spectrum(c, span, db)
		} else if span <= dsp.MaxZoomSpan(src.FS) {
			if !zoom.Render(c-base, span, db) {
				continue
			}
		} else {
			zoom.Idle() // costs CPU in every block otherwise
			if !src.wide.render(c-base, span, db, p.quit) {
				continue
			}
		}
		if src.tuner != nil && !own { // blank what lies outside the window
			step := span / float64(w)
			for i := range db {
				if f := c - base - src.FS/4 - span/2 + (float64(i)+.5)*step; math.Abs(f) > src.show {
					db[i] = -200
				}
			}
		}
		cal := float32(src.calDB())
		if src.direct != nil {
			cal = 0 // dBm already
		}
		if own {
			cal = float32(hi - ownTop)
		} else if self == nil {
			lay.over(&s.air, air, drawn, c, span, db, float32(hi-ownTop)-cal)
		}
		if now := afresh(own, self == nil && air != nil); now != wasOwn {
			smooth, wfN, wasOwn = nil, 0, now
		}
		if c-base != lastC || span != lastS {
			smooth, wfN = nil, 0
			lastC, lastS = c-base, span
		}
		if smooth == nil {
			smooth = append([]float32(nil), db...)
		}
		k := float32(1 / (1 + float64(avg)/12))
		sc := float64(h-1) / (hi - lo)
		for i, d := range db {
			smooth[i] += (d - smooth[i]) * k
			y := (hi - float64(smooth[i]+cal)) * sc
			px[i] = uint16(min(max(y+.5, 0), float64(h-1)))
			if wfN == 0 {
				wfAcc[i] = d
			} else {
				wfAcc[i] = max(wfAcc[i], d)
			}
		}
		wfN++
		for o := 0; o < w; o += maxBins {
			s.udp.WriteToUDP(v.fft(p.id, seqF, frame, o, w, px[o:min(o+maxBins, w)]), dest)
			seqF++
		}
		frame++
		now := time.Now()
		ms := wfPeriod(rate)
		if now.Before(wfDue) {
			continue
		}
		if wfDue = wfDue.Add(ms); wfDue.Before(now) {
			wfDue = now.Add(ms - 5*time.Millisecond)
		}
		// Tile intensity runs about 96..120 on quiet HF bands of a real Flex.
		for i, d := range wfAcc {
			wp[i] = int16(min(max((float64(d+cal)+wfOffset)*128, 0), 32767))
		}
		wfN = 0
		black := blackLevel(wp)
		for o := 0; o < w; o += maxBins {
			s.udp.WriteToUDP(v.waterfall(p.wf, seqW, row, c-span/2, span/float64(w), uint32(ms/time.Millisecond), black, o, w,
				wp[o:min(o+maxBins, w)]), dest)
			seqW++
		}
		row++
	}
}

const wfOffset = 230

// blackLevel is the noise floor of a row, a little above its lower quartile.
func blackLevel(x []int16) uint32 {
	t := make([]int, 0, len(x)/4+1)
	for i := 0; i < len(x); i += 4 {
		if x[i] > 0 {
			t = append(t, int(x[i]))
		}
	}
	if len(t) == 0 {
		return 1
	}
	sort.Ints(t)
	return uint32(t[len(t)/4] + 2*128)
}

// wfPeriod turns the "waterfall rate" 1..100 into a row period, using the curve
// AetherSDR measured on real radios (its time axis assumes the same one).
func wfPeriod(rate int) time.Duration {
	c := [][2]float64{{1, 6000}, {8, 4001}, {50, 677}, {56, 473}, {67, 223}, {69, 192}, {71, 164}, {75, 121},
		{77, 102}, {78, 90.5}, {79, 88.8}, {80, 81.2}, {83, 64.2}, {90, 46.3}, {93, 42}, {100, 42}}
	r := min(max(float64(rate), 1), 100)
	for i := 1; i < len(c); i++ {
		if a, b := c[i-1], c[i]; r <= b[0] {
			f := (r - a[0]) / (b[0] - a[0])
			return time.Duration(math.Exp(math.Log(a[1])*(1-f)+math.Log(b[1])*f) * float64(time.Millisecond))
		}
	}
	return 42 * time.Millisecond
}

// wideHub shares one full-width spectrum per frame between all wide pans.
type wideHub struct {
	r    *Source
	mu   sync.Mutex
	spec *dsp.WideSpec
	at   time.Time
}

func (h *wideHub) render(c, span float64, out []float32, quit <-chan struct{}) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.spec == nil {
		h.spec = dsp.NewWideSpec(h.r.FS)
	}
	if time.Since(h.at) > 25*time.Millisecond {
		if !h.spec.Update(h.r.wb, quit) {
			return false
		}
		h.at = time.Now()
	}
	h.spec.Render(c, span, out)
	return true
}
