package flex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every control in the pictures of AetherSDR has exactly one entry for a receiver and a transmitter together, and every
// entry has its control. After a new release of AetherSDR this names what somebody has to decide on (aether.go).
func TestAetherControls(t *testing.T) {
	b, err := os.ReadFile("../app/aether.json")
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		Version  string
		Controls map[string][]int
	}
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	if a.Version != AetherVersion {
		t.Errorf("pictures of %s, checked against %s", a.Version, AetherVersion)
	}
	for name, l := range map[string][]MappingInfo{
		"tuner": DeviceMappings(Samples, nil), "own receiver": DeviceMappings(OwnReceiver, &Offer{}), "internet": DeviceMappings(InternetReceiver, nil),
		"only transmitter": DeviceMappings(NoReception, &Offer{Mic: true})} {
		hits := map[string]int{}
		for _, m := range l {
			if m.Effect == "" || m.Control == "" {
				t.Errorf("%s: %q without explanation", name, m.Control)
			}
			for _, mark := range m.Marks {
				found := false
				for c := range a.Controls {
					if p, all := strings.CutSuffix(mark, "*"); c == mark || all && strings.HasPrefix(c, p) {
						hits[c]++
						found = true
					}
				}
				if !found {
					t.Errorf("%s: %q is not in the pictures", name, mark)
				}
			}
		}
		for c := range a.Controls {
			if hits[c] != 1 {
				t.Errorf("%s: %q has %d entries in aether.go", name, c, hits[c])
			}
		}
	}
}

func where(l []MappingInfo, control string) int {
	i := slices.IndexFunc(l, func(m MappingInfo) bool { return m.Control == control })
	if i < 0 {
		return -1
	}
	return l[i].Where
}

func TestDeviceMappings(t *testing.T) {
	kiwi := DeviceMappings(InternetReceiver, nil)
	if where(kiwi, "NB") != Nowhere || where(kiwi, "RIT") != InAether || where(kiwi, "VOX") != -1 || where(kiwi, "Übrige Regler") != Elsewhere {
		t.Error("KiwiSDR", kiwi)
	}
	if l := DeviceMappings(Samples, nil); where(l, "NB") != InAether || where(l, "TNF") != Nowhere {
		t.Error("tuner", l)
	}
	if l := DeviceMappings(NoReception, &Offer{Mic: true, Controls: []string{MicLevel}}); where(l, "NB") != -1 || where(l, "Mic Level") != InAether || where(l, "PROC") != Nowhere ||
		where(l, "Audio-Pegel") != OnCard {
		t.Error("transmitter", l)
	}
}

