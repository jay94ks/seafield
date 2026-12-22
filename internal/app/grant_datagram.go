// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"time"
)

// The datagram side of the ingress backend grant. A udp seat on a gateway
// that is not a member of the app's network reaches the backend through the
// same stream grant as tcp (ingress_grant.go), with the request asking for
// Datagram: the owner dials udp to its own backend and the stream carries
// datagrams, each as a 2-byte big-endian length and its bytes. The stream is
// ordered and reliable, so a lost packet delays the ones behind it; a udp
// service is no worse off than on a tcp path and a stalled flow closes at its
// idle limit.

const maxGrantDatagram = 1<<16 - 1

// datagramConn is the gateway's end: a stream that Read and Write see as
// datagrams. Read returns one datagram (cut to b, like a udp socket); Write
// sends one, whole, from one goroutine at a time.
type datagramConn struct {
	net.Conn
	rmu, wmu sync.Mutex
}

func newDatagramConn(c net.Conn) net.Conn { return &datagramConn{Conn: c} }

func (c *datagramConn) Read(b []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	var head [2]byte
	if _, err := io.ReadFull(c.Conn, head[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(head[:]))
	take := min(n, len(b))
	if _, err := io.ReadFull(c.Conn, b[:take]); err != nil {
		return 0, err
	}
	if rest := n - take; rest > 0 {
		if _, err := io.CopyN(io.Discard, c.Conn, int64(rest)); err != nil {
			return 0, err
		}
	}
	return take, nil
}

func (c *datagramConn) Write(p []byte) (int, error) {
	if len(p) > maxGrantDatagram {
		// Nothing a udp client sends is this big; dropped like an oversize
		// datagram, the flow goes on.
		return len(p), nil
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	frame := make([]byte, 2+len(p))
	binary.BigEndian.PutUint16(frame, uint16(len(p)))
	copy(frame[2:], p)
	if _, err := c.Conn.Write(frame); err != nil {
		return 0, err
	}
	return len(p), nil
}

// datagramBridge is the owner's end: the stream's framed bytes on one side,
// its udp socket to the backend on the other. It is the io.ReadWriteCloser
// the grant handler returns (the transport copies both ways).
type datagramBridge struct {
	udp net.Conn
	// in collects written stream bytes until a whole frame is there.
	in  []byte
	buf []byte
	// out is a frame read from the backend that Read has not handed out.
	out []byte
	mu  sync.Mutex
}

func newDatagramBridge(udp net.Conn) *datagramBridge {
	return &datagramBridge{udp: udp, buf: make([]byte, maxGrantDatagram)}
}

// Read hands out the next datagram from the backend as one frame.
func (d *datagramBridge) Read(b []byte) (int, error) {
	if len(d.out) == 0 {
		n, err := d.udp.Read(d.buf)
		if err != nil {
			return 0, err
		}
		d.out = make([]byte, 2+n)
		binary.BigEndian.PutUint16(d.out, uint16(n))
		copy(d.out[2:], d.buf[:n])
	}
	n := copy(b, d.out)
	d.out = d.out[n:]
	return n, nil
}

// Write takes stream bytes and sends each whole frame to the backend. A
// frame is bounded by its 2-byte length, so the buffer never holds more than
// one frame and a header.
func (d *datagramBridge) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.in = append(d.in, p...)
	for len(d.in) >= 2 {
		n := int(binary.BigEndian.Uint16(d.in))
		if len(d.in) < 2+n {
			break
		}
		if _, err := d.udp.Write(d.in[2 : 2+n]); err != nil {
			return 0, err
		}
		d.in = d.in[2+n:]
	}
	if len(d.in) == 0 {
		d.in = nil
	}
	return len(p), nil
}

func (d *datagramBridge) Close() error { return d.udp.Close() }

var _ io.ReadWriteCloser = (*datagramBridge)(nil)

func (d *datagramBridge) SetReadDeadline(t time.Time) error { return d.udp.SetReadDeadline(t) }
