// Package flex makes a wideband receiver look like a FlexRadio on the network:
// discovery, the SmartSDR text protocol over TCP, and VITA-49 streams over UDP.
//
// Which commands and status fields matter, and how they are decoded, was taken
// from the source of AetherSDR (the client) and of Aether-gate (an existing
// bridge). See NOTICE.md.
package flex

import (
	"context"
	"fmt"
	"log"
	"math"
	"net"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The newest firmware of a FLEX-6000 known to AetherSDR, which offers functions by it; the
// API has a version of its own, sent as the first line of a connection.
const (
	version    = "4.3.16.42034"
	apiVersion = "1.4.0.0"
)

type Config struct {
	Name, Callsign, Model, Serial string
	IP                            string // advertise and bind only this address
	Port                          int
	Announce                      []string // extra hosts that get discovery by unicast
	MaxSlices                     int
	ListenAlong                   bool    // Web-888 and OpenWebRX clients hear what the station transmits
	SWRLimit                      float64 // more ends a transmission and locks the transmitter, 0 = off
}

// FrontEnd is the receiver hardware behind the server.
type FrontEnd interface {
	SetGain(db float64) error
	NetGain() float64
	FullScaleDBm() float64
	GainRange() (lo, hi int)
	State() string
}

// Tuner is a front end that sees only a window of the bands and can move it.
// Its samples are real, with the tuned frequency in the middle at FS/4.
type Tuner interface {
	SetCenter(hz float64)
	// Window describes what is received around the tuned frequency: well
	// received to use, displayed to show; wanted signals are put off Hz beside
	// the middle, and the tuned frequency never goes below least.
	Window() (use, show, off, least float64)
	AutoMax() int // where the automatic gain stops
}

type Server struct {
	cfg     Config
	sources []*Source // fixed before Run
	trxs    []*TRX    // fixed before Run
	cw      *keyer
	slack   int // blocks of slack in the audio mixer
	stop    chan struct{}

	mu       sync.Mutex // sessions, slices, pans and everything in them
	sessions map[*session]bool
	slices   map[int]*slice
	pans     map[int]*pan
	nextH    uint32
	unknown  []string // see strange
	txBy     *session // who keyed
	tuned    *tuning  // a TUNE is on the air
	atuOf    *atuRun  // its antenna tuner is working
	level    *levelling
	txT      *TRX // which transceiver is keyed
	hand     *TRX // which one its operator keyed at the radio: only for the meters, nothing is controlled
	tail     int  // counts key changes
	ending   int  // the tail value whose release is under way
	txOn     atomic.Bool
	air      airing
	hideTx   bool // no own signal in the waterfall; a setting of the radio, as in a Flex

	audioMu   sync.Mutex // slice audio FIFOs and stream tables
	listeners map[*session]bool
	sent      int // audio samples per client so far, for the tests
	udp       *net.UDPConn
	relay     *Relay  // nil: no real FlexRadio
	bridge    *Bridge // nil: no OpenWebRX port
}

func New(cfg Config) *Server {
	s := &Server{cfg: cfg, slack: 3, stop: make(chan struct{}),
		sessions: map[*session]bool{}, listeners: map[*session]bool{}, slices: map[int]*slice{}, pans: map[int]*pan{}, nextH: 0x4A880000}
	s.air.off = !cfg.ListenAlong
	s.cw = newKeyer(s)
	return s
}

func (s *Server) online() bool { return s.firstOnline() != nil }

func (s *Server) bands() string {
	b := "2200m,630m,160m,80m,60m,40m,30m,20m,17m,15m,12m,10m"
	for _, r := range s.sources {
		if r.maxHz() > 50e6 {
			return b + ",6m"
		}
	}
	return b
}

func (s *Server) housekeeping() {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		s.tickTRX()
		for _, r := range s.sources {
			r.tick()
		}
	}
}

