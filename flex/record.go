package flex

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// recorder writes down what a client and a real FlexRadio say to each other, to learn from it: the lines, and of the
// packets only how many. Nothing in it tells whose station it is. It never delays anybody: what the disk cannot take is lost.
type recorder struct {
	in   chan recorded
	done chan struct{}
}

type recorded struct {
	at   time.Time
	dir  byte
	text string // empty: a packet
	key  string
	size int
}

const recordMax, recordFiles = 20 << 20, 10 // bytes in a file, files kept

func record(dir string) *recorder {
	name := filepath.Join(dir, "flexradio-"+time.Now().Format("20060102-150405.000")+".log")
	err := os.MkdirAll(dir, 0o755)
	old, _ := filepath.Glob(filepath.Join(dir, "flexradio-*.log")) // sorted, the oldest first
	for len(old) >= recordFiles {
		os.Remove(old[0])
		old = old[1:]
	}
	var f *os.File
	if err == nil {
		f, err = os.Create(name)
	}
	if err != nil {
		log.Printf("[flexradio] Aufzeichnung nicht möglich: %v", err)
		return nil
	}
	log.Printf("[flexradio] zeichnet auf: %s", name)
	r := &recorder{in: make(chan recorded, 8192), done: make(chan struct{})}
	go r.run(f)
	return r
}

func (r *recorder) put(e recorded) {
	select {
	case r.in <- e:
	default:
	}
}

func (r *recorder) line(dir byte, l []byte) {
	if r != nil {
		r.put(recorded{at: time.Now(), dir: dir, text: strings.TrimRight(string(l), "\r\n")})
	}
}

func (r *recorder) packet(dir byte, port int, b []byte) {
	if r == nil {
		return
	}
	k := fmt.Sprintf("Port %d, %d Byte", port, len(b))
	if len(b) >= vitaHeader {
		k = fmt.Sprintf("Port %d, Strom %08X, Klasse %04X", port, binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint16(b[14:]))
	}
	r.put(recorded{at: time.Now(), dir: dir, key: k, size: len(b)})
}

// close is called once nobody writes any more.
func (r *recorder) close() {
	if r != nil {
		close(r.in)
		<-r.done
	}
}

func (r *recorder) run(f *os.File) {
	defer close(r.done)
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	start, size := time.Now(), 0
	type sum struct{ n, bytes int }
	sums := map[string]sum{}
	say := func(at time.Time, s string) {
		if size < recordMax {
			n, _ := fmt.Fprintf(w, "%9.3f %s\n", at.Sub(start).Seconds(), s)
			if size += n; size >= recordMax {
				fmt.Fprintln(w, "= Ende der Aufzeichnung: Datei voll")
			}
		}
	}
	tell := func() {
		var l []string
		for k, v := range sums {
			l = append(l, fmt.Sprintf("%s: %d Pakete, %d Byte", k, v.n, v.bytes))
		}
		slices.Sort(l)
		for _, s := range l {
			say(time.Now(), "= "+s)
		}
		clear(sums)
		w.Flush()
	}
	defer tell()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case e, ok := <-r.in:
			if !ok {
				return
			}
			if e.text != "" {
				say(e.at, string(e.dir)+" "+anonymous(e.text))
				continue
			}
			k := string(e.dir) + " " + e.key
			sums[k] = sum{sums[k].n + 1, sums[k].bytes + e.size}
		case <-t.C:
			tell()
		}
	}
}

var private = []struct {
	at *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`(?i)\b([a-z_]*(?:serial|callsign|nickname|station|host|client_id|owner|location|grid|lat|lon|latitude|longitude|gps|mac|ssid|email|user|token|hosts|stations)|name|rx_msg|text|comment|spotter_callsign)=("[^"]*"|\S*)`), "$1=*"},
	{regexp.MustCompile(`(?i)(\bclient (?:gui|station|program|bind)|\bradio (?:name|callsign)|\bcwx (?:send|insert|macro)|\bspot add) .*`), "$1 *"},
	{regexp.MustCompile(`(?i)\|gps .*`), "|gps *"},
	{regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "*"},
	{regexp.MustCompile(`\b\d{4}-\d{4}-\d{4}-\d{4}\b`), "*"},
	{regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[-:]){5}[0-9a-f]{2}\b`), "*"},
}

var address = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)

func anonymous(s string) string {
	for _, p := range private {
		s = p.at.ReplaceAllString(s, p.to)
	}
	return address.ReplaceAllStringFunc(s, func(a string) string { // a version like 1.4.0.0 stays
		if strings.HasPrefix(a, "10.") || strings.HasPrefix(a, "192.") || strings.HasPrefix(a, "172.") || len(a) > 9 {
			return "*"
		}
		return a
	})
}
