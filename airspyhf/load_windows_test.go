package airspyhf

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestLibrary loads the real DLL: AIRSPYHF_DLL=<folder with airspyhf.dll and libusb-1.0.dll>.
func TestLibrary(t *testing.T) {
	dir := os.Getenv("AIRSPYHF_DLL")
	if dir == "" {
		t.Skip("AIRSPYHF_DLL nennt keinen Ordner")
	}
	exe, _ := os.Executable()
	for _, n := range []string{"airspyhf.dll", "libusb-1.0.dll"} {
		in, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		out, err := os.Create(filepath.Join(filepath.Dir(exe), n))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(out, in)
		in.Close()
		out.Close()
	}
	a, err := openAPI()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	l, err := a.List()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d Geräte: %X", len(l), l)
	if _, err := a.Open(0x1234567890ABCDEF); err == nil {
		t.Error("ein Gerät, das es nicht gibt, lässt sich öffnen")
	}
}
