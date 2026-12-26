package directory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const kiwi = `// comment
var kiwisdr_com =
[
	{ "status":"active", "offline":"no", "name":"Test &amp; <b>Co</b>", "bands":"0-30000000", "users":"2", "users_max":"4", "ext_api":"4",
	  "gps":"(57.141052, 12.343837)", "loc":"Varberg, Sweden", "snr":"41,39", "url":"http://a.example:8073", },
	{ "status":"active", "name":"zu", "users_max":"4", "ext_api":"0", "gps":"(1, 2)", "url":"http://b.example" },
	{ "status":"active", "name":"schweigt", "users_max":"4", "gps":"(1, 2)", "url":"http://c.example" },
	{ "status":"active", "offline":"yes", "gps":"(1, 2)", "url":"http://d.example" },
	{ "status":"active", "gps":"(0.0, 0.0)", "url":"http://e.example" },
	{ "status":"active", "gps":"(1, 2)", "url":"javascript:alert(1)" },
	{ "status":"active", "gps":"(1, 2)", "url":"http://x.example,http://y.example" },
]
;
`
const web888 = `{"devices":[
 {"url":"http://w.example:8073","name":"W","users":"1","max_users":"13","status":"active","bands":"0-64000000","gps":"(36.3, 137.9)","snr":"19,14"},
 {"url":"http://:8073","name":"kaputt","status":"active","gps":"(36.3, 137.9)"},
 {"url":"http://v.example","name":"weg","status":"Inaccessible","gps":"(36.3, 137.9)"}]}`
const book = `<html><script>var receivers = [{"label":"Bedford","location":{"coordinates":[-0.45,52.1],"type":"Point"},"receivers":[
 {"label":"A <br> B","version":"1","url":"http://o.example:8077/","type":"OpenWebRX"},{"label":"K","url":"http://k.example/","type":"KiwiSDR"}]}];
 more();</script></html>`

func TestGet(t *testing.T) {
	old := Sources
	defer func() { Sources = old }()
	broken, hits := false, 0
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if broken {
			w.Write([]byte("<html>Wartung"))
			return
		}
		w.Write([]byte(map[string]string{"/k": kiwi, "/w": web888, "/b": book}[r.URL.Path]))
	}))
	defer web.Close()
	Sources = []Source{{"KiwiSDR", web.URL + "/k", parseKiwi}, {"Web-888", web.URL + "/w", parseWeb888}, {"OpenWebRX", web.URL + "/b", parseBook}}
	cache := filepath.Join(t.TempDir(), "neu", "c.json")
	p := Get(context.Background(), cache, false)
	if len(p[0].Receivers) != 3 || len(p[1].Receivers) != 1 || len(p[2].Receivers) != 1 {
		t.Fatalf("%+v", p)
	}
	want := Receiver{Kind: "KiwiSDR", Name: "Test & Co", URL: "http://a.example:8073", Place: "Varberg, Sweden", SNR: "41", Lat: 57.141052, Lon: 12.343837,
		Hi: 30e6, Users: 2, Places: 4, Open: true}
	if p[0].Receivers[0] != want {
		t.Errorf("%+v", p[0].Receivers[0])
	}
	if a, b := p[0].Receivers[1], p[0].Receivers[2]; a.Open || b.Open || !strings.Contains(a.Why, "Browser") {
		t.Errorf("Sperre übersehen: %+v %+v", a, b)
	}
	if o := p[2].Receivers[0]; o.Name != "A B" || o.Lat != 52.1 || o.URL != "http://o.example:8077" {
		t.Errorf("%+v", o)
	}
	if Get(context.Background(), cache, false); hits != 3 {
		t.Errorf("frische Listen werden neu geholt (%d)", hits)
	}
	broken = true
	p = Get(context.Background(), cache, true)
	if len(p[0].Receivers) != 3 || p[0].Error == "" || time.Since(p[0].At) > time.Minute || p[0].At.IsZero() {
		t.Errorf("nach einem Fehler fehlen die alten Daten: %+v", p[0])
	}
}
