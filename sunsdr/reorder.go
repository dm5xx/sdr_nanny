package sunsdr

// reorderWindow is how many packets may overtake a missing one before it counts
// as lost, 10 ms. Through WireGuard over WLAN 4 packets a second came late, by
// up to 6 places, and none was lost (2026-12-26).
const reorderWindow = 16

// reorder brings the receive packets back into the order of their numbers.
type reorder struct {
	on   bool
	next uint16 // the number to be handed on next
	held [reorderWindow][]byte
	have [reorderWindow]bool
	lost int // packets that never came
	old  int // packets in a row from before next
}

// put takes a packet and hands on, in order, what is complete; nil stands for a
// lost packet. A packet handed on is only valid during the call.
func (o *reorder) put(seq uint16, p []byte, emit func(p []byte)) {
	d := int(int16(seq - o.next))
	if d >= 0 {
		o.old = 0
	} else {
		o.old++
	}
	if o.on && (d >= 200 || o.old >= reorderWindow) { // the radio counts anew, or a long pause, which is not filled
		if d >= 200 && d < 5000 { // up to 3 s; more is rather a new count
			o.lost += d
			for _, h := range o.have {
				if h {
					o.lost--
				}
			}
		}
		for range reorderWindow {
			o.step(emit, false)
		}
		o.on = false
	}
	if !o.on {
		o.on, o.next, o.old, d = true, seq, 0, 0
	}
	if d < 0 { // given up already, or twice
		return
	}
	for ; d >= reorderWindow; d-- {
		o.step(emit, true)
	}
	k := seq % reorderWindow
	o.held[k] = append(o.held[k][:0], p...)
	o.have[k] = true
	for o.have[o.next%reorderWindow] {
		o.step(emit, true)
	}
}

// step hands on the next packet, or its loss if that is to be filled.
func (o *reorder) step(emit func(p []byte), fill bool) {
	k := o.next % reorderWindow
	o.next++
	switch {
	case o.have[k]:
		o.have[k] = false
		emit(o.held[k])
	case fill:
		o.lost++
		emit(nil)
	}
}

// drop forgets everything, for a stream that starts anew.
func (o *reorder) drop() { o.on, o.have = false, [reorderWindow]bool{} }
