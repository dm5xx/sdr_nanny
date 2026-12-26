package flex

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeFlex is a FlexRadio as far as a relay can tell. All of it is on the loopback, the client included.
type fakeFlex struct {
	ln   net.Listener
	udp  *net.UDPConn
	mu   sync.Mutex
	in   []string
	c    net.Conn // the client's
	on   bool     // transmits
	mum  bool     // does not confirm the end
	dead bool     // takes everything and says nothing more
}

func newFakeFlex(t *testing.T) *fakeFlex {
	f := &fakeFlex{}
	var err error
	if f.ln, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	f.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	t.Cleanup(func() { f.ln.Close(); f.udp.Close() })
	go func() {
		for {
			c, err := f.ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeFlex) serve(c net.Conn) {
	defer c.Close()
	fmt.Fprint(c, "V1.4.0.0\nH1A2B3C4D\n")
	b := bufio.NewScanner(c)
	b.Split(anyLine)
	for b.Scan() {
		l := b.Text()
		seq, cmd, _ := strings.Cut(strings.TrimSpace(l), "|")
		seq = strings.TrimLeft(seq, "CD")
		f.mu.Lock()
		f.in = append(f.in, l)
		if cmd != "info" && cmd != "version" {
			f.c = c
		}
		mum, dead := f.mum, f.dead
		f.mu.Unlock()
		if dead {
			continue
		}
		switch {
		case cmd == "sub client all":
			fmt.Fprintf(c, "S1A2B3C4D|client 0x11111111 connected local_ptt=1 client_id=X program=SmartSDR-Win station=Shack\x7fPC\nS1A2B3C4D|client 0x22222222 connected\nR%s|0|\n", seq)
		case cmd == "sub radio all":
			fmt.Fprintf(c, "S1A2B3C4D|radio slices=4 mf_enable=0\nR%s|0|\n", seq)
		case cmd == "info":
			fmt.Fprintf(c, "R%s|0|model=\"FLEX-6600\",chassis_serial=\"1234-5678-6600-0001\",name=\"Mein Flex\",callsign=\"N0CALL\",num_slice=4,software_ver=4.3.19.42208\n", seq)
		case cmd == "version":
			fmt.Fprintf(c, "R%s|0|SmartSDR-MB=4.3.19.42208#PSoC=1\n", seq)
		case cmd == "xmit 1":
			fmt.Fprintf(c, "R%s|0|\nS1A2B3C4D|interlock tx_client_handle=0x1A2B3C4D state=TRANSMITTING\n", seq)
			f.set(true)
		case cmd == "xmit 0" && !mum:
			fmt.Fprintf(c, "R%s|0|\nS1A2B3C4D|interlock state=READY\n", seq)
			f.set(false)
		case strings.HasPrefix(cmd, "file "):
			fmt.Fprintf(c, "R%s|0|%s\n", seq, cmd[strings.LastIndex(cmd, " ")+1:]) // the test names the port
		default:
			fmt.Fprintf(c, "R%s|0|\n", seq)
		}
	}
	f.mu.Lock()
	if f.c == c {
		f.c = nil
	}
	f.mu.Unlock()
}

func (f *fakeFlex) set(on bool) { f.mu.Lock(); f.on = on; f.mu.Unlock() }
func (f *fakeFlex) sends() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.on }
func (f *fakeFlex) has(p string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.in {
		if strings.Contains(l, p) {
			return l
		}
	}
	return ""
}

type relayRig struct {
	f    *fakeFlex
	s    *Server
	r    *Relay
	stop chan struct{}
	done chan struct{}
	quit func()
}

func newRelay(t *testing.T, rec string) *relayRig {
	x := &relayRig{f: newFakeFlex(t), stop: make(chan struct{}), done: make(chan struct{})}
	x.s = New(Config{Name: "T", IP: "127.0.0.1"})
	x.s.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	go x.s.readUDP()
	x.r = &Relay{Radio: x.f.ln.Addr().String(), Record: rec}
	x.s.AddRelay(x.r)
	close(x.r.open)
	go func() { x.r.Run(x.stop); close(x.done) }()
	var once sync.Once
	x.quit = func() {
		once.Do(func() {
			close(x.stop)
			select {
			case <-x.done:
			case <-time.After(8 * time.Second):
				t.Error("endet nicht")
			}
			close(x.s.stop)
			x.s.udp.Close()
		})
	}
	t.Cleanup(x.quit)
	until(t, "das Radio", x.r.online)
	return x
}

type flexClient struct {
	net.Conn
	b *bufio.Reader
}

func (x *relayRig) client(t *testing.T) *flexClient {
	c, err := net.Dial("tcp4", x.r.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	k := &flexClient{c, bufio.NewReader(c)}
	k.want(t, "H1A2B3C4D")
	return k
}

func (c *flexClient) want(t *testing.T, p string) string {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		l, err := c.b.ReadString('\n')
		if err != nil {
			t.Fatalf("%s kommt nicht: %v", p, err)
		}
		if strings.HasPrefix(l, p) {
			return strings.TrimSpace(l)
		}
	}
}

func TestRelayFacts(t *testing.T) {
	x := newRelay(t, "")
	d := x.r.discovery("10.0.0.1")
	for _, p := range []string{"model=FLEX-6600 ", "name=Mein_Flex_via_SDR-Nanny ", "version=4.3.19.42208 ", "ip=10.0.0.1 ", "serial=0889-", "max_slices=4 ",
		"mf_enable=0 ", "gui_client_handles=0x11111111 ", "gui_client_programs=SmartSDR-Win ", "gui_client_stations=Shack\x7fPC "} {
		if !strings.Contains(d, p) {
			t.Errorf("%q fehlt in %q", p, d)
		}
	}
	if strings.Contains(d, "1234-5678") {
		t.Error("die Seriennummer des echten Radios: AetherSDR hielte beide für dasselbe")
	}
	if i := x.s.Info(); !i.Online || i.Flex == nil || i.Flex.Name != "Mein Flex" {
		t.Errorf("%+v", i.Flex)
	}
	if a := announced([]byte("\x38\x5f\x00\x01....model=FLEX-6400 serial=1-2 ip=10.0.0.7 port=4992\x00\x00"), net.IPv4(1, 2, 3, 4)); a != "10.0.0.7:4992" {
		t.Errorf("Ansage: %q", a)
	}
	if a := announced([]byte("name=x "+d), nil); a != "" {
		t.Errorf("findet sich selbst: %q", a)
	}
	for _, b := range []string{"", "serial=", "model=FLEX", "serial=\x00"} {
		if a := announced([]byte(b), nil); a != "" {
			t.Errorf("%q: %q", b, a)
		}
	}
}

// TestRelayLines: nothing is changed or lost, whatever it is and however it is cut.
func TestRelayLines(t *testing.T) {
	x := newRelay(t, "")
	c := x.client(t)
	for _, p := range []string{"C1|unbekannt=1 \x7f ü", "\nCD2|noch", " eins\rC3|", "drittes\n"} {
		fmt.Fprint(c, p)
		time.Sleep(20 * time.Millisecond)
	}
	c.want(t, "R3|0|")
	for _, l := range []string{"C1|unbekannt=1 \x7f ü\n", "CD2|noch eins\r", "C3|drittes\n"} {
		if x.f.has(l) != l {
			t.Errorf("%q kam nicht an", l)
		}
	}
	long := "S1|" + strings.Repeat("x", 300_000)
	x.f.mu.Lock()
	k := x.f.c
	x.f.mu.Unlock()
	go fmt.Fprint(k, long+"\n")
	if got := c.want(t, "S1|x"); got != long {
		t.Errorf("lange Zeile: %d", len(got))
	}
	k.Close() // the radio is gone: so is the client's connection
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadAll(c.b); err != nil {
		t.Errorf("Client bleibt verbunden: %v", err)
	}
}

func TestRelayStreams(t *testing.T) {
	x := newRelay(t, "")
	c := x.client(t)
	me, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer me.Close()
	port := me.LocalAddr().(*net.UDPAddr).Port
	fmt.Fprintf(c, "C5|client udpport %d\n", port)
	c.want(t, "R5|0|")
	var there int
	if fmt.Sscanf(x.f.has("udpport"), "C5|client udpport %d\n", &there); there == 0 || there == port {
		t.Fatalf("Port %d", there)
	}
	b := make([]byte, 2000)
	x.f.udp.WriteToUDP([]byte("Wasserfall"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: there})
	me.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := me.ReadFromUDP(b)
	if err != nil || string(b[:n]) != "Wasserfall" || from.Port != x.s.udp.LocalAddr().(*net.UDPAddr).Port {
		t.Fatalf("%q von %v: %v", b[:n], from, err)
	}
	// The way back goes to the port of the same number, here that of the fake.
	to := x.f.udp.LocalAddr().(*net.UDPAddr).Port
	if !x.r.datagram(to, me.LocalAddr().(*net.UDPAddr), []byte("Mikrofon")) {
		t.Fatal("kein Client des Durchgangs")
	}
	x.f.udp.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, from, err := x.f.udp.ReadFromUDP(b); err != nil || string(b[:n]) != "Mikrofon" || from.Port != there {
		t.Fatalf("%q von %v: %v", b[:n], from, err)
	}
	if x.r.datagram(to, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port + 1}, []byte("fremd")) {
		t.Error("nimmt ein fremdes Paket")
	}
}

