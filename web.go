package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"rx888flex/flex"
)

//go:embed web.html
var page []byte

// serveWeb serves the status page and, on the same port, hf as a Web-888; nil: there is none.
func serveWeb(addr string, s *flex.Server, hf *flex.Source) {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Write(page)
	})
	if hf != nil {
		k := hf.KiwiHandler() // the same port a KiwiSDR or Web-888 uses
		m.Handle("GET /status", k)
		m.Handle("GET /kiwi/", k)
		m.Handle("GET /ws/kiwi/", k)
	}
	m.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(s.Info())
	})
	m.HandleFunc("POST /api/gain", func(w http.ResponseWriter, r *http.Request) {
		// A foreign web page cannot send this content type without a preflight,
		// and a page that reaches us under a borrowed name has the wrong origin.
		if o := r.Header.Get("Origin"); o != "" && !strings.HasSuffix(o, "//"+r.Host) {
			http.Error(w, "fremde Herkunft", http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "application/json erwartet", http.StatusUnsupportedMediaType)
			return
		}
		var q struct {
			Name string
			Gain *float64
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1000)).Decode(&q); err != nil {
			http.Error(w, "ungültige Anfrage", http.StatusBadRequest)
			return
		}
		if !s.Gain(q.Name, q.Gain) {
			http.Error(w, "unbekannter Empfänger", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	l, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("[web] Statusseite nicht verfügbar: %v", err)
		return
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	log.Printf("[web] Statusseite: http://localhost:%s", port)
	if hf != nil {
		hf.SetWebPort(l.Addr().(*net.TCPAddr).Port)
	}
	(&http.Server{Handler: m, ReadHeaderTimeout: 5 * time.Second}).Serve(l)
}

// facePort is the port of a receiver's own Web-888 face: fixed for each device, because AetherSDR remembers it. They
// lie below the status page; the ports above it belong to OpenWebRX.
func facePort(web, below int) int {
	if web == 0 { // any free one
		return 0
	}
	return web - below
}

// serveFace offers one receiver as a Web-888, for AetherSDR on a real FlexRadio.
func serveFace(web string, below int, name string, r *flex.Source) {
	host, p, err := net.SplitHostPort(web)
	port, err2 := net.LookupPort("tcp", p)
	if err != nil || err2 != nil || port != 0 && port <= below {
		log.Printf("[web] %s ist nicht als Web-888 erreichbar: web = %s", name, web)
		return
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(facePort(port, below))))
	if err != nil {
		log.Printf("[web] %s ist nicht als Web-888 erreichbar: %v", name, err)
		return
	}
	port = l.Addr().(*net.TCPAddr).Port
	log.Printf("[web] %s ist als Web-888 auf Port %d erreichbar", name, port)
	r.SetWebPort(port)
	(&http.Server{Handler: r.KiwiHandler(), ReadHeaderTimeout: 5 * time.Second}).Serve(l)
}

// serveOWRX offers one OpenWebRX receiver in the Web-888 protocol on its own port.
func serveOWRX(port int, url string) {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		log.Printf("[openwebrx] Port %d nicht verfügbar: %v", port, err)
		return
	}
	log.Printf("[openwebrx] %s ist als Web-888 auf Port %d erreichbar", url, port)
	(&http.Server{Handler: (&flex.OWRX{URL: url}).Handler(), ReadHeaderTimeout: 5 * time.Second}).Serve(l)
}