// Run serves until Close.
func (s *Server) Run() error {
	own := len(s.sources) > 0 || s.relay == nil // else only a real FlexRadio is passed on, and there is no radio of ours
	lc := net.ListenConfig{Control: func(nw, ad string, c syscall.RawConn) error {
		if runtime.GOOS == "windows" {
			return nil // SO_REUSEADDR means something dangerous there
		}
		return reuse(nw, ad, c)
	}}
	var ln net.Listener
	var err error
	if own {
		if ln, err = lc.Listen(context.Background(), "tcp4", fmt.Sprintf("%s:%d", s.cfg.IP, s.cfg.Port)); err != nil {
			return fmt.Errorf("TCP-Port %d ist belegt: %w", s.cfg.Port, err)
		}
	}
	// A FlexRadio sends its streams from port 4993, and AetherSDR pings that port
	// to open host firewalls for the way back.
	ulc := net.ListenConfig{Control: lc.Control}
	pc, err := ulc.ListenPacket(context.Background(), "udp4", s.cfg.IP+":4993")
	if err != nil {
		log.Printf("[flex] UDP 4993 belegt, nehme einen freien Port: %v", err)
		if pc, err = ulc.ListenPacket(context.Background(), "udp4", s.cfg.IP+":0"); err != nil {
			return err
		}
	}
	s.udp = pc.(*net.UDPConn)
	s.udp.SetWriteBuffer(4 << 20)
	go s.readUDP()
	if s.canTX() || s.relay != nil {
		pc, err := ulc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("%s:%d", s.cfg.IP, txPort))
		if err != nil {
			return fmt.Errorf("UDP-Port %d für das Sende-Audio ist belegt (läuft das Programm schon?): %w", txPort, err)
		}
		c := pc.(*net.UDPConn)
		go s.readTX(c)
		go func() { <-s.stop; c.Close() }()
	}
	if s.relay != nil {
		close(s.relay.open)
	}
	if !own {
		<-s.stop
		s.udp.Close()
		return nil
	}
	go s.announce(s.discoveryText, s.online, s.stop)
	go s.housekeeping()
	go s.cw.run()
	go func() { <-s.stop; ln.Close(); s.udp.Close() }()
	log.Printf("[flex] bereit: %s \"%s\" auf TCP %d, höchstens %d Slices", s.cfg.Model, s.cfg.Name, s.cfg.Port, s.cfg.MaxSlices)
	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-s.stop:
				return nil
			default:
				time.Sleep(100 * time.Millisecond)
				continue
			}
		}
		if !s.online() {
			c.Close()
			continue
		}
		go s.serve(c.(*net.TCPConn))
	}
}

func (s *Server) Close() { close(s.stop) }

// readUDP drains the stream socket. A datagram from a client tells us which
// address its streams really have to go to when a NAT or VPN sits in between.
func (s *Server) readUDP() {
	b := make([]byte, 2048)
	for {
		n, from, err := s.udp.ReadFromUDP(b)
		if err != nil {
			select {
			case <-s.stop:
				return
			default: // e.g. ICMP port unreachable on Windows
				time.Sleep(time.Millisecond)
				continue
			}
		}
		if s.relay.datagram(4993, from, b[:n]) {
			continue
		}
		s.mu.Lock()
		var hit *session
		same := 0
		for x := range s.sessions {
			if x.peer.Equal(from.IP) {
				hit = x
				same++
			}
		}
		if same == 1 {
			if d := hit.dest.Load(); d == nil || d.Port != from.Port {
				hit.dest.Store(&net.UDPAddr{IP: from.IP, Port: from.Port})
			}
		}
		s.mu.Unlock()
	}
}

// Info is a snapshot for the status page.
type Info struct {
	Name, Model     string
	Online          bool
	Sources         []SourceInfo
	TRX             []TRXInfo
	Clients, Slices []string
	Flex            *RelayInfo  `json:",omitempty"` // the real FlexRadio, if one is passed on
	Bridge          *BridgeInfo `json:",omitempty"` // the OpenWebRX port, if it is switched on
	Detail          []SliceInfo `json:"-"`          // Slices for the window, not part of the web API
	Unknown         []string    `json:",omitempty"` // what AetherSDR asked for and this program does not know
}

