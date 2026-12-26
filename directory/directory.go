// Package directory collects the public lists of receivers on the internet for
// the map of the window: KiwiSDR, Web-888 and OpenWebRX.
package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Receiver is one entry. Open says whether other programs than the browser may
// connect; Why explains if not.
type Receiver struct {
	Kind          string // KiwiSDR, Web-888 or OpenWebRX
	Name, URL     string
	Place         string `json:",omitempty"`
	Antenna       string `json:",omitempty"`
	SNR           string `json:",omitempty"` // dB, as measured by the receiver itself
	Lat, Lon      float64
	Lo, Hi        float64 `json:",omitempty"` // Hz
	Users, Places int     `json:",omitempty"` // Places 0: unknown
	Open          bool
	Why           string `json:",omitempty"`
}

// Source is one list on the internet.
type Source struct {
	Kind, URL string
	parse     func([]byte) ([]Receiver, error)
}

// Sources. kiwisdr.com itself asks for a captcha; linkfanel.net mirrors it for
// programs. Receiverbook also lists KiwiSDRs, but without their operators' wish
// about other programs, and under other addresses, so they would appear twice.
var Sources = []Source{
	{"KiwiSDR", "http://rx.linkfanel.net/kiwisdr_com.js", parseKiwi},
	{"Web-888", "https://www.rx-888.com/api/devices", parseWeb888},
	{"OpenWebRX", "https://www.receiverbook.de/map", parseBook},
}

// Part is what one source delivered, and when.
type Part struct {
	Kind, URL string
	At        time.Time
	Error     string // why it is not newer
	Receivers []Receiver
}

const (
	fresh   = 10 * time.Minute // the lists themselves change about that often
	maxSize = 20 << 20
	version = 1 // of the cache file
)

type store struct {
	Version int
	Parts   []Part
}

// Get returns all lists. What was fetched less than ten minutes ago comes from
// the cache file, unless force is set; so does what cannot be fetched now.
func Get(ctx context.Context, cache string, force bool) []Part {
	var old store
	if b, err := os.ReadFile(cache); err == nil {
		if json.Unmarshal(b, &old) != nil || old.Version != version {
			old = store{}
		}
	}
	parts := make([]Part, len(Sources))
	var wg sync.WaitGroup
	for i, s := range Sources {
		parts[i] = Part{Kind: s.Kind, URL: s.URL}
		for _, p := range old.Parts {
			if p.Kind == s.Kind && p.URL == s.URL {
				parts[i] = p
				parts[i].Error = ""
			}
		}
		if age := time.Since(parts[i].At); !force && age >= 0 && age < fresh {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := fetch(ctx, s)
			if err != nil {
				parts[i].Error = err.Error()
				return
			}
			parts[i].At, parts[i].Receivers = time.Now(), l
		}()
	}
	wg.Wait()
	if b, err := json.Marshal(store{version, parts}); err == nil && cache != "" {
		if os.MkdirAll(filepath.Dir(cache), 0o755) == nil {
			tmp := cache + ".neu"
			if os.WriteFile(tmp, b, 0o644) == nil {
				os.Rename(tmp, cache)
			}
		}
	}
	return parts
}

var client = &http.Client{Timeout: 25 * time.Second}

func fetch(ctx context.Context, s Source) ([]Receiver, error) {
	r, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "SDR-Nanny")
	a, err := client.Do(r)
	if err != nil {
		var t interface{ Timeout() bool }
		if errors.As(err, &t) && t.Timeout() {
			return nil, errors.New("keine Antwort")
		}
		return nil, errors.New("nicht erreichbar")
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", a.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, maxSize))
	if err != nil {
		return nil, errors.New("Übertragung abgebrochen")
	}
	l, err := s.parse(b)
	if err != nil {
		return nil, fmt.Errorf("unverständliche Liste: %w", err)
	}
	seen := map[string]bool{} // some register the same receiver twice
	l = slices.DeleteFunc(l, func(r Receiver) bool {
		double := seen[r.URL]
		seen[r.URL] = true
		return double
	})
	if len(l) == 0 {
		return nil, errors.New("die Liste ist leer")
	}
	return l, nil
}

var tag = regexp.MustCompile(`<[^>]*>`)

