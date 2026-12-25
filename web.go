package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"rx888flex/flex"
)

//go:embed web.html
var page []byte

func serveWeb(addr string, s *flex.Server, browser bool) {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Write(page)
	})
	k := s.KiwiHandler() // the same port a KiwiSDR or Web-888 uses
	if s.HasKiwi() {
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
	if browser {
		openBrowser("http://localhost:" + port)
	}
	(&http.Server{Handler: m, ReadHeaderTimeout: 5 * time.Second}).Serve(l)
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