// What nobody has goes back to its true value, the rest is echoed, and something new is noted once.
func TestLacking(t *testing.T) {
	s := New(Config{Name: "T", Model: "FLEX-6700R", Port: 45993, IP: "127.0.0.1", MaxSlices: 4})
	s.AddSource("RX888", 61.44e6, 0, testFE{}, 1).SetOnline(true)
	go s.Run()
	defer s.Close()
	time.Sleep(200 * time.Millisecond)
	c, err := net.Dial("tcp", "127.0.0.1:45993")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	ask := func(seq int, cmd string) (o string) { // everything up to the answer to a ping behind it
		fmt.Fprintf(c, "C%d|%s\nC%d|ping\n", seq, cmd, seq+1)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		for !strings.Contains(o, fmt.Sprintf("R%d|", seq+1)) {
			l, err := r.ReadString('\n')
			if err != nil {
				t.Fatal(err, o)
			}
			o += l
		}
		return o
	}
	ask(1, "display panafall create")
	ask(3, "slice create pan=0x40000000 freq=14.1 mode=USB")
	if o := ask(5, "slice set 0 nrl=1 xit_on=1 lock=1 agc_threshold_mode=auto"); !strings.Contains(o, " nrl=0") || !strings.Contains(o, " xit_on=0") || !strings.Contains(o, " lock=1") ||
		!strings.Contains(o, " agc_threshold_mode=auto") {
		t.Error(o)
	}
	// The slider takes the threshold back, in one command and in two.
	if o := ask(7, "slice set 0 agc_threshold=30"); !strings.Contains(o, " agc_threshold_mode=manual") || !strings.Contains(o, " agc_threshold=30") {
		t.Error(o)
	}
	if o := ask(15, "slice set 0 agc_threshold_mode=maybe"); !strings.Contains(o, " agc_threshold_mode=manual") || strings.Contains(o, "R15|0|") {
		t.Error(o)
	}
	if o := ask(17, "sub license all"); !strings.Contains(o, "license feature name=auto_agc_t enabled=1") || !strings.Contains(o, "name=noise_reduction enabled=0") {
		t.Error(o)
	}
	for i, c := range []string{"ntp_sources create id=a address=b directive=server", "slice reset 0 dsp_param=all"} {
		if o := ask(61+2*i, c); strings.Contains(o, fmt.Sprintf("R%d|0|", 61+2*i)) {
			t.Error("not refused:", o)
		}
	}
	// AetherSDR writes some switches under other names than it reads them, and some buttons only follow a value that changes.
	for i, c := range [][3]string{{"slice set 0 lms_nr=1", " nrl=0"}, {"slice set 0 speex_nr=1", " nrs=0"}, {"slice set 0 rnnoise=1", " rnn=0"},
		{"slice set 0 lms_anf=1", " anfl=0"}, {"slice set 0 record=1", " record=1", " record=0"}, {"slice set 0 play=1", " play=disabled"},
		{"display pan set 0x40000000 wnb=1", " wnb=1", " wnb=0"}} {
		o := ask(21+2*i, c[0])
		if a, b := strings.Index(o, c[1]), strings.LastIndex(o, c[2]); a < 0 || b < 0 || c[2] != "" && b < a {
			t.Errorf("%s: %s", c[0], o)
		}
	}
	ask(41, "display pan set 0x40000000 pan_position=75 pan_position_enable=1")
	if u := s.Info().Unknown; len(u) != 0 {
		t.Error("known settings reported as new:", u)
	}
	if o := ask(9, "slice set 0 brandnew=1"); !strings.Contains(o, " brandnew=1") {
		t.Error("new setting not echoed:", o)
	}
	ask(11, "slice set 0 brandnew=0")
	ask(13, "beam me=up")
	if u := s.Info().Unknown; !slices.Equal(u, []string{"slice brandnew", "beam"}) {
		t.Error(u)
	}
}

// Switches that do nothing on a receiver without samples do not look as if they did.
func TestDeadSwitches(t *testing.T) {
	s := New(Config{Name: "T", Model: "FLEX-6700", MaxSlices: 4})
	d := s.AddDirect(s.AddTRX("IC7300", true), testDirect{})
	wide := s.AddSource("RX888", 61.44e6, 0, testFE{}, 1)
	web := &Source{direct: testDirect{}, trx: &TRX{remote: true}}
	for _, c := range []struct {
		r       *Source
		nb, rit bool
	}{{wide, true, true}, {d, false, false}, {web, false, true}} {
		if c.r.hasNB() != c.nb || c.r.hasRIT() != c.rit {
			t.Errorf("%+v: NB %v, RIT %v", c, c.r.hasNB(), c.r.hasRIT())
		}
	}
	x := &session{s: s, out: make(chan string, 10)}
	l := &slice{sess: x, pan: &pan{}, src: d, rit: true, extra: map[string]string{}}
	l.p.NB = true
	l.report("nb", "rit_on")
	if o := <-x.out; !strings.Contains(o, " nb=0") || !strings.Contains(o, " rit_on=0") {
		t.Error(o)
	}
	l.src = wide
	l.report("nb", "rit_on")
	if o := <-x.out; !strings.Contains(o, " nb=1") || !strings.Contains(o, " rit_on=1") {
		t.Error(o)
	}
}
