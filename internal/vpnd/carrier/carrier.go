// SPDX-License-Identifier: Apache-2.0

// Package carrier is sfcd's side of the packet stream of a udp seat
// (vpnd.OpPackets): it reads the user's IP packets sfvd decrypted, splits them
// by destination, and writes back what the anchor sent for them.
//
//	destination in a network the app references -> the anchor, over IngressVPN
//	anything else                                -> the egress (the internet)
//
// The egress is a separate piece (next-version/network-vpn.md PR 7): until one
// is set, such packets are dropped with one logged reason, never sent into a
// network by mistake.
package carrier

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vpnd/packets"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

// Reasons logged for drops. No packet bytes, addresses of users or keys.
const (
	ReasonNoSeat   = "no udp seat of a virtual app is served on that port"
	ReasonNoAnchor = "the virtual app has no live anchor: its packets are dropped"
	ReasonNoEgress = "the destination is outside the app's networks and this node has no egress: dropped"
	ReasonBadFrame = "a frame of the sfvd stream is not an IP packet"
)

// Seats names the virtual app of the seat on a port.
type Seats interface {
	App(port uint16) (app [32]byte, ok bool)
}

// Paths answers where a user's packet goes now. Both are the node's own view:
// the anchor is live (it may differ between nodes), the networks are
// committed.
type Paths interface {
	// Anchor is the node that injects app's traffic now.
	Anchor(app [32]byte) (sfcp.Identity, bool)
	// Referenced says whether dst is an address of a network app references.
	Referenced(app [32]byte, dst netip.Addr) bool
	// Owns says whether dst is a reserved address of a user of app. Users of
	// one network may talk to each other like containers do, so such a packet
	// goes to the anchor (which injects it into the plane), never to the egress.
	Owns(app [32]byte, dst netip.Addr) bool
}

// Egress carries a packet that leaves the networks (PR 7). It may be nil.
type Egress interface {
	Out(app [32]byte, packet []byte)
}

// Forwarder is the entrance side of vpnforward.
type Forwarder interface {
	Forward(anchor sfcp.Identity, app [32]byte, packet []byte) (reply []byte, sent bool)
}

// MaxStreams bounds the streams of one node (a seat is one stream).
const MaxStreams = 64

// maxRemembered bounds the addresses remembered per carrier.
const maxRemembered = 1 << 16

// queueDepth bounds the packets waiting for one stream's writer.
const queueDepth = 64

// writeWait bounds one write to sfvd. A write that times out may leave half a
// frame on the stream, so the stream ends (sfvd reopens it): it never goes on
// with a frame in the middle of another.
var writeWait = 2 * time.Second

// stream is one sfvd stream with its own writer: callers on the datagram path
// only enqueue (a copy), so a stuck sfvd never holds up the others.
type stream struct {
	conn net.Conn
	q    chan []byte
	port uint16
	wait time.Duration
}

func newStream(conn net.Conn, port uint16) *stream {
	return &stream{conn: conn, q: make(chan []byte, queueDepth), port: port, wait: writeWait}
}

func (s *stream) queueKey() string { return fmt.Sprintf("vpnd/packets/queue/%d", s.port) }

// enqueue hands a packet to the writer. It never blocks; false means the
// queue is full and the packet is dropped like on a congested link.
func (s *stream) enqueue(p []byte) bool {
	select {
	case s.q <- append([]byte(nil), p...):
		return true
	default:
		return false
	}
}

// run writes the queue until ctx ends or a write fails; a failed write closes
// the connection, which ends Carry's read loop.
func (s *stream) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-s.q:
			s.conn.SetWriteDeadline(time.Now().Add(s.wait))
			if err := packets.WriteFrame(s.conn, p); err != nil {
				s.conn.Close()
				return
			}
		}
	}
}

// ReasonQueueFull is logged (once per change) when a stream's queue is full.
const ReasonQueueFull = "the sfvd stream is too slow: packets for it are dropped"

// ReasonBadSource is logged for a packet whose source is not a reserved
// address of a user of the app.
const ReasonBadSource = "a packet came from an address no user of the app holds: dropped"

func (c *Carrier) send(st *stream, p []byte) {
	if !st.enqueue(p) {
		logsub.Changed(logsub.Network, st.queueKey(), "%s", ReasonQueueFull)
		return
	}
	logsub.ClearChanged(logsub.Network, st.queueKey())
}

type through struct {
	app  [32]byte
	addr netip.Addr
}

// Carrier carries the streams of the seats of this node.
type Carrier struct {
	Seats  Seats
	Paths  Paths
	Fwd    Forwarder
	Egress Egress // nil: no egress yet

	keys    vpnforward.AppKeys
	mu      sync.Mutex
	streams map[*stream][32]byte // stream -> app
	via     map[through]*stream  // the stream a user address last spoke on
}

