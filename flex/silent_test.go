package flex

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

// A digital transmission without transmit audio set up is told once; CW needs none.
func TestKeyWithoutAudio(t *testing.T) {
	for mode, want := range map[string]int{"DIGU": 1, "CW": 0} {
		s, x, trx, _, _ := tuneServer(mode)
		trx.mic, x.txDax = nil, true
		var b bytes.Buffer
		log.SetOutput(&b)
		s.mu.Lock()
		ok := s.key(x) && s.key(x)
		s.mu.Unlock()
		log.SetOutput(os.Stderr)
		if n := strings.Count(b.String(), "sendet ohne Ton"); !ok || n != want {
			t.Errorf("%s: getastet %v, %d Meldungen statt %d", mode, ok, n, want)
		}
	}
}
