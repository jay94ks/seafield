// SPDX-License-Identifier: Apache-2.0

package l4

import (
	"bytes"
	"errors"
	"io"
	"net"
	"time"
)

// TLS passthrough reads the server name from the ClientHello and never
// decrypts anything: the bytes read go back in front of the connection, so
// whichever side takes it (the passthrough backend, or the HTTP server for a
// host that terminates TLS here) sees the stream from its first byte.

const (
	// MaxClientHello is the largest ClientHello record read (the TLS record
	// limit is 16 KiB).
	MaxClientHello = 16 << 10
	// DefaultHelloTimeout bounds the wait for it.
	DefaultHelloTimeout = 5 * time.Second
)

var (
	// ErrNotTLS: the first bytes are not a TLS handshake record. The
	// connection still replays them, so a plain HTTP client reaches the
	// server that answers it.
	ErrNotTLS = errors.New("l4: not a TLS ClientHello")
	// ErrHelloTooLarge: the ClientHello does not fit one record of the limit.
	ErrHelloTooLarge = errors.New("l4: ClientHello is too large")
)

// PeekServerName reads the TLS records of c's first handshake message (a
// ClientHello may be split over several records) and returns the SNI host
// name ("" when the hello has none) and a connection that replays every byte
// read. ErrNotTLS says the stream is not TLS: the replay is still returned,
// and the caller sends it where plain bytes go. A read error, a timeout or a
// hello over limit returns the error and the replay for the caller to close.
// Nothing is decrypted; an encrypted inner hello (ECH) shows only its outer
// name, which is whatever the client put there.
func PeekServerName(c net.Conn, limit int, timeout time.Duration) (name string, replay net.Conn, err error) {
	if limit <= 0 || limit > MaxClientHello {
		limit = MaxClientHello
	}
	if timeout <= 0 {
		timeout = DefaultHelloTimeout
	}
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var raw, payload []byte
	read := func(n int) bool {
		at := len(raw)
		raw = append(raw, make([]byte, n)...)
		got, rerr := io.ReadFull(c, raw[at:])
		raw = raw[:at+got]
		err = rerr
		return rerr == nil
	}
	for {
		if !read(5) {
			if len(raw) > 0 && raw[0] != 0x16 {
				err = ErrNotTLS
			}
			return "", newReplay(c, raw), err
		}
		if raw[len(raw)-5] != 0x16 {
			if len(payload) == 0 {
				return "", newReplay(c, raw), ErrNotTLS
			}
			return "", newReplay(c, raw), nil // a different record in the middle: no name
		}
		rec := int(raw[len(raw)-2])<<8 | int(raw[len(raw)-1])
		if rec == 0 || rec > 1<<14 || len(raw)+rec > limit+5*8 {
			return "", newReplay(c, raw), ErrHelloTooLarge
		}
		if !read(rec) {
			return "", newReplay(c, raw), err
		}
		payload = append(payload, raw[len(raw)-rec:]...)
		if len(payload) >= 4 {
			need := 4 + (int(payload[1])<<16 | int(payload[2])<<8 | int(payload[3]))
			if need > limit {
				return "", newReplay(c, raw), ErrHelloTooLarge
			}
			if len(payload) >= need {
				return serverName(payload[:need]), newReplay(c, raw), nil
			}
		}
		if len(payload) > limit {
			return "", newReplay(c, raw), ErrHelloTooLarge
		}
	}
}

// serverName reads the server_name extension of one handshake message.
func serverName(h []byte) string {
	// handshake header: type(1)=client_hello, length(3)
	if len(h) < 4 || h[0] != 1 {
		return ""
	}
	n := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
	if n > len(h)-4 {
		return ""
	}
	r := reader{b: h[4 : 4+n]}
	r.skip(2 + 32) // version, random
	r.skip(int(r.u8()))
	r.skip(int(r.u16()))
	r.skip(int(r.u8()))
	exts := r.take(int(r.u16()))
	if r.bad {
		return ""
	}
	e := reader{b: exts}
	for len(e.b) > 0 && !e.bad {
		typ := e.u16()
		body := e.take(int(e.u16()))
		if e.bad {
			return ""
		}
		if typ != 0 {
			continue
		}
		list := reader{b: body}
		list.u16() // list length
		for len(list.b) > 0 && !list.bad {
			nt := list.u8()
			name := list.take(int(list.u16()))
			if list.bad {
				return ""
			}
			if nt == 0 {
				return string(name)
			}
		}
		return ""
	}
	return ""
}

// reader is a bounds-checked cursor: any read past the end sets bad and
// yields zeros, so a short or hostile hello never panics.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if r.bad || n < 0 || n > len(r.b) {
		r.bad = true
		r.b = nil
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}
func (r *reader) skip(n int) { r.take(n) }
func (r *reader) u8() uint8 {
	if b := r.take(1); len(b) == 1 {
		return b[0]
	}
	return 0
}
func (r *reader) u16() uint16 {
	if b := r.take(2); len(b) == 2 {
		return uint16(b[0])<<8 | uint16(b[1])
	}
	return 0
}

// replayConn returns the bytes read before the rest of the stream.
type replayConn struct {
	net.Conn
	head *bytes.Reader
}

func newReplay(c net.Conn, head []byte) net.Conn {
	return &replayConn{Conn: c, head: bytes.NewReader(head)}
}

func (r *replayConn) Read(p []byte) (int, error) {
	if r.head != nil && r.head.Len() > 0 {
		return r.head.Read(p)
	}
	return r.Conn.Read(p)
}

// CloseWrite passes a half-close through where the connection has one.
func (r *replayConn) CloseWrite() error {
	if cw, ok := r.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}