// Carry implements the packets op of the contract (answer.Carrier). It
// returns when the stream ends or ctx does; it closes conn when it returns
// (a write that failed ends the stream the same way).
func (c *Carrier) Carry(ctx context.Context, port uint16, conn net.Conn) error {
	app, ok := c.Seats.App(port)
	if !ok {
		logsub.Changed(logsub.Network, "vpnd/packets/seat", "%s", ReasonNoSeat)
		return errors.New(ReasonNoSeat)
	}
	logsub.ClearChanged(logsub.Network, "vpnd/packets/seat")
	st := newStream(conn, port)
	if err := c.add(st, app); err != nil {
		return err
	}
	defer c.remove(st)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-ctx.Done(); conn.Close() }()
	go st.run(ctx)
	buf := make([]byte, packets.MaxPacket)
	for {
		p, err := packets.ReadFrame(conn, buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return nil // the end of a stream is not a failure of sfcd
		}
		c.up(st, app, p)
	}
}

func (c *Carrier) add(st *stream, app [32]byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streams == nil {
		c.streams, c.via = map[*stream][32]byte{}, map[through]*stream{}
	}
	if len(c.streams) >= MaxStreams {
		return fmt.Errorf("too many packet streams (%d)", MaxStreams)
	}
	c.streams[st] = app
	return nil
}

func (c *Carrier) remove(st *stream) {
	c.mu.Lock()
	app := c.streams[st]
	delete(c.streams, st)
	for k, v := range c.via {
		if v == st {
			delete(c.via, k)
		}
	}
	last := true
	for _, a := range c.streams {
		if a == app {
			last = false
		}
	}
	c.mu.Unlock()
	logsub.ClearChanged(logsub.Network, st.queueKey())
	if last {
		c.keys.Forget(app, "vpnd/packets/source", "vpnd/packets/egress", "vpnd/packets/anchor", "vpnd/packets/deliver")
	}
}

// up routes one packet the user sent.
func (c *Carrier) up(st *stream, app [32]byte, p []byte) {
	src, dst, ok := vpnforward.ParseIP(p)
	if !ok {
		logsub.Changed(logsub.Network, "vpnd/packets/frame", "%s", ReasonBadFrame)
		return
	}
	if !c.Paths.Owns(app, src) {
		logsub.Changed(logsub.Network, c.keys.Key("vpnd/packets/source", app), "%s", ReasonBadSource)
		return
	}
	c.remember(st, app, src)
	if !c.Paths.Referenced(app, dst) && !c.Paths.Owns(app, dst) {
		if c.Egress == nil {
			logsub.Changed(logsub.Network, c.keys.Key("vpnd/packets/egress", app), "%s", ReasonNoEgress)
			return
		}
		c.Egress.Out(app, p)
		return
	}
	anchor, ok := c.Paths.Anchor(app)
	if !ok {
		logsub.Changed(logsub.Network, c.keys.Key("vpnd/packets/anchor", app), "%s", ReasonNoAnchor)
		return
	}
	logsub.ClearChanged(logsub.Network, c.keys.Key("vpnd/packets/anchor", app))
	if reply, sent := c.Fwd.Forward(anchor, app, p); !sent && reply != nil {
		c.send(st, reply) // ICMP "too big" for the user, through the user's own stream
	}
}

func (c *Carrier) remember(st *stream, app [32]byte, src netip.Addr) {
	k := through{app, src}
	c.mu.Lock()
	if _, ok := c.via[k]; ok || len(c.via) < maxRemembered {
		c.via[k] = st
	}
	c.mu.Unlock()
}

// Deliver implements vpnforward.Sink: a packet that came back for a user goes
// to the stream that user last spoke on, or to the only stream of the app.
func (c *Carrier) Deliver(app [32]byte, p []byte) {
	_, dst, ok := vpnforward.ParseIP(p)
	if !ok {
		return
	}
	c.mu.Lock()
	st := c.via[through{app, dst}]
	if st == nil {
		n := 0
		for s, a := range c.streams {
			if a == app {
				st, n = s, n+1
			}
		}
		if n != 1 {
			st = nil
		}
	}
	c.mu.Unlock()
	if st == nil {
		logsub.Changed(logsub.Network, c.keys.Key("vpnd/packets/deliver", app), "%s", "a packet came back for a user with no open stream: dropped")
		return
	}
	logsub.ClearChanged(logsub.Network, c.keys.Key("vpnd/packets/deliver", app))
	c.send(st, p)
}