func TestRelayFiles(t *testing.T) {
	x := newRelay(t, "")
	c := x.client(t)
	data := bytes.Repeat([]byte("Firmware"), 100_000)

	radio, _ := net.Listen("tcp4", "127.0.0.1:0")
	defer radio.Close()
	fmt.Fprintf(c, "C7|file upload %d db_import %d\n", len(data), radio.Addr().(*net.TCPAddr).Port)
	var port int
	fmt.Sscanf(c.want(t, "R7|"), "R7|0|%d", &port)
	if port == 0 || port == radio.Addr().(*net.TCPAddr).Port {
		t.Fatalf("Port %d", port)
	}
	up, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	go func() { up.Write(data); up.(*net.TCPConn).CloseWrite() }()
	a, _ := radio.Accept()
	got, _ := io.ReadAll(a)
	if !bytes.Equal(got, data) {
		t.Errorf("Upload: %d Byte", len(got))
	}
	fmt.Fprint(a, "fertig") // an answer after the end of the file still comes through
	a.Close()
	if s, _ := io.ReadAll(up); string(s) != "fertig" {
		t.Errorf("Antwort %q", s)
	}
	up.Close()

	// A download: the radio connects to the client, and the client accepts only the address it knows as the radio's.
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}}
	k, err := d.Dial("tcp4", x.r.ln.Addr().String())
	if err != nil {
		t.Skip(err) // not every system has the whole loopback network
	}
	defer k.Close()
	me, err := net.Listen("tcp4", "127.0.0.2:0")
	if err != nil {
		t.Fatal(err)
	}
	defer me.Close()
	port = me.Addr().(*net.TCPAddr).Port
	fmt.Fprintf(k, "C8|file download db_package %d\n", port)
	c = &flexClient{k, bufio.NewReader(k)}
	if l := c.want(t, "R8|"); l != fmt.Sprintf("R8|0|%d", port) {
		t.Error(l)
	}
	from, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	go func() { from.Write(data); from.Close() }()
	b, _ := me.Accept()
	defer b.Close()
	if got, _ := io.ReadAll(b); !bytes.Equal(got, data) || !b.RemoteAddr().(*net.TCPAddr).IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("Download: %d Byte von %v", len(got), b.RemoteAddr())
	}
}

