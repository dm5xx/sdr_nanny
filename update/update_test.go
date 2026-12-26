package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// site is a web server with one release.
type site struct {
	files map[string][]byte
	key   ed25519.PrivateKey
	hits  map[string]int
}

func (s *site) release(version string, files map[string]string, change func(*Manifest)) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n, c := range files {
		w, _ := z.Create(n)
		w.Write([]byte(c))
	}
	z.Close()
	h := sha256.Sum256(b.Bytes())
	m := Manifest{Version: version, File: Package(version), SHA256: hex.EncodeToString(h[:]), Size: int64(b.Len())}
	if change != nil {
		change(&m)
	}
	j, _ := json.Marshal(m)
	s.files = map[string][]byte{"/manifest.json": j, "/manifest.json.sig": []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(s.key, j)) + "\n"), "/" + Package(version): b.Bytes()}
}

func setup(t *testing.T) (*site, *Client) {
	pub, key, _ := ed25519.GenerateKey(nil)
	s := &site{key: key, hits: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits[r.URL.Path]++
		if b, ok := s.files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	c := &Client{URL: srv.URL, Dir: t.TempDir(), Version: "3.7.5", Key: pub, HTTP: srv.Client(), wait: time.Second,
		Try: func(_ context.Context, engine string) (string, error) { // the "engine" of the tests is its version
			b, err := os.ReadFile(engine)
			return string(b), err
		}}
	write(t, c.Dir, map[string]string{Engine: "3.7.5", "sdr-nanny.exe": "old window", Config: "name = mine", "platforms/q.dll": "old", "mine.txt": "keep"})
	return s, c
}

func write(t *testing.T, dir string, files map[string]string) {
	for n, c := range files {
		p := filepath.Join(dir, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func expect(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, want := range files {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != want {
			t.Errorf("%s: %q, not %q", n, b, want)
		}
	}
}

func pack(version string) map[string]string {
	return map[string]string{"sdr-nanny/" + Engine: version, "sdr-nanny/sdr-nanny.exe": "new window", "sdr-nanny/" + Config: "template", "sdr-nanny/platforms/q.dll": "new", "sdr-nanny/extra/new.txt": "new"}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"3.8.0", "3.7.5", true}, {"3.10", "3.9.9", true}, {"3.8", "3.8.0", false}, {"3.8.1", "3.8", true}, {"3.7", "3.8", false}, {"4.0", "dev", false}, {"x", "3.0", false}, {"3.8.0-rc", "3.7", false}} {
		if Newer(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}

func TestUpdate(t *testing.T) {
	s, c := setup(t)
	s.release("3.8.0", pack("3.8.0"), nil)
	for range 2 { // the second time it is there already
		if m, ready, err := c.Fetch(t.Context()); err != nil || !ready || m.Version != "3.8.0" {
			t.Fatal(m, ready, err)
		}
	}
	if n := s.hits["/"+Package("3.8.0")]; n != 1 {
		t.Errorf("downloaded %d times", n)
	}
	expect(t, c.Dir, map[string]string{Engine: "3.7.5"})
	if v, err := c.Install(t.Context()); err != nil || v != "3.8.0" {
		t.Fatal(v, err)
	}
	expect(t, c.Dir, map[string]string{Engine: "3.8.0", "sdr-nanny.exe": "new window", Config: "name = mine", "platforms/q.dll": "new", "extra/new.txt": "new", "mine.txt": "keep", "update/old/" + Engine: "3.7.5"})
	c.Version = "3.8.0"
	if _, ready, err := c.Fetch(t.Context()); ready || err != nil {
		t.Error("installed again", ready, err)
	}
	if _, err := c.Install(t.Context()); err == nil {
		t.Error("installed without a release")
	}
}

func TestRefuses(t *testing.T) {
	for name, spoil := range map[string]func(*site, *Client){
		"other key": func(s *site, c *Client) {
			_, s.key, _ = ed25519.GenerateKey(nil)
			s.release("3.8.0", pack("3.8.0"), nil)
		},
		"changed": func(s *site, c *Client) { b := s.files["/"+Package("3.8.0")]; b[len(b)/2] ^= 1 },
		"manifest": func(s *site, c *Client) {
			s.files["/manifest.json"] = bytes.Replace(s.files["/manifest.json"], []byte("3.8.0"), []byte("3.9.0"), 1)
		},
		"cut":          func(s *site, c *Client) { p := "/" + Package("3.8.0"); s.files[p] = s.files[p][:100] },
		"other file":   func(s *site, c *Client) { s.release("3.8.0", pack("3.8.0"), func(m *Manifest) { m.File = "../x.zip" }) },
		"no signature": func(s *site, c *Client) { delete(s.files, "/manifest.json.sig") },
		"path": func(s *site, c *Client) {
			p := pack("3.8.0")
			p["sdr-nanny/../../evil.txt"] = "x"
			s.release("3.8.0", p, nil)
		},
		"other folder": func(s *site, c *Client) { p := pack("3.8.0"); p["evil.txt"] = "x"; s.release("3.8.0", p, nil) },
		"does not run": func(s *site, c *Client) {
			c.Try = func(context.Context, string) (string, error) { return "", errors.New("no") }
		},
		"lies": func(s *site, c *Client) { s.release("3.8.0", pack("3.7.9"), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s, c := setup(t)
			s.release("3.8.0", pack("3.8.0"), nil)
			spoil(s, c)
			if _, ready, err := c.Fetch(t.Context()); ready || err == nil {
				t.Error("accepted")
			}
			if _, err := c.Install(t.Context()); err == nil {
				t.Error("installed")
			}
			expect(t, c.Dir, map[string]string{Engine: "3.7.5", "sdr-nanny.exe": "old window"})
			if _, err := os.Stat(filepath.Join(filepath.Dir(c.Dir), "evil.txt")); err == nil {
				t.Error("written outside")
			}
		})
	}
}

// A file that cannot be replaced: everything goes back.
func TestRollback(t *testing.T) {
	s, c := setup(t)
	p := pack("3.8.0")
	p["sdr-nanny/zz/last.txt"] = "x" // its folder is a file here
	write(t, c.Dir, map[string]string{"zz": "a file"})
	s.release("3.8.0", p, nil)
	if _, _, err := c.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Install(t.Context()); err == nil || strings.Contains(err.Error(), "zurücklegen") {
		t.Fatal(err)
	}
	expect(t, c.Dir, map[string]string{Engine: "3.7.5", "sdr-nanny.exe": "old window", "platforms/q.dll": "old", "zz": "a file", Config: "name = mine"})
}

// Files that somebody holds, as a virus scanner does: one for good, and one of the old ones just when it has to go back.
func TestRollbackPatient(t *testing.T) {
	s, c := setup(t)
	p := pack("3.8.0")
	p["sdr-nanny/zz.txt"] = "new"
	write(t, c.Dir, map[string]string{"zz.txt": "old"})
	s.release("3.8.0", p, nil)
	if _, _, err := c.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	z, err := os.Open(filepath.Join(c.Dir, "zz.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	held := make(chan bool, 1)
	go func() {
		for range 500 {
			if f, err := os.Open(filepath.Join(c.Dir, "update", "old", Window)); err == nil {
				time.Sleep(c.wait + c.wait/2)
				f.Close()
				held <- true
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		held <- false
	}()
	if _, err := c.Install(t.Context()); err == nil || strings.Contains(err.Error(), "zurücklegen") {
		t.Error(err)
	}
	if !<-held {
		t.Error("the old file was never held")
	}
	expect(t, c.Dir, map[string]string{Engine: "3.7.5", "sdr-nanny.exe": "old window", "platforms/q.dll": "old", "zz.txt": "old"})
}

// A release that ran when it was fetched but does not any more is dropped before anything is replaced.
func TestInstallTriesAgain(t *testing.T) {
	s, c := setup(t)
	s.release("3.8.0", pack("3.8.0"), nil)
	if _, ready, err := c.Fetch(t.Context()); !ready || err != nil {
		t.Fatal(err)
	}
	c.Try = func(context.Context, string) (string, error) { return "", errors.New("no") }
	if _, err := c.Install(t.Context()); err == nil {
		t.Error("installed")
	}
	if c.Ready().Version != "" {
		t.Error("still ready")
	}
	expect(t, c.Dir, map[string]string{Engine: "3.7.5", "sdr-nanny.exe": "old window"})
}

// The power fails between two files: the old engine is still there, and the update is done again as a whole.
func TestInterrupted(t *testing.T) {
	s, c := setup(t)
	s.release("3.8.0", pack("3.8.0"), nil)
	if _, _, err := c.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Everything but the engine has been moved; how far it gets is seen by a copy that cannot replace the engine.
	e, err := os.Open(filepath.Join(c.Dir, Engine))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		time.Sleep(c.wait / 2)
		b, _ := os.ReadFile(filepath.Join(c.Dir, "sdr-nanny.exe"))
		got <- string(b)
	}()
	if _, err := c.Install(t.Context()); err == nil {
		t.Error("installed over a held engine")
	}
	e.Close()
	if g := <-got; g != "new window" {
		t.Errorf("the engine is not the last file: %q", g)
	}
	// The same state, but nobody was there to put it back.
	staged := filepath.Join(c.staged("3.8.0"), Window)
	if err := os.Rename(staged, filepath.Join(c.Dir, Window)); err != nil {
		t.Fatal(err)
	}
	c.Try = func(_ context.Context, engine string) (string, error) {
		if _, err := os.Stat(filepath.Join(filepath.Dir(engine), Window)); err != nil {
			return "", err
		}
		b, err := os.ReadFile(engine)
		return string(b), err
	}
	if _, err := c.Install(t.Context()); err == nil {
		t.Error("half a release was installed")
	}
	if _, ready, err := c.Fetch(t.Context()); !ready || err != nil {
		t.Fatal(ready, err)
	}
	if _, err := c.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect(t, c.Dir, map[string]string{Engine: "3.8.0", Window: "new window", Config: "name = mine", "platforms/q.dll": "new"})
}
