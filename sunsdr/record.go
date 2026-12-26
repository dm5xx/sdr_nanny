package sunsdr

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// recorder keeps the last transmission for a look at it, only if the
// environment variable SDR_NANNY_RECORD names a folder: the audio as it came
// in, when it came, and the samples sent to the radio.
type recorder struct {
	dir   string
	mu    sync.Mutex
	n     int
	begin time.Time
	audio []float32
	when  bytes.Buffer // "ms after the start, samples" for every piece of audio
	iq    []float32
	late  bytes.Buffer // "ms after the start, ms behind the schedule" for every packet sent
}

const recordMax = 30 // seconds

func newRecorder() *recorder {
	if d := os.Getenv("SDR_NANNY_RECORD"); d != "" {
		return &recorder{dir: d}
	}
	return nil
}

func (r *recorder) start() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.begin, r.audio, r.iq = time.Now(), nil, nil
	r.when.Reset()
	r.late.Reset()
	r.mu.Unlock()
}

func (r *recorder) in(x []float32) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if len(r.audio) < recordMax*micRate {
		r.audio = append(r.audio, x...)
		fmt.Fprintf(&r.when, "%.1f %d\n", float64(time.Since(r.begin).Microseconds())/1000, len(x))
	}
	r.mu.Unlock()
}

func (r *recorder) out(x *[pktSamples]complex64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if len(r.iq) < 2*recordMax*TXRate {
		for _, v := range x {
			r.iq = append(r.iq, real(v), imag(v))
		}
	}
	r.mu.Unlock()
}

// sent notes how late a packet left for the radio.
func (r *recorder) sent(late time.Duration) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if len(r.iq) < 2*recordMax*TXRate {
		fmt.Fprintf(&r.late, "%.1f %.1f\n", float64(time.Since(r.begin).Microseconds())/1000, float64(late.Microseconds())/1000)
	}
	r.mu.Unlock()
}

// save writes the files; it does not hold up the radio.
func (r *recorder) save() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.n++
	base := filepath.Join(r.dir, fmt.Sprintf("sendung-%s-%d", time.Now().Format("150405"), r.n))
	audio, iq, when, late := r.audio, r.iq, append([]byte{}, r.when.Bytes()...), append([]byte{}, r.late.Bytes()...)
	r.audio, r.iq = nil, nil
	r.mu.Unlock()
	go func() {
		for _, err := range []error{os.WriteFile(base+"-ton.wav", wav(audio, micRate, 1), 0o644), os.WriteFile(base+"-iq.wav", wav(iq, 39063, 2), 0o644),
			os.WriteFile(base+"-zeiten.txt", when, 0o644), os.WriteFile(base+"-takt.txt", late, 0o644)} {
			if err != nil {
				log.Printf("[sunsdr] Aufnahme nicht gespeichert: %v", err)
				return
			}
		}
		log.Printf("[sunsdr] Aufnahme gespeichert: %s-…", base)
	}()
}

func wav(x []float32, rate, ch int) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+2*len(x)))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, struct {
		Size       uint32
		Format, Ch uint16
		Rate, Bps  uint32
		Align, Bit uint16
	}{16, 1, uint16(ch), uint32(rate), uint32(2 * rate * ch), uint16(2 * ch), 16})
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(2*len(x)))
	o := make([]int16, len(x))
	for i, v := range x {
		o[i] = int16(math.Round(float64(min(max(v, -1), 1)) * 32767))
	}
	binary.Write(&b, binary.LittleEndian, o)
	return b.Bytes()
}
