package directory

import (
	"context"
	"os"
	"testing"
)

// TestLive asks the real sources: DIRECTORY_LIVE=1 go test ./directory -run Live -v
func TestLive(t *testing.T) {
	if os.Getenv("DIRECTORY_LIVE") == "" {
		t.Skip("DIRECTORY_LIVE ist nicht gesetzt")
	}
	for _, p := range Get(context.Background(), "", true) {
		open := 0
		for _, r := range p.Receivers {
			if r.Open {
				open++
			}
		}
		t.Logf("%-10s %4d Empfänger, %d frei für Programme %s", p.Kind, len(p.Receivers), open, p.Error)
		if len(p.Receivers) < 20 {
			t.Error("zu wenige")
		}
	}
}
