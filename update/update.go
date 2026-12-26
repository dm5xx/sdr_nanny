// Package update looks for a newer release on the web server, checks its signature and puts it in place of the running one.
//
// The server holds manifest.json, manifest.json.sig (Ed25519, base64) and the packages. Only the holder of the private key can
// make a release (tools/publish), so neither the server nor the way to it has to be trusted.
package update

import (
	"archive/zip"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// URL is the folder with the releases, PublicKey belongs to the key that signs them.
const (
	URL       = "https://dm5xx.hamradioland.de/sdr-nanny/"
	PublicKey = "CD3VlfmwifNC8PwXk3x4NDUeiitCpdYtcrezVCtvPlU="

	Folder     = "sdr-nanny" // the only folder inside a package
	Config     = "sdr-nanny.conf"
	Engine     = "sdr-nanny-engine.exe"
	Window     = "sdr-nanny.exe"
	patience   = 20 * time.Second // for all files together, while something else holds one
	maxPackage = 300 << 20
	maxFiles   = 2000
)

// Manifest describes the newest release.
type Manifest struct {
	Version, File, SHA256 string
	Size                  int64
	AetherSDR             string // the release it was checked against
	Notes                 string
}

// Client checks for and installs releases. Dir is the folder of the program.
type Client struct {
	URL, Dir, Version string
	Key               ed25519.PublicKey
	HTTP              *http.Client
	// Try starts the new programs and returns the version they report: a release that does not run here is never installed.
	Try  func(ctx context.Context, engine string) (string, error)
	wait time.Duration
}

// New is a client for this program; base replaces the server (tests), the signature still has to be right.
func New(dir, version, base string, try func(context.Context, string) (string, error)) (*Client, error) {
	key, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("diese Fassung kennt keinen Schlüssel für Updates")
	}
	if base == "" {
		base = URL
	}
	return &Client{URL: base, Dir: dir, Version: version, Key: key, Try: try, wait: patience, HTTP: &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second}}}, nil
}

func (c *Client) work() string { return filepath.Join(c.Dir, "update") }

var versionForm = regexp.MustCompile(`^\d{1,5}(\.\d{1,5}){1,3}$`)

// Released tells whether this is the version of a release, not "dev".
func Released(version string) bool { return versionForm.MatchString(version) }

// Newer compares versions like 3.8.1; anything else, such as "dev", is never newer and never outdated.
func Newer(a, b string) bool {
	if !versionForm.MatchString(a) || !versionForm.MatchString(b) {
		return false
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(x), len(y)) {
		var m, n int
		if i < len(x) {
			m, _ = strconv.Atoi(x[i])
		}
		if i < len(y) {
			n, _ = strconv.Atoi(y[i])
		}
		if m != n {
			return m > n
		}
	}
	return false
}

func (c *Client) get(ctx context.Context, name string) (*http.Response, error) {
	u, err := url.JoinPath(c.URL, name)
	if err != nil {
		return nil, err
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("User-Agent", "SDR-Nanny")
	q.Header.Set("Cache-Control", "no-cache")
	r, err := c.HTTP.Do(q)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != http.StatusOK {
		r.Body.Close()
		return nil, fmt.Errorf("%s: %s", name, r.Status)
	}
	return r, nil
}

func (c *Client) small(ctx context.Context, name string) ([]byte, error) {
	r, err := c.get(ctx, name)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	return io.ReadAll(io.LimitReader(r.Body, 64<<10))
}

// Latest is the signed description of the newest release.
func (c *Client) Latest(ctx context.Context) (m Manifest, err error) {
	b, err := c.small(ctx, "manifest.json")
	if err != nil {
		return m, err
	}
	s, err := c.small(ctx, "manifest.json.sig")
	if err != nil {
		return m, err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(s)))
	if err != nil || !ed25519.Verify(c.Key, b, sig) {
		return m, errors.New("die Unterschrift des Updates stimmt nicht, es wird nicht benutzt")
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	if !versionForm.MatchString(m.Version) || m.File != Package(m.Version) || m.Size <= 0 || m.Size > maxPackage {
		return m, errors.New("unverständliche Beschreibung des Updates")
	}
	return m, nil
}

// Package is the name of the file with a release.
func Package(version string) string { return "sdr-nanny-" + version + ".zip" }

func (c *Client) staged(version string) string { return filepath.Join(c.work(), version) }

// Ready is the release that is unpacked and tried, waiting to be installed; empty if there is none.
func (c *Client) Ready() (m Manifest) {
	b, err := os.ReadFile(filepath.Join(c.work(), "ready.json"))
	if err != nil || json.Unmarshal(b, &m) != nil || !Newer(m.Version, c.Version) {
		return Manifest{}
	}
	if _, err := os.Stat(filepath.Join(c.staged(m.Version), Engine)); err != nil {
		return Manifest{}
	}
	return m
}

// Fetch downloads a release that is newer than this one and leaves it ready to be installed.
func (c *Client) Fetch(ctx context.Context) (m Manifest, ready bool, err error) {
	if m, err = c.Latest(ctx); err != nil || !Newer(m.Version, c.Version) {
		return m, false, err
	}
	if c.Ready() == m {
		return m, true, nil
	}
	if err := os.RemoveAll(c.work()); err != nil { // also what the last update left
		return m, false, err
	}
	if err := os.MkdirAll(c.work(), 0o755); err != nil {
		return m, false, fmt.Errorf("im Programmordner lässt sich nichts speichern: %w", err)
	}
	pack := filepath.Join(c.work(), m.File)
	defer os.Remove(pack)
	if err := c.download(ctx, m, pack); err != nil {
		return m, false, err
	}
	dir := c.staged(m.Version)
	if err := unpack(pack, dir); err != nil {
		return m, false, err
	}
	if v, err := c.Try(ctx, filepath.Join(dir, Engine)); err != nil || v != m.Version {
		return m, false, fmt.Errorf("Version %s läuft auf diesem Rechner nicht (%s, %v)", m.Version, v, err)
	}
	b, err := json.Marshal(m)
	if err == nil {
		err = c.note(b)
	}
	return m, err == nil, err
}

// note says that a release is ready; it is on the disk before the name is, so a power cut leaves none or a whole one.
func (c *Client) note(b []byte) error {
	name := filepath.Join(c.work(), "ready.json")
	f, err := os.Create(name + ".new")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(name+".new", name)
}

func (c *Client) download(ctx context.Context, m Manifest, to string) error {
	r, err := c.get(ctx, m.File)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	f, err := os.Create(to)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, m.Size+1))
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil && (n != m.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), m.SHA256)) {
		err = errors.New("das Update ist unvollständig oder verändert angekommen")
	}
	return err
}

