package rig

import (
	"maps"
	"sync"

	"rx888flex/flex"
)

// controls keeps the settings of a radio that AetherSDR has controls for. They
// are read from the radio, one at a time between the other questions, and
// never written unless the user moves one.
type controls struct {
	mu   sync.Mutex
	val  map[string]int
	want map[string]int
	miss map[string]int // questions in a row the radio refused
	next int
}

// ControlNames are the controls the transceivers here are asked for.
var ControlNames = []string{flex.MicLevel, flex.Proc, flex.ProcLevel, flex.Monitor, flex.MonLevel}

func (c *controls) Controls() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.val)
}

// SetControl takes the value as done; the next reading corrects it if the radio refuses.
func (c *controls) SetControl(name string, v int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.val[name]; !ok {
		return
	}
	if c.want == nil {
		c.want = map[string]int{}
	}
	switch name {
	case flex.Proc, flex.Monitor:
		v = min(max(v, 0), 1)
	case flex.ProcLevel:
		v = min(max(v, 0), 2)
	default:
		v = min(max(v, 0), 100)
	}
	c.val[name], c.want[name] = v, v
}

func (c *controls) reset() {
	c.mu.Lock()
	c.val, c.want, c.miss, c.next = nil, nil, nil, 0
	c.mu.Unlock()
}

// tick writes what the user has moved, or reads the next control. ask returns
// false for a control the radio refuses. Only while nothing transmits.
func (c *controls) tick(set func(name string, v int) error, ask func(name string) (int, bool, error)) error {
	c.mu.Lock()
	want := c.want
	c.want = nil
	name := ControlNames[c.next%len(ControlNames)]
	c.next++
	skip := c.miss[name] >= 3
	c.mu.Unlock()
	for k, v := range want {
		if err := set(k, v); err != nil {
			return err
		}
	}
	if len(want) > 0 || skip {
		return nil
	}
	v, ok, err := ask(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.val == nil {
		c.val, c.miss = map[string]int{}, map[string]int{}
	}
	if !ok {
		if c.miss[name]++; c.miss[name] >= 3 {
			delete(c.val, name)
		}
		return nil
	}
	c.miss[name] = 0
	if _, moved := c.want[name]; !moved {
		c.val[name] = v
	}
	return nil
}

// leave is the power a radio has to be left with, whatever happens to the program or the
// link: the one from before a TUNE, and after it until the radio has really got it.
type leave struct {
	w    int
	last bool // the TUNE is over, w is only on its way
}

func (l *leave) after(w, pending int) {
	if *l = (leave{w: w}); w == 0 && pending != 0 {
		*l = leave{pending, true}
	}
}

// wish follows a power set while the last one is still on its way.
func (l *leave) wish(w int) {
	if l.last {
		l.w = w
	}
}

func (l *leave) wrote(w int) {
	if l.last && l.w == w {
		*l = leave{}
	}
}

// The processor has three steps in AetherSDR and a level from 0 to 100 at the radios.
func procPercent(step int) int { return 25 + 25*step }
func procStep(percent int) int { return min(max((percent-13)/25, 0), 2) }

func (c *controls) Effect(name string) string {
	return map[string]string{
		flex.MicLevel: "Mikrofonverstärkung am Gerät (MIC GAIN)",
		flex.Proc:     "Sprachprozessor am Gerät; NOR, DX, DX+ stellen seinen Pegel auf 25, 50, 75 %",
		flex.Monitor:  "Mithörton des Geräts (MONITOR) mit seiner Lautstärke",
	}[name]
}