// clean makes one short line of a text somebody typed into a form somewhere.
func clean(s string) string {
	s = tag.ReplaceAllString(html.UnescapeString(s), " ")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r) || r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 160 {
		r = append(r[:159], '…')
	}
	return string(r)
}

// address accepts only what is safe to hand to a browser and to the settings.
func address(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(s, "@,#\"'<> \r\n") {
		return ""
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.EscapedPath(), "/")
}

// place reports whether a position can be drawn; many leave it at 0, 0.
func place(lat, lon float64) bool {
	return math.Abs(lat) <= 90 && math.Abs(lon) <= 180 && !(lat == 0 && lon == 0)
}

func number(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return max(n, 0) }

// common reads the fields that a Kiwi and a Web-888 write alike.
func common(kind string, m map[string]string) (r Receiver, ok bool) {
	r = Receiver{Kind: kind, Name: clean(m["name"]), URL: address(m["url"]), Place: clean(m["loc"]), Antenna: clean(m["antenna"]), Users: number(m["users"]), Open: true}
	if _, err := fmt.Sscanf(m["gps"], "(%g, %g)", &r.Lat, &r.Lon); err != nil || r.URL == "" || !place(r.Lat, r.Lon) {
		return r, false
	}
	if a, b, ok := strings.Cut(m["bands"], "-"); ok {
		r.Lo, r.Hi = float64(number(a)), float64(number(b))
	}
	if a, _, _ := strings.Cut(m["snr"], ","); number(a) > 0 {
		r.SNR = strconv.Itoa(number(a))
	}
	return r, true
}

var comma = regexp.MustCompile(`,(\s*[\]}])`)

// parseKiwi reads a script: comments, then "var kiwisdr_com = [ … ]" with commas
// where JSON has none.
func parseKiwi(b []byte) (l []Receiver, err error) {
	s := string(b)
	i, j := strings.Index(s, "["), strings.LastIndex(s, "]")
	if i < 0 || j < i {
		return nil, errors.New("keine Daten")
	}
	var all []map[string]string
	if err := json.Unmarshal([]byte(comma.ReplaceAllString(s[i:j+1], "$1")), &all); err != nil {
		return nil, err
	}
	for _, m := range all {
		r, ok := common("KiwiSDR", m)
		if !ok || m["offline"] == "yes" || m["status"] != "active" {
			continue
		}
		r.Places = number(m["users_max"])
		// The operator's word on programs like this one, see also flex.Remote.
		switch v, told := m["ext_api"]; {
		case !told:
			r.Open, r.Why = false, "Der Betreiber sagt nicht, ob andere Programme erlaubt sind."
		case number(v) == 0:
			r.Open, r.Why = false, "Der Betreiber erlaubt nur den Browser."
		}
		l = append(l, r)
	}
	return l, nil
}

func parseWeb888(b []byte) (l []Receiver, err error) {
	var all struct{ Devices []map[string]string }
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	for _, m := range all.Devices {
		r, ok := common("Web-888", m)
		if !ok || !strings.EqualFold(m["status"], "active") {
			continue
		}
		r.Places = number(m["max_users"])
		l = append(l, r)
	}
	return l, nil
}

// parseBook finds the data inside the page with the map.
func parseBook(b []byte) (l []Receiver, err error) {
	const mark = "var receivers = "
	i := strings.Index(string(b), mark)
	if i < 0 {
		return nil, errors.New("keine Daten")
	}
	var all []struct {
		Label     string
		Location  struct{ Coordinates []float64 }
		Receivers []struct{ Label, URL, Type string }
	}
	if err := json.NewDecoder(strings.NewReader(string(b[i+len(mark):]))).Decode(&all); err != nil {
		return nil, err
	}
	for _, s := range all {
		c := s.Location.Coordinates
		if len(c) != 2 || !place(c[1], c[0]) {
			continue
		}
		for _, x := range s.Receivers {
			if u := address(x.URL); u != "" && x.Type == "OpenWebRX" {
				l = append(l, Receiver{Kind: "OpenWebRX", Name: clean(x.Label), URL: u, Place: clean(s.Label), Lat: c[1], Lon: c[0], Open: true})
			}
		}
	}
	return l, nil
}
