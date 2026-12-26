package flex

import "fmt"

// Protection against a bad antenna, for every radio that measures its SWR (user decision 2026-12-26): too high for
// about half a second ends the transmission and locks the transmitter until the user releases it in the window.
// An antenna tuner at work is excepted, and may still be started while the transmitter is locked.

const swrReadings = 3 // in a row, one for each tick at most; one alone may be a glitch

// tickSWR runs every 200 ms; the caller holds mu.
func (s *Server) tickSWR() {
	t := s.txT
	if t == nil || !s.txOn.Load() || s.atuOf != nil || t.swrLock > 0 {
		return
	}
	limit := s.cfg.SWRLimit
	if limit <= 0 {
		if s.level == nil || s.level.t != t {
			return
		}
		limit = levelSWR // whoever raises the level looks after it
	}
	m, ok := t.rig.(Wattmeter)
	if !ok {
		return
	}
	_, swr, at, ok := m.Output()
	if !ok || at.Equal(t.swrAt) { // the same reading again proves nothing
		return
	}
	t.swrAt = at
	switch {
	case swr < 1: // too little power to tell, as in the pauses of speech
	case swr <= limit:
		t.swrHigh = 0
	default:
		if t.swrHigh++; t.swrHigh >= swrReadings {
			s.lockSWR(t, swr)
		}
	}
}

func (s *Server) lockSWR(t *TRX, swr float64) {
	if s.level != nil && s.level.t == t {
		s.levelFailed(fmt.Sprintf("SWR %.1f, Sendung beendet", swr))
	}
	t.swrHigh = 0
	if s.cfg.SWRLimit > 0 {
		t.swrLock = swr
		logf("[%s] SWR %.1f über der Grenze %.1f: Sendung beendet, Senden gesperrt. Antenne prüfen, dann im Fenster wieder freigeben", t.Name, swr, s.cfg.SWRLimit)
	}
	s.unkey()
	t.rig.Key(false) // with break-in a held key would go on transmitting
	s.interlocks()
}

func (t *TRX) lockText() string {
	if t.swrLock == 0 {
		return ""
	}
	return fmt.Sprintf("Senden gesperrt: Das SWR war %.1f. Bitte die Antenne prüfen.", t.swrLock)
}

// Unlock allows a transmitter again after too high a SWR.
func (s *Server) Unlock(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.trxs {
		if t.Name == name && t.swrLock > 0 {
			t.swrLock = 0
			logf("[%s] Senden wieder freigegeben", t.Name)
			s.interlocks()
			return true
		}
	}
	return false
}
