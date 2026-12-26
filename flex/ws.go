package flex

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A minimal WebSocket server side (RFC 6455): enough for the KiwiSDR protocol,
// with no dependency outside the standard library.
type wsConn struct {
	c      net.Conn
	r      *bufio.Reader
	wm     sync.Mutex
	client bool // we dialled: mask what we send, expect unmasked frames
	text   bool // whether the last message read was a text frame
}

func wsUpgrade(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "WebSocket erwartet", http.StatusBadRequest)
		return nil, errors.New("not a websocket request")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("no hijack")
	}
	c, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Time{})
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, err = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(h[:]) + "\r\n\r\n"))
	if err != nil {
		c.Close()
		return nil, err
	}
	if t, ok := c.(*net.TCPConn); ok {
		t.SetNoDelay(true)
	}
	return &wsConn{c: c, r: rw.Reader}, nil
}

// read returns the next complete text or binary message.
func (w *wsConn) read(idle time.Duration) ([]byte, error) {
	var msg []byte
	for {
		w.c.SetReadDeadline(time.Now().Add(idle))
		var h [2]byte
		if _, err := io.ReadFull(w.r, h[:]); err != nil {
			return nil, err
		}
		n := uint64(h[1] & 127)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(w.r, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(w.r, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		limit := uint64(1 << 16) // nothing a client sends is large
		if w.client {
			limit = 4 << 20
		}
		masked := h[1]&128 != 0
		if masked == w.client || n > limit || uint64(len(msg))+n > limit {
			return nil, errors.New("websocket: bad frame")
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.r, mask[:]); err != nil {
				return nil, err
			}
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.r, p); err != nil {
			return nil, err
		}
		for i := range p {
			p[i] ^= mask[i&3]
		}
		switch op := h[0] & 15; op {
		case 8:
			return nil, io.EOF
		case 9:
			w.write(10, p)
			continue
		case 10:
			continue
		case 0, 1, 2:
			if op != 0 {
				w.text = op == 1
			}
			msg = append(msg, p...)
		default:
			return nil, errors.New("websocket: bad opcode")
		}
		if h[0]&128 != 0 {
			return msg, nil
		}
	}
}

func (w *wsConn) write(op byte, p []byte) error {
	h := make([]byte, 0, 10+len(p))
	h = append(h, 0x80|op)
	switch {
	case len(p) < 126:
		h = append(h, byte(len(p)))
	case len(p) < 65536:
		h = append(h, 126, byte(len(p)>>8), byte(len(p)))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 127), uint64(len(p)))
	}
	if w.client {
		h[1] |= 128
		var m [4]byte
		rand.Read(m[:])
		h = append(h, m[:]...)
		for i, b := range p {
			h = append(h, b^m[i&3])
		}
		p = nil
	}
	w.wm.Lock()
	defer w.wm.Unlock()
	w.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := w.c.Write(append(h, p...))
	if err != nil {
		w.c.Close() // perhaps after half a frame: nothing sensible can follow
	}
	return err
}

// wsDial opens a client connection to an http(s) or ws(s) URL.
func wsDial(raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	secure := u.Scheme == "https" || u.Scheme == "wss"
	host := u.Host
	if u.Port() == "" {
		host += map[bool]string{false: ":80", true: ":443"}[secure]
	}
	d := net.Dialer{Timeout: 8 * time.Second}
	var c net.Conn
	if secure {
		c, err = tls.DialWithDialer(&d, "tcp", host, nil)
	} else {
		c, err = d.Dial("tcp", host)
	}
	if err != nil {
		return nil, err
	}
	var k [16]byte
	rand.Read(k[:])
	path := u.RequestURI()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, base64.StdEncoding.EncodeToString(k[:]))
	head := &io.LimitedReader{R: c, N: 128 << 10} // the answer of a stranger
	r := bufio.NewReaderSize(head, 64<<10)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != 101 {
		c.Close()
		if err == nil {
			err = fmt.Errorf("kein WebSocket unter %s (HTTP %d)", raw, resp.StatusCode)
		}
		return nil, err
	}
	head.N = math.MaxInt64
	c.SetDeadline(time.Time{})
	return &wsConn{c: c, r: r, client: true}, nil
}