// unpack writes the files below Folder to dir.
func unpack(pack, dir string) error {
	z, err := zip.OpenReader(pack)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) > maxFiles {
		return errors.New("das Update hat zu viele Dateien")
	}
	left := int64(4 * maxPackage)
	for _, f := range z.File {
		name, ok := strings.CutPrefix(f.Name, Folder+"/")
		if !ok || name != "" && !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, `\`) {
			return fmt.Errorf("unerwartete Datei im Update: %q", f.Name)
		}
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		if !f.Mode().IsRegular() {
			return fmt.Errorf("unerwartete Datei im Update: %q", f.Name)
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if left, err = extract(f, to, left); err != nil {
			return err
		}
	}
	return nil
}

func extract(f *zip.File, to string, left int64) (int64, error) {
	r, err := f.Open()
	if err != nil {
		return left, err
	}
	defer r.Close()
	w, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return left, err
	}
	n, err := io.Copy(w, io.LimitReader(r, left+1))
	err = errors.Join(err, w.Sync(), w.Close())
	if left -= n; err == nil && left < 0 {
		err = errors.New("das Update ist zu groß")
	}
	return left, err
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Install puts the ready release in place. Windows lets files of running programs be renamed, not overwritten: the old
// ones go to update/old and stay there until the next Fetch. If anything fails, everything is put back. The configuration
// and files the release does not have are not touched.
func (c *Client) Install(ctx context.Context) (version string, err error) {
	m := c.Ready()
	if m.Version == "" {
		return "", errors.New("es liegt kein Update bereit")
	}
	from, old := c.staged(m.Version), filepath.Join(c.work(), "old")
	if v, err := c.Try(ctx, filepath.Join(from, Engine)); err != nil || v != m.Version { // it may have waited for days
		os.Remove(filepath.Join(c.work(), "ready.json"))
		return "", fmt.Errorf("Version %s läuft auf diesem Rechner nicht (%s, %v)", m.Version, v, err)
	}
	if err := os.RemoveAll(old); err != nil {
		return "", err
	}
	var files []string
	err = filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, p)
		files = append(files, rel)
		return err
	})
	if err != nil {
		return "", err
	}
	// The engine last: it holds the version, so after a power cut in between the old one is still there and does it again.
	slices.SortStableFunc(files, func(a, b string) int {
		return cmp.Compare(btoi(strings.EqualFold(a, Engine)), btoi(strings.EqualFold(b, Engine)))
	})
	type move struct{ from, to string }
	var done []move
	rename := func(from, to string, until time.Time) error {
		for {
			err := os.Rename(from, to)
			if err == nil || errors.Is(err, fs.ErrNotExist) || time.Now().After(until) {
				return err
			}
			time.Sleep(100 * time.Millisecond) // a virus scanner may hold a new file for a moment
		}
	}
	until := time.Now().Add(c.wait)
	step := func(from, to string) error {
		err := os.MkdirAll(filepath.Dir(to), 0o755)
		if err == nil {
			err = rename(from, to, until)
		}
		if err == nil {
			done = append(done, move{from, to})
		}
		return err
	}
	for _, f := range files {
		to := filepath.Join(c.Dir, f)
		_, e := os.Lstat(to)
		if e == nil && strings.EqualFold(f, Config) {
			continue
		}
		if e == nil {
			err = step(to, filepath.Join(old, f))
		}
		if err == nil {
			err = step(filepath.Join(from, f), to)
		}
		if err != nil {
			break
		}
	}
	if err != nil {
		until = time.Now().Add(c.wait)
		for i := len(done) - 1; i >= 0; i-- {
			if e := rename(done[i].to, done[i].from, until); e != nil {
				err = fmt.Errorf("%w; außerdem ließ sich %s nicht zurücklegen, die alten Dateien liegen in %s", err, done[i].from, old)
			}
		}
		return "", err
	}
	os.Remove(filepath.Join(c.work(), "ready.json"))
	os.RemoveAll(from)
	return m.Version, nil
}
