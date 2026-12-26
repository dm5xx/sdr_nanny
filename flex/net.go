package flex

import (
	"context"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

const discoveryPort = 4992

// ifAddr is one usable IPv4 address with its directed broadcast address.
type ifAddr struct{ ip, bcast net.IP }

func localAddrs() []ifAddr {
	var out []ifAddr
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil || n.IP.IsLinkLocalUnicast() {
				continue
			}
			ip, m := n.IP.To4(), n.Mask
			if len(m) == 16 {
				m = m[12:]
			}
			b := make(net.IP, 4)
			for k := range b {
				b[k] = ip[k] | ^m[k]
			}
			out = append(out, ifAddr{ip, b})
		}
	}
	return out
}

func reuse(_, _ string, c syscall.RawConn) error {
	var err error
	if e := c.Control(func(fd uintptr) { err = setReuse(fd) }); e != nil {
		return e
	}
	return err
}

// announce tells of a radio once a second on every interface, on this
// very PC (for a client next door on the loopback) and to any extra hosts.
func (s *Server) announce(text func(ip string) string, online func() bool, stop <-chan struct{}) {
	socks := map[string]net.PacketConn{}
	var addrs []ifAddr
	for n := 0; ; n++ {
		if n%5 == 0 {
			addrs = localAddrs()
			if s.cfg.IP != "" {
				ip := net.ParseIP(s.cfg.IP).To4()
				keep := []ifAddr{{ip, net.IPv4bcast.To4()}}
				for _, a := range addrs {
					if a.ip.Equal(ip) {
						keep = []ifAddr{a}
					}
				}
				addrs = keep
			}
		}
		send := func(from, to, adv string) {
			c := socks[from]
			if c == nil {
				lc := net.ListenConfig{Control: func(nw, ad string, rc syscall.RawConn) error {
					var err error
					rc.Control(func(fd uintptr) { err = setBroadcast(fd) })
					return err
				}}
				var err error
				if c, err = lc.ListenPacket(context.Background(), "udp4", from+":0"); err != nil {
					return
				}
				socks[from] = c
			}
			ua, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(to, fmt.Sprint(discoveryPort)))
			if err != nil {
				return
			}
			if _, err := c.WriteTo([]byte(text(adv)), ua); err != nil {
				c.Close()
				delete(socks, from)
			}
		}
		first := "127.0.0.1"
		if len(addrs) > 0 {
			first = addrs[0].ip.String()
		}
		if online() {
			for _, a := range addrs {
				send(a.ip.String(), a.bcast.String(), a.ip.String())
			}
			send("127.0.0.1", "127.0.0.1", first)
			for _, h := range s.cfg.Announce {
				if h = strings.TrimSpace(h); h != "" {
					send("0.0.0.0", h, s.routeTo(h, first))
				}
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
		}
	}
}

// routeTo finds which of our addresses a given host would see.
func (s *Server) routeTo(host, def string) string {
	if s.cfg.IP != "" {
		return s.cfg.IP
	}
	c, err := net.Dial("udp4", net.JoinHostPort(host, "9"))
	if err != nil {
		return def
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func (s *Server) discoveryText(ip string) string {
	s.mu.Lock()
	used := len(s.slices)
	s.mu.Unlock()
	return fmt.Sprintf("name=%s nickname=%s model=%s serial=%s version=%s ip=%s port=%d status=Available "+
		"callsign=%s mf_enable=1 max_slices=%d available_slices=%d max_panadapters=%d available_panadapters=%d bands=%s max_licensed_version=4",
		s.cfg.Name, s.cfg.Name, s.cfg.Model, s.cfg.Serial, version, ip, s.cfg.Port,
		s.cfg.Callsign, s.cfg.MaxSlices, s.cfg.MaxSlices-used, s.cfg.MaxSlices, s.cfg.MaxSlices, s.bands())
}
