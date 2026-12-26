package rig

import "testing"

// Only this combination makes Windows return a CAT answer as soon as it has arrived.
func TestPromptReads(t *testing.T) {
	const maxDword = 0xFFFFFFFF
	if to := promptReads(200); to[0] != maxDword || to[1] != maxDword || to[2] != 200 || to[4] == 0 {
		t.Fatal(to)
	}
}
