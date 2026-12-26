package flex

import (
	"math"
	"time"

	"rx888flex/dsp"
)

// Direct is the receiver of a transceiver that delivers no samples but finished
// audio and, if it can, the lines of its own spectrum scope. It hears only where
// its dial is; the radio follows the slice that Server.leader names.
type Direct interface {
	FrontEnd
	MaxHz() float64
	Level() float64 // S-meter, dBm
	Pitch() float64 // audio frequency of a CW carrier, Hz
	// Spectrum fills out with dBm, and with -200 where nothing is known.
	Spectrum(center, span float64, out []float32)
}

const (
	directSpan = 1e6    // the widest scope of the supported radios
	directFS   = 7.68e6 // nominal: no samples ever flow, but the receivers want a rate
	directEar  = 10     // Hz a slice may be beside the dial and still hear
)

// AddDirect attaches the receiver of t before Run, as an antenna with t's name.
func (s *Server) AddDirect(t *TRX, fe Direct) *Source {
	r := s.AddSource(t.Name, directFS, 0, fe, 1)
	r.direct, r.trx = fe, t
	s.slack = 6 // sound cards bring their blocks in lumps, too
	return r
}

// Audio takes 24 kHz audio from the radio. It is also the clock of clients whose
// first slice listens here.
func (r *Source) Audio(a []float32) {
	hz, _, ok := r.trx.rig.Dial()
	type ear struct {
		rx  *dsp.Receiver
		mut bool
	}
	var ears []ear
	s := r.s
	s.mu.Lock()
	quiet := !ok || s.txOn.Load() // while transmitting the radio may send its monitor
	for _, l := range s.slices {
		if l.src == r {
			ears = append(ears, ear{l.rx, quiet || math.Abs(l.p.Freq-hz) > directEar})
		}
	}
	for g := range r.guests {
		ears = append(ears, ear{g.rx, quiet || math.Abs(g.p.Freq-hz) > directEar})
	}
	s.mu.Unlock()
	dbm, pitch := r.direct.Level(), r.direct.Pitch()
	var none []float32
	for _, e := range ears {
		if e.mut {
			if none == nil {
				none = make([]float32, len(a))
			}
			e.rx.Audio(none, -140, pitch)
		} else {
			e.rx.Audio(a, dbm, pitch)
		}
	}
	s.audioTick(r, float64(len(a)))
}

// Play is the clock of a receiver without a sound card: every 20 ms it passes on
// what pull fills in, until stop closes.
func (r *Source) Play(pull func([]float32), stop <-chan struct{}) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	a := make([]float32, 480)
	start, sent := time.Now(), 0
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		due := int(time.Since(start).Seconds() * dsp.AudioRate)
		if due-sent > dsp.AudioRate { // the computer was asleep
			start, sent, due = time.Now(), 0, 0
		}
		for ; sent+len(a) <= due; sent += len(a) {
			pull(a)
			if r.online() {
				r.Audio(a)
			}
		}
	}
}

// RunAudio passes on what record delivers (48 kHz mono) until stop closes. When
// nothing comes, silence keeps the time: other slices of the same client must
// not stop because a sound card is missing.
func (r *Source) RunAudio(record func(sink func([]float32), stop <-chan struct{}), stop <-chan struct{}) {
	const wait, piece = 100 * time.Millisecond, 480
	length := func(n int) time.Duration { return time.Duration(n) * time.Second / dsp.AudioRate }
	in := make(chan []float32, 50)
	go record(func(x []float32) {
		select {
		case in <- append([]float32(nil), x...):
		default:
		}
	}, stop)
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	var half dsp.Halver
	last := time.Now()   // the audio is complete up to here
	var silent time.Time // when silence was last put in
	filling := false
	for {
		select {
		case <-stop:
			return
		case x := <-in:
			a, now := half.Run(x), time.Now()
			// Audio that was only late comes in a burst, and silence has already
			// taken its place.
			if now.Sub(silent) < time.Second {
				end := last.Add(length(len(a)))
				if end.After(now.Add(20 * time.Millisecond)) {
					continue
				}
				last = end
			} else {
				last = now
			}
			if filling = false; r.online() {
				r.Audio(a)
			}
		case <-t.C:
			now := time.Now()
			gap := now.Sub(last)
			if len(in) > 0 || !filling && gap < wait {
				continue
			}
			if gap > time.Second { // the computer was asleep
				last = now.Add(-wait)
			}
			for filling, silent = true, now; now.Sub(last) >= length(piece); last = last.Add(length(piece)) {
				if r.online() {
					r.Audio(make([]float32, piece))
				}
			}
		}
	}
}
