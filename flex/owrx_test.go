package flex

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// encode is the inverse of imaCodec.nibble, found by trying all 16 codes.
func (c *imaCodec) encode(v int) byte {
	best, bn := 1<<30, byte(0)
	for n := byte(0); n < 16; n++ {
		t := *c
		if d := int(t.nibble(n)) - v; d*d < best {
			best, bn = d*d, n
		}
	}
	c.nibble(bn)
	return bn
}

// fakeOWRX behaves like an OpenWebRX server on 7.1 MHz +-96 kHz with one
// carrier on 7.074 MHz. Its audio is a 1 kHz tone only when tuned as expected.
func fakeOWRX(t *testing.T, comp string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/" {
			http.NotFound(w, r)
			return
		}
		c, err := wsUpgrade(w, r)
		if err != nil {
			return
		}
		defer c.c.Close()
		if m, _ := c.read(time.Second); !strings.HasPrefix(string(m), "SERVER DE CLIENT") {
			t.Error("no handshake")
			return
		}
		c.write(1, []byte("CLIENT DE SERVER server=openwebrx version=test"))
		c.write(1, []byte(`{"type":"config","value":{"center_freq":7100000,"samp_rate":192000,"fft_size":4096,"fft_compression":"`+comp+`","audio_compression":"`+comp+`"}}`))
		c.write(1, []byte(`{"type":"smeter","value":0.0001}`))
		tone := make(chan float64, 4)
		go func() {
			var enc imaCodec
			f, ph, n := 0.0, 0.0, 0
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for range tick.C {
				select {
				case f = <-tone:
				default:
				}
				// spectrum: -90 dB with the carrier at -30 dB
				spec := make([]float32, 4096)
				for i := range spec {
					spec[i] = -90
				}
				for i := 1489; i <= 1497; i++ { // 7.074 MHz; a few bins wide, as real signals are after the codec
					spec[i] = -30
				}
				p := []byte{1}
				if comp == "adpcm" {
					var e imaCodec
					v := append(make([]float32, 10), spec...)
					for i := range 10 { // csdr pads with the first value so the codec settles
						v[i] = spec[0]
					}
					for i := 0; i < len(v); i += 2 {
						p = append(p, e.encode(int(v[i]*100))|e.encode(int(v[i+1]*100))<<4)
					}
				} else {
					for _, v := range spec {
						p = binary.LittleEndian.AppendUint32(p, math.Float32bits(v))
					}
				}
				if c.write(2, p) != nil {
					return
				}
				if f == 0 {
					continue
				}
				p = []byte{2}
				for i := 0; i < 240; i += 2 { // 20 ms at 12 kHz
					var s [2]int
					for k := range s {
						s[k] = int(8000 * math.Sin(ph))
						ph += 2 * math.Pi * f / 12000
					}
					if comp != "adpcm" {
						p = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(p, uint16(s[0])), uint16(s[1]))
						continue
					}
					if n%1001 == 0 {
						p = append(p, "SYNC"...)
						p = binary.LittleEndian.AppendUint16(p, uint16(enc.index))
						p = binary.LittleEndian.AppendUint16(p, uint16(enc.pred))
					}
					n++
					p = append(p, enc.encode(s[0])|enc.encode(s[1])<<4)
				}
				c.write(2, p)
			}
		}()
		for {
			m, err := c.read(5 * time.Second)
			if err != nil {
				return
			}
			var j struct {
				Type, Action string
				Params       map[string]any
			}
			json.Unmarshal(m, &j)
			if j.Type == "dspcontrol" && j.Params != nil {
				f := 300.0
				if j.Params["offset_freq"] == -27000.0 && j.Params["mod"] == "usb" && j.Params["low_cut"] == 100.0 && j.Params["high_cut"] == 2900.0 {
					f = 1000
				}
				tone <- f
			}
		}
	})
}

