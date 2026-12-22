// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

// IngressVPN carries the IP packets of a VPN user between the entrance node
// G (the node whose sfvd holds the user's WireGuard peer) and the anchor M
// (the node that puts them on the network plane). It is a DATAGRAM purpose,
// never a stream: the user's WireGuard already retransmits, and a stream
// under it would stack a second reliable transport on a lossy one.
//
// A datagram is "MDG1" | schema u16 = 1 | purpose u8 = 46 | kind u8 | app 32 |
// IP packet. app is the 32-byte identity of the virtual app (a hash both ends
// derive; the datagram does not say what it means). The sender is the peer of
// the session the datagram arrived on, never anything the datagram says, and
// whether that peer may send for that app is the receiver's judgment (the
// handler), not the transport's.
const IngressVPN Purpose = 46

// IngressVPN datagram kinds.
const (
	// IngressVPNUp goes from the entrance to the anchor: a packet the user sent.
	IngressVPNUp uint8 = 1
	// IngressVPNDown goes from the anchor to the entrance: a packet for the user.
	IngressVPNDown uint8 = 2
)

const ingressVPNHeadSize = 8 + 32

// MaxIngressVPNPacket bounds one IP packet in a datagram.
const MaxIngressVPNPacket = 65535

var (
	// ErrIngressVPNNoSession: no live direct session with the peer.
	ErrIngressVPNNoSession = errors.New("sfcp ingress-vpn: no live direct session with the peer")
	// ErrIngressVPNOff: this node serves no ingress-vpn handler.
	ErrIngressVPNOff  = errors.New("sfcp ingress-vpn: not served on this node")
	errIngressVPNHead = errors.New("sfcp: not an ingress-vpn datagram")
)

// IngressVPNTooBigError says the packet does not fit the datagram the path
// to the peer carries now. Limit is the largest IP packet that does; the
// caller answers the sender with ICMP "too big" carrying it.
type IngressVPNTooBigError struct{ Limit int }

func (e *IngressVPNTooBigError) Error() string {
	return fmt.Sprintf("sfcp ingress-vpn: the packet exceeds the %d bytes the path carries", e.Limit)
}

// IngressVPNHandler takes one datagram that arrived from peer. packet is only
// valid during the call. It must not block.
type IngressVPNHandler func(from Identity, kind uint8, app [32]byte, packet []byte)

// IngressVPNDrops counts what this node dropped, by reason. No packet bytes
// or identities are kept.
type IngressVPNDrops struct{ Head, Admission, Off, Handler uint64 }

type ingressVPNState struct {
	mu                            sync.Mutex
	handler                       IngressVPNHandler
	gen                           uint64
	head, admission, off, handled atomic.Uint64
}

// OnIngressVPN serves IngressVPN datagrams. One handler per transport: a
// second registration while one is held is refused. The returned release gives
// the slot back (only if the caller still holds it), so a runtime started again
// on the same transport can register its own.
func (t *Transport) OnIngressVPN(h IngressVPNHandler) (release func(), err error) {
	if h == nil {
		return nil, ErrAdmission
	}
	t.ingressVPN.mu.Lock()
	defer t.ingressVPN.mu.Unlock()
	if t.ingressVPN.handler != nil {
		return nil, ErrAdmission
	}
	t.ingressVPN.handler = h
	t.ingressVPN.gen++
	gen := t.ingressVPN.gen
	return func() {
		t.ingressVPN.mu.Lock()
		defer t.ingressVPN.mu.Unlock()
		if t.ingressVPN.gen == gen {
			t.ingressVPN.handler = nil
		}
	}, nil
}

// IngressVPNDropCounts is for diagnostics.
func (t *Transport) IngressVPNDropCounts() IngressVPNDrops {
	s := &t.ingressVPN
	return IngressVPNDrops{s.head.Load(), s.admission.Load(), s.off.Load(), s.handled.Load()}
}

func encodeIngressVPN(kind uint8, app [32]byte, packet []byte) []byte {
	b := make([]byte, 0, ingressVPNHeadSize+len(packet))
	b = append(b, "MDG1"...)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = append(b, byte(IngressVPN), kind)
	b = append(b, app[:]...)
	return append(b, packet...)
}

func decodeIngressVPN(b []byte) (kind uint8, app [32]byte, packet []byte, err error) {
	if len(b) < ingressVPNHeadSize || !bytes.Equal(b[:4], []byte("MDG1")) || binary.LittleEndian.Uint16(b[4:6]) != 1 ||
		Purpose(b[6]) != IngressVPN || b[7] != IngressVPNUp && b[7] != IngressVPNDown {
		return 0, app, nil, errIngressVPNHead
	}
	copy(app[:], b[8:40])
	return b[7], app, b[40:], nil
}

// SendIngressVPN sends one IP packet to the direct session of peer. It never
// splits or retries: a packet that does not fit returns IngressVPNTooBigError
// and is not sent.
func (t *Transport) SendIngressVPN(to Identity, kind uint8, app [32]byte, packet []byte) error {
	if len(packet) == 0 || len(packet) > MaxIngressVPNPacket || kind != IngressVPNUp && kind != IngressVPNDown {
		return ErrFrame
	}
	s := t.directSession(to)
	if s == nil {
		return ErrIngressVPNNoSession
	}
	if !s.Supports(IngressVPN, kind) {
		return ErrUnsupported
	}
	b, err := s.PacketBudget()
	if err != nil {
		return ErrIngressVPNNoSession
	}
	if limit := b.FrameBytes - ingressVPNHeadSize; len(packet) > limit {
		return &IngressVPNTooBigError{Limit: max(limit, 0)}
	}
	return s.conn.SendDatagram(encodeIngressVPN(kind, app, packet))
}

// CanSendIngressVPN says whether a datagram of kind can go to the peer now:
// there is a direct session to it that supports the purpose. A peer that is
// reached only through a relay has none, and no IngressVPN datagram goes
// that way.
func (t *Transport) CanSendIngressVPN(to Identity, kind uint8) bool {
	s := t.directSession(to)
	return s != nil && s.Supports(IngressVPN, kind)
}

// ingressVPNDatagram handles an IngressVPN datagram that arrived on s.
func (t *Transport) ingressVPNDatagram(s *Session, b []byte) {
	st := &t.ingressVPN
	st.mu.Lock()
	h := st.handler
	st.mu.Unlock()
	if h == nil {
		st.off.Add(1)
		return
	}
	kind, app, packet, err := decodeIngressVPN(b)
	if err != nil {
		st.head.Add(1)
		return
	}
	if s.via != "" || s.Admit(Frame{Purpose: IngressVPN, Kind: kind}, IngressVPN, true) != nil {
		st.admission.Add(1)
		return
	}
	st.handled.Add(1)
	h(s.peer.Key, kind, app, packet)
}
