// SPDX-License-Identifier: Apache-2.0

// Package packets is the packet side of the sfcd/sfvd contract: sfvd has no
// kernel TUN, wireguard-go reads and writes the packets of a seat over one
// long connection to sfcd (next-version/vpn-step2.md, piece 3). A frame is a
// 16-bit big-endian length and the IP packet. The connection is a stream, so
// a damaged length cannot be skipped over: any framing error ends the device
// and sfvd opens a new connection.
package packets

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

// MaxPacket is the largest packet one frame carries.
const MaxPacket = 65535

// ErrTooBig is returned by Write for a packet that does not fit a frame.
var ErrTooBig = errors.New("packets: packet is larger than a frame")

// Device is a tun.Device over a connection. It has no file descriptor.
type Device struct {
	cmu  sync.Mutex // guards conn
	conn net.Conn
	// dial, when set, replaces a connection that ended: sfcd restarted or the
	// socket broke. The packets in flight are lost (it is a datagram path);
	// the wireguard device above keeps its peers and sessions.
	dial   func() (net.Conn, error)
	logf   func(string, ...any)
	name   string
	mtu    int
	events chan tun.Event

	rmu sync.Mutex // one reader at a time (wireguard-go has one)
	wmu sync.Mutex
	wb  []byte

	once   sync.Once
	closed chan struct{}
}

var _ tun.Device = (*Device)(nil)

// New wraps conn. mtu is what the device reports to wireguard-go.
func New(conn net.Conn, name string, mtu int) *Device {
	d := &Device{conn: conn, name: name, mtu: mtu, logf: func(string, ...any) {}, events: make(chan tun.Event, 1), closed: make(chan struct{})}
	d.events <- tun.EventUp
	return d
}

// NewRedialing is a Device whose connection is replaced by dial whenever it
// ends. The first connection is made now; the error of that is returned, so a
// refusal of sfcd at the start is not retried forever.
func NewRedialing(dial func() (net.Conn, error), name string, mtu int, logf func(string, ...any)) (*Device, error) {
	c, err := dial()
	if err != nil {
		return nil, err
	}
	d := New(c, name, mtu)
	d.dial = dial
	if logf != nil {
		d.logf = logf
	}
	return d, nil
}

func (d *Device) current() net.Conn {
	d.cmu.Lock()
	defer d.cmu.Unlock()
	return d.conn
}

// replace swaps a connection that ended for a new one, waiting with a growing
// pause between tries until one is made or the device is closed. Only the
// reader calls it, so a writer sees the old connection fail until then.
func (d *Device) replace(old net.Conn) error {
	old.Close()
	pause := 100 * time.Millisecond
	for tries := 1; ; tries++ {
		select {
		case <-d.closed:
			return os.ErrClosed
		case <-time.After(pause):
		}
		c, err := d.dial()
		if err == nil {
			d.cmu.Lock()
			select {
			case <-d.closed:
				d.cmu.Unlock()
				c.Close()
				return os.ErrClosed
			default:
			}
			d.conn = c
			d.cmu.Unlock()
			d.logf("packets %s: stream is back after %d tries", d.name, tries)
			return nil
		}
		if tries == 1 {
			d.logf("packets %s: stream lost, redialing: %v", d.name, err)
		}
		if pause *= 2; pause > 5*time.Second {
			pause = 5 * time.Second
		}
	}
}

func (d *Device) File() *os.File           { return nil }
func (d *Device) MTU() (int, error)        { return d.mtu, nil }
func (d *Device) Name() (string, error)    { return d.name, nil }
func (d *Device) Events() <-chan tun.Event { return d.events }
func (d *Device) BatchSize() int           { return 1 }

// Read reads one packet into bufs[0][offset:]. A frame larger than the buffer
// is a protocol error, not a truncation: the stream is replaced (or the device
// ends when it cannot be).
func (d *Device) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	if len(bufs) == 0 || len(sizes) == 0 {
		return 0, nil
	}
	d.rmu.Lock()
	defer d.rmu.Unlock()
	for {
		c := d.current()
		n, err := d.readFrame(c, bufs[0], offset)
		if err == nil {
			sizes[0] = n
			return 1, nil
		}
		select {
		case <-d.closed:
			return 0, os.ErrClosed
		default:
		}
		if d.dial == nil {
			d.Close()
			return 0, err
		}
		if rerr := d.replace(c); rerr != nil {
			return 0, rerr
		}
	}
}

func (d *Device) readFrame(c net.Conn, buf []byte, offset int) (int, error) {
	var head [2]byte
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(head[:]))
	if n == 0 {
		return 0, errors.New("packets: empty frame")
	}
	if offset+n > len(buf) {
		return 0, fmt.Errorf("packets: a frame of %d bytes does not fit the buffer", n)
	}
	_, err := io.ReadFull(c, buf[offset:offset+n])
	return n, err
}

// Write sends each packet as one frame. The offset bytes before each packet
// are wireguard-go's scratch space and are not sent.
func (d *Device) Write(bufs [][]byte, offset int) (int, error) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	for i, b := range bufs {
		p := b[offset:]
		if len(p) == 0 {
			continue
		}
		if len(p) > MaxPacket {
			return i, ErrTooBig
		}
		d.wb = append(d.wb[:0], 0, 0)
		binary.BigEndian.PutUint16(d.wb, uint16(len(p)))
		d.wb = append(d.wb, p...)
		c := d.current()
		if _, err := c.Write(d.wb); err != nil {
			select {
			case <-d.closed:
				return i, os.ErrClosed
			default:
			}
			if d.dial == nil {
				return i, d.err(err)
			}
			c.Close() // the reader sees the end and replaces the stream
			return i, err
		}
	}
	return len(bufs), nil
}

// Close ends the device and the connection; a blocked Read returns.
func (d *Device) Close() error {
	var err error
	d.once.Do(func() {
		close(d.closed)
		err = d.current().Close()
		close(d.events)
	})
	return err
}

// Done is closed when the device ended, by Close or by the connection.
func (d *Device) Done() <-chan struct{} { return d.closed }

// err ends the device and names the cause: a read or write that fails
// because this side closed is os.ErrClosed whatever the connection called it.
func (d *Device) err(err error) error {
	select {
	case <-d.closed:
		return os.ErrClosed
	default:
	}
	d.Close()
	return err
}
