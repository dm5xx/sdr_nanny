package opus

import (
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// oggPackets splits an Ogg stream into its packets.
func oggPackets(b []byte) (out [][]byte) {
	var cur []byte
	for len(b) >= 27 && string(b[:4]) == "OggS" {
		n := int(b[26])
		lace := b[27 : 27+n]
		p := b[27+n:]
		for _, l := range lace {
			cur = append(cur, p[:l]...)
			p = p[l:]
			if l < 255 {
				out = append(out, cur)
				cur = nil
			}
		}
		b = p
	}
	return
}

// TestAgainstLibopus decodes what libopus encodes with AetherSDR's settings
// (24 kHz stereo, 10 ms, application audio) and compares the result with
// libopus's own decoder.
func TestAgainstLibopus(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg fehlt")
	}
	dir := t.TempDir()
	const n = 24000 * 3
	pcm := make([]byte, n*4)
	for i := 0; i < n; i++ {
		ts := float64(i) / 24000
		env := .5 + .5*math.Sin(2*math.Pi*3*ts)
		v := 0.0
		for h := 1; h <= 12; h++ {
			v += math.Sin(2*math.Pi*140*float64(h)*ts) / float64(h)
		}
		s := uint16(int16(6000 * env * v))
		binary.LittleEndian.PutUint16(pcm[4*i:], s)
		binary.LittleEndian.PutUint16(pcm[4*i+2:], s)
	}
	in := filepath.Join(dir, "in.raw")
	if err := os.WriteFile(in, pcm, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, rate := range []string{"70k", "32k", "16k"} {
		ogg, ref := filepath.Join(dir, rate+".opus"), filepath.Join(dir, rate+".f32")
		if o, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "s16le", "-ar", "24000", "-ac", "2", "-i", in, "-c:a", "libopus",
			"-b:a", rate, "-application", "audio", "-frame_duration", "10", ogg).CombinedOutput(); err != nil {
			t.Skipf("libopus-Encoder fehlt: %s", o)
		}
		if o, err := exec.Command("ffmpeg", "-v", "error", "-y", "-c:a", "libopus", "-i", ogg, "-f", "f32le", "-ar", "48000", "-ac", "2", ref).CombinedOutput(); err != nil {
			t.Fatalf("%s", o)
		}
		b, _ := os.ReadFile(ogg)
		pk := oggPackets(b)
		skip := int(binary.LittleEndian.Uint16(pk[0][10:]))
		d, _ := NewDecoder(2)
		var got []float32
		for _, p := range pk[2:] {
			o, err := d.Decode(p)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, o[0]...)
		}
		got = got[skip:]
		rb, _ := os.ReadFile(ref)
		var sig, noise float64
		m := min(len(got), len(rb)/8)
		for i := 4800; i < m; i++ {
			r := float64(math.Float32frombits(binary.LittleEndian.Uint32(rb[8*i:])))
			e := r - float64(got[i])
			sig += r * r
			noise += e * e
		}
		snr := 10 * math.Log10(sig/noise)
		t.Logf("%s: %d Pakete, TOC %#x, Abstand zu libopus %.1f dB", rate, len(pk)-2, pk[10][0], snr)
		if !(snr >= 40) || m < 96000 {
			t.Errorf("%s: weicht von libopus ab (%.1f dB, %d Abtastwerte)", rate, snr, m)
		}
	}
}