type SliceInfo struct {
	Letter, Mode, Source string
	Freq, DBm            float64
	TX                   string // the transmitter behind it, if it carries the TX
	Active               bool   // the one selected in its AetherSDR
}

type SourceInfo struct {
	Name, State  string
	Online       bool
	Direct       bool // a transceiver's own receiver: no converter, no gain
	Remote       bool // a receiver on the internet; Direct is set, too
	Gain         float64
	Lo, Hi       int
	AutoGain     bool
	PeakDBFS     float64
	Blocks, Lost int64
	WebPort      int // where it can be reached as a Web-888, 0 = nowhere
}

type TRXInfo struct {
	Name, State, Mic string
	Online, TX       bool
	Power            int        // percent, 0 = unknown
	Drive            int        // percent, -1 = it has no such control
	Audio            *float64   // level of the audio in dB, nil = nothing to set
	Level            *LevelInfo `json:",omitempty"`
	Hints            []string
	Locked           string        `json:",omitempty"` // why it must not transmit until the user releases it
	Map              []MappingInfo // what AetherSDR's controls do here
}

func (s *Server) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := Info{Name: s.cfg.Name, Model: s.cfg.Model, Online: s.online(), Unknown: slices.Clone(s.unknown)}
	for _, r := range s.sources {
		lo, hi := r.fe.GainRange()
		i.Sources = append(i.Sources, SourceInfo{Name: r.Name, State: r.fe.State(), Online: r.online(), Direct: r.direct != nil, Remote: r.trx != nil && r.trx.remote, Gain: r.gain, Lo: lo, Hi: hi,
			AutoGain: r.autoGain, PeakDBFS: math.Float64frombits(r.peak.Load()), Blocks: r.wb.Blocks.Load(), Lost: r.wb.Lost.Load(), WebPort: int(r.webPort.Load())})
	}
	for _, t := range s.trxs {
		o := TRXInfo{Name: t.Name, State: t.rig.State(), Online: t.up, TX: t.TX, Drive: -1, Locked: t.lockText(), Hints: t.rig.Hints()}
		if d, ok := t.rig.(Driver); ok {
			o.Drive = d.Drive()
		}
		if t.levelled() {
			db := decibel(t.mic.gain)
			o.Audio = &db
			if t.levelable() {
				l := t.level
				l.Busy = s.level != nil && s.level.t == t
				o.Level = &l
			}
		}
		if t.TX && t.up {
			o.Map = t.mappings()
		}
		if t.mic != nil {
			o.Mic = t.mic.out.State()
		}
		i.TRX = append(i.TRX, o)
	}
	for x := range s.sessions {
		i.Clients = append(i.Clients, strings.TrimSpace(x.peer.String()+" "+x.program))
	}
	if s.relay != nil {
		i.Flex = s.relay.info()
		i.Online = i.Online || i.Flex.Online
		i.Clients = append(i.Clients, s.relay.clients()...)
	}
	i.Bridge = s.bridge.info()
	i.Clients = append(i.Clients, s.bridge.listeners()...)
	sort.Strings(i.Clients)
	for _, r := range s.sources {
		_, k := r.kiwi.users()
		i.Clients = append(i.Clients, k...)
	}
	for k := 0; k < 64; k++ {
		if l := s.slices[k]; l != nil {
			t := ""
			if l.tx {
				t = "  sendet über " + l.trx.name()
			}
			d := SliceInfo{Letter: l.letter(), Mode: l.p.Mode, Source: l.src.Name, Freq: l.p.Freq, DBm: l.rx.SMeter(), Active: l.active}
			if l.tx {
				d.TX = l.trx.name()
			}
			i.Detail = append(i.Detail, d)
			i.Slices = append(i.Slices, fmt.Sprintf("%s  %.6f MHz  %s  %s  %.0f dBm%s", l.letter(), l.p.Freq/1e6, l.p.Mode, l.src.Name, l.rx.SMeter(), t))
		}
	}
	return i
}

// Gain is the web page's gain control for one receiver; nil means automatic.
func (s *Server) Gain(name string, db *float64) bool {
	r := s.source(name)
	if r != nil {
		r.UserGain(db)
	}
	return r != nil
}