func TestRelayUnkeys(t *testing.T) {
	for _, how := range []string{"Client weg", "Programmende", "ohne Bestätigung"} {
		t.Run(how, func(t *testing.T) {
			x := newRelay(t, "")
			c := x.client(t)
			fmt.Fprint(c, "C1|xmit 1\n")
			c.want(t, "S1A2B3C4D|interlock")
			if !x.f.sends() {
				t.Fatal("sendet nicht")
			}
			x.f.mu.Lock()
			x.f.mum = how == "ohne Bestätigung"
			x.f.mu.Unlock()
			if how == "Client weg" {
				fmt.Fprint(c, "C2|slice tune 0 14.0") // the end is missing: it must not spoil the command to stop
				c.Conn.(*net.TCPConn).SetLinger(0)
				c.Close()
				until(t, "das Ende der Sendung", func() bool { return !x.f.sends() })
			}
			x.quit()
			if x.f.has("|xmit 0") != fmt.Sprintf("C%d|xmit 0\n", relayUnkey) {
				t.Errorf("%q", x.f.has("xmit 0"))
			}
			if x.r.Owed() != (how == "ohne Bestätigung") {
				t.Errorf("Owed %v", x.r.Owed())
			}
		})
	}
	x := newRelay(t, "") // who only listened is not followed by commands
	c := x.client(t)
	fmt.Fprint(c, "C1|sub slice all\n")
	c.want(t, "R1|")
	x.quit()
	if l := x.f.has("xmit"); l != "" {
		t.Errorf("sendet %q", l)
	}
}

func TestRelayRecord(t *testing.T) {
	dir := t.TempDir()
	x := newRelay(t, dir)
	c := x.client(t)
	fmt.Fprint(c, "C1|client station Geheim\nC2|slice tune 0 14.074\nC3|cwx send \"DE N0CALL\"\nC4|info\nC5|client gui 11111111-2222-3333-4444-555555555555\nC6|x ip=192.168.1.77\n")
	c.want(t, "R6|")
	x.quit()
	l, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	if len(l) != 1 {
		t.Fatal(l)
	}
	b, _ := os.ReadFile(l[0])
	for _, p := range []string{"Geheim", "N0CALL", "Mein Flex", "1234-5678", "11111111", "192.168"} {
		if bytes.Contains(b, []byte(p)) {
			t.Errorf("%q steht in der Aufzeichnung:\n%s", p, b)
		}
	}
	for _, p := range []string{"> C2|slice tune 0 14.074", "< V1.4.0.0", `model="FLEX-6600"`, "software_ver=4.3.19.42208"} {
		if !bytes.Contains(b, []byte(p)) {
			t.Errorf("%q fehlt:\n%s", p, b)
		}
	}
}

