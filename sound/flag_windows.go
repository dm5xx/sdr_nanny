package sound

import "sync/atomic"

func loadFlag(p *uint32) uint32 { return atomic.LoadUint32(p) }