func TestOpenWebRX(t *testing.T) {
	for _, comp := range []string{"adpcm", "none"} {
		far := httptest.NewServer(fakeOWRX(t, comp))
		gw := httptest.NewServer((&OWRX{URL: far.URL}).Handler())
		until := func(c *wsConn, key string) string {
			for {
				m, err := c.read(3 * time.Second)
				if err != nil {
					t.Fatalf("%s: waiting for %s: %v", comp, key, err)
				}
				if strings.Contains(string(m), key) {
					return string(m)
				}
			}
		}
		snd, err := wsDial(gw.URL + "/kiwi/123/SND")
		if err != nil {
			t.Fatal(err)
		}
		wf, _ := wsDial(gw.URL + "/kiwi/123/W/F")
		for _, c := range []*wsConn{snd, wf} {
			c.write(1, []byte("SET auth t=kiwi p=#"))
		}
		until(snd, "audio_rate=12000")
		snd.write(1, []byte("SET AR OK in=12000 out=24000"))
		until(snd, "sample_rate")
		snd.write(1, []byte("SET mod=usb low_cut=100 high_cut=2900 freq=7073.000"))
		var pcm []float64
		for len(pcm) < 6000 {
			m, err := snd.read(3 * time.Second)
			if err != nil {
				t.Fatal(comp, err)
			}
			if string(m[:3]) != "SND" || len(m) != 1034 {
				continue
			}
			if db := float64(int16(binary.BigEndian.Uint16(m[8:])))/10 - 127; math.Abs(db+40) > .2 {
				t.Errorf("s-meter %.1f", db)
			}
			for i := 10; i < len(m); i += 2 {
				pcm = append(pcm, float64(int16(binary.BigEndian.Uint16(m[i:]))))
			}
		}
		pcm = pcm[len(pcm)-4096:]
		amp := func(f float64) float64 {
			var s, c float64
			for i, v := range pcm {
				a, b := math.Sincos(2 * math.Pi * f / 12000 * float64(i))
				s, c = s+v*a, c+v*b
			}
			return math.Hypot(s, c) / float64(len(pcm)) * 2
		}
		t.Logf("%s: 1 kHz tone %.0f (sent 8000), at 300 Hz %.0f", comp, amp(1000), amp(300))
		if amp(1000) < 7000 || amp(300) > 300 {
			t.Errorf("%s: audio or tuning wrong", comp)
		}
		if h := until(wf, "wf_setup"); !strings.Contains(h, "center_freq=7100000 bandwidth=192000") {
			t.Error(h)
		}
		for _, z := range []struct {
			zoom int
			low  float64
		}{{0, 7.004e6}, {3, 7.074e6 - 12e3}, {6, 7.074e6 - 1.5e3}} {
			start := uint32(math.Round((z.low - 7.004e6) / 192e3 * float64(uint(1024)<<14)))
			wf.write(1, []byte(fmt.Sprintf("SET zoom=%d start=%d", z.zoom, start)))
			for {
				m, err := wf.read(3 * time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if string(m[:3]) != "W/F" || len(m) != 1040 || binary.LittleEndian.Uint32(m[8:]) != uint32(z.zoom) {
					continue
				}
				pk := 0
				for i, v := range m[16:] {
					if v > m[16+pk] {
						pk = i
					}
				}
				span := 192e3 / float64(uint(1)<<z.zoom)
				want := (7.074e6 - z.low) / span * 1024
				t.Logf("%s zoom %d: peak column %d (want %.0f), level %d dB, floor %d dB", comp, z.zoom, pk, want, int(m[16+pk])-255, int(m[16+5])-255)
				if math.Abs(float64(pk)-want) > 2+5*1024/4096.0*float64(uint(1)<<z.zoom) || math.Abs(float64(m[16+pk])-225) > 3 || math.Abs(float64(m[16+5])-165) > 3 {
					t.Errorf("waterfall wrong")
				}
				break
			}
		}
		snd.c.Close()
		wf.c.Close()
		gw.Close()
		far.Close()
	}
}