// TestRelayLastWord: a client that keys on and on while the program ends does not have the last word.
func TestRelayLastWord(t *testing.T) {
	x := newRelay(t, "")
	c := x.client(t)
	go io.Copy(io.Discard, c.b)
	go func() {
		for i := 1; ; i++ {
			if _, err := fmt.Fprintf(c, "C%d|xmit %d\n", i, i%2); err != nil {
				return
			}
		}
	}()
	until(t, "die Sendung", func() bool { return x.f.has("xmit 1") != "" })
	x.quit()
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	ours := -1
	for i, l := range x.f.in {
		if strings.HasPrefix(l, fmt.Sprintf("C%d|", relayUnkey)) {
			ours = i
		} else if ours >= 0 && strings.HasSuffix(l, "xmit 1\n") {
			t.Fatalf("%q nach dem Abschalten", l)
		}
	}
	if ours < 0 || x.f.on {
		t.Error("nicht abgeschaltet")
	}
}

// TestRelayUnanswered: keyed, but the radio never said so and does not answer: nobody knows that it receives.
func TestRelayUnanswered(t *testing.T) {
	x := newRelay(t, "")
	c, idle := x.client(t), x.client(t)
	fmt.Fprint(idle, "C1|xmit 1\nC2|xmit 0\n") // has keyed once, long ago
	idle.want(t, "R2|")
	x.f.mu.Lock()
	x.f.dead = true
	x.f.mu.Unlock()
	fmt.Fprint(c, "C1|xmit 1\n")
	until(t, "die Taste", func() bool { return x.f.has("C1|xmit 1") != "" })
	time.Sleep(50 * time.Millisecond)
	c.Close()
	until(t, "die Warnung", x.r.Owed)
	x.f.mu.Lock()
	x.f.dead = false
	x.f.mu.Unlock()
	idle.Close() // its good end says nothing about the other; only the radio's word does
	x.quit()
}

// TestRelaySilentClient: a computer that lost its power while transmitting.
func TestRelaySilentClient(t *testing.T) {
	x := newRelay(t, "")
	c := x.client(t)
	fmt.Fprint(c, "C1|ping\nC2|xmit 1\n")
	c.want(t, "S1A2B3C4D|interlock")
	start := time.Now()
	for i := range 3 { // it lives: nothing is cut off
		time.Sleep(relaySilence / 3)
		fmt.Fprintf(c, "C%d|ping\n", 3+i)
	}
	if !x.f.sends() {
		t.Fatalf("nach %v abgeschaltet, obwohl der Client lebt", time.Since(start))
	}
	time.Sleep(relaySilence + 1500*time.Millisecond)
	if x.f.sends() {
		t.Error("sendet weiter")
	}
}

// TestRelayStaysUp: one refused connection does not shut out everybody while another client is connected.
func TestRelayStaysUp(t *testing.T) {
	x := newRelay(t, "")
	c := x.client(t)
	x.r.mu.Lock()
	good := x.r.addr
	x.r.addr = "127.0.0.1:1" // refuses
	x.r.mu.Unlock()
	k, err := net.Dial("tcp4", x.r.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(k)
	x.r.mu.Lock()
	x.r.addr = good
	x.r.mu.Unlock()
	if !x.r.online() {
		t.Error("abgemeldet, obwohl ein Client verbunden ist")
	}
	x.client(t)
	fmt.Fprint(c, "C1|x\n")
	c.want(t, "R1|")
}

// TestRelayRefusedPort: the radio refuses the port it named, and AetherSDR would now try 42607.
func TestRelayRefusedPort(t *testing.T) {
	radio, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", filePort))
	if err != nil {
		t.Skip(err)
	}
	defer radio.Close()
	x := newRelay(t, "")
	c := x.client(t)
	fmt.Fprint(c, "C7|file upload 3 db_import 1024\n") // nobody listens there
	var port int
	fmt.Sscanf(c.want(t, "R7|"), "R7|0|%d", &port)
	up, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(up, "abc")
	up.Close()
	radio.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	a, err := radio.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(a); string(b) != "abc" {
		t.Errorf("%q", b)
	}
}

// TestRelayDatagramAtTheEnd: packets still come in while the recording is closed.
func TestRelayDatagramAtTheEnd(t *testing.T) {
	x := newRelay(t, t.TempDir())
	stop, done := make(chan struct{}), make(chan struct{})
	from := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5555}
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				x.r.datagram(9, from, make([]byte, 100))
			}
		}
	}()
	for range 30 {
		c := x.client(t)
		fmt.Fprint(c, "C1|client udpport 5555\n")
		c.want(t, "R1|")
		c.Close()
	}
	close(stop)
	<-done
}
