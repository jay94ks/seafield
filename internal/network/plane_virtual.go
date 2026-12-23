// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"sync"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// VirtualPlan is a plan entry for one virtual owner (see VirtualOwner for the key).
//
// The users of a VPN app have addresses whose committed owner is the app's
// virtual owner, not a node: the node that carries them is the anchor, which
// is live and moves. The plan says, at this moment, which nodes are the app's
// committed candidates, which of them this node believes is current, and
// whether this node is one itself. Replacing the plan is the whole of an anchor
// move; nothing is written to Raft.
type VirtualPlan struct {
	// Candidates are the app's committed anchor candidates other than this
	// node, by node key, with this node's session and path to each. A packet
	// from a virtual owner's user is taken only from a session that is one of
	// them, whichever one this node thinks is current.
	Candidates map[[32]byte]PacketPeer
	// Current is the candidate this node picks when it has no better
	// information (zero: none). It may be this node.
	Current [32]byte
	// Serve says this node is a committed candidate: it injects the users'
	// packets and delivers packets for them, whether or not it believes it is
	// the current one (another node may pick it).
	Serve bool
	// Deliver takes a packet for a user (the anchor's return path). The slice
	// belongs to the plane: copy what is kept. Only called when Serve. It
	// may return a packet for the plane to send (an ICMP reply for the
	// packet's sender): the plane sends it only after it has let go of its
	// locks, as the user's own packet, so Deliver never re-enters the plane.
	Deliver func(packet []byte) (reply []byte)
	// Knows says whether this node, as an anchor, holds the entrance of the
	// user that has addr right now (Serve only; nil: no one). A packet from one
	// user to another that arrives here and whose destination is known goes
	// to that entrance on the spot, whichever candidate this node thinks is
	// current: the delivery is local to this node and ends at the entrance, so
	// it cannot loop, and a packet arrives at one anchor, so it is delivered
	// once. Without it the packet follows the one outbound rule below.
	Knows func(addr netip.Addr) bool
}

// maxUsers bounds the live map of the candidate a user's address last came
// through.
const maxUsers = 1 << 16

// virtualMemory is live and local: which candidate a user address last came
// through, learned only from a packet that passed every check.
type virtualMemory struct {
	mu  sync.Mutex
	via map[netip.Addr][32]byte
}

func (m *virtualMemory) remember(addr netip.Addr, via [32]byte) {
	m.mu.Lock()
	if m.via == nil {
		m.via = map[netip.Addr][32]byte{}
	}
	if _, ok := m.via[addr]; ok || len(m.via) < maxUsers {
		m.via[addr] = via
	}
	m.mu.Unlock()
}

func (m *virtualMemory) get(addr netip.Addr) ([32]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.via[addr]
	return v, ok
}

// prune drops what the plan no longer supports: an address that is not an
// endpoint of a virtual owner (its reservation went, or moved to another app),
// or whose candidate is no longer one.
func (m *virtualMemory) prune(local [32]byte, plan *PacketPlan) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for addr, via := range m.via {
		e, ok := plan.Policy.byAddress[addr]
		v, virtual := plan.Virtual[e.Owner]
		if ok && virtual && (via == local && v.Serve || hasCandidate(v, via)) {
			continue
		}
		delete(m.via, addr)
	}
}

func hasCandidate(v VirtualPlan, key [32]byte) bool {
	_, ok := v.Candidates[key]
	return ok
}

// serves reports whether this node serves owner as a virtual owner.
func (plan *PacketPlan) serves(owner [32]byte) bool {
	v, ok := plan.Virtual[owner]
	return ok && v.Serve && v.Deliver != nil
}

// virtualRoute picks where a packet for a user of owner goes: the candidate
// the address last came through, else the current one. A candidate that is
// this node delivers here (only when it serves); another needs a current
// path. With neither usable the packet is dropped, and why says so. A packet
// that arrived from another node is never sent on: the caller only routes
// packets read from this node's own TUN, so there is no loop.
func (p *PacketPlane) virtualRoute(plan *PacketPlan, owner [32]byte, dst netip.Addr, target [16]byte) (peer PacketPeer, deliver func([]byte) []byte, why string) {
	v := plan.Virtual[owner]
	tries := make([][32]byte, 0, 2)
	if via, ok := p.users.get(dst); ok {
		tries = append(tries, via)
	}
	if v.Current != ([32]byte{}) {
		tries = append(tries, v.Current)
	}
	if len(tries) == 0 {
		return PacketPeer{}, nil, RefusedNoAnchorKnow
	}
	for _, via := range tries {
		if via == p.local {
			if plan.serves(owner) {
				return PacketPeer{}, v.Deliver, ""
			}
			continue
		}
		if cand, ok := v.Candidates[via]; ok && p.carries(cand, nil, target) {
			return cand, nil, ""
		}
	}
	return PacketPeer{}, nil, RefusedNoCurrent
}

// InjectUser puts a packet a user of a virtual owner sent in at this node on
// the plane, as that user's endpoint: toward the destination's node, or into
// the TUN when the destination is on this node. The node must be a committed
// candidate (Serve). Everything else the plane decides stays the plane's: the
// policy, the gate and the destination's session path.
func (p *PacketPlane) InjectUser(src netip.Addr, packet []byte) error {
	reply, err := p.injectUser(src, packet)
	// after the locks are let go: Deliver never runs under them again
	p.sendReply(reply)
	return err
}

func (p *PacketPlane) injectUser(src netip.Addr, packet []byte) (reply []byte, err error) {
	plan := p.plan.Load()
	if plan == nil || p.ctx.Err() != nil {
		return nil, &Refused{RefusedNoPlan}
	}
	a, known := plan.Policy.byAddress[src]
	if !known || !plan.serves(a.Owner) {
		return nil, &Refused{RefusedNotServed}
	}
	got, _, err := PacketAddresses(packet)
	if err != nil {
		return nil, &Refused{RefusedBadPacket}
	}
	if got != src {
		return nil, &Refused{RefusedSourceMoved}
	}
	target, err := plan.Policy.UserOutbound(a.Owner, p.network, p.spec.MTU, packet)
	if err != nil {
		return nil, plan.Policy.userRefusal(a.Owner, p.network, p.spec.MTU, packet)
	}
	p.flowIO.RLock()
	defer p.flowIO.RUnlock()
	if !p.permitted(plan, p.local, true, packet) {
		return nil, &Refused{RefusedGate}
	}
	if target.Owner == p.local {
		if _, err = p.io.Write(packet); err != nil {
			return nil, err
		}
		p.users.remember(src, p.local)
		return nil, nil
	}
	var peer PacketPeer
	if v, isVirtual := plan.Virtual[target.Owner]; isVirtual && plan.serves(target.Owner) && v.Knows != nil && v.Knows(packetDst(packet)) {
		p.users.remember(src, p.local)
		return v.Deliver(packet), nil
	}
	if _, isVirtual := plan.Virtual[target.Owner]; isVirtual {
		// a user to a user: routed by the one outbound rule, delivered or
		// dropped where it arrives, never sent on
		var deliver func([]byte) []byte
		var why string
		if peer, deliver, why = p.virtualRoute(plan, target.Owner, packetDst(packet), target.Network); why != "" {
			return nil, &Refused{why}
		} else if deliver != nil {
			p.users.remember(src, p.local)
			return deliver(packet), nil
		}
	} else {
		var ok bool
		if peer, ok = plan.Peers[target.Owner]; !ok || !p.carries(peer, nil, target.Network) {
			return nil, &Refused{RefusedNoPath}
		}
	}
	if err = p.sendFrame(plan, peer, target, target.ID, packet); err != nil {
		return nil, err
	}
	p.users.remember(src, p.local)
	return nil, nil
}

// sendReply puts a packet Deliver returned back on the plane, as the user the
// packet is from (an ICMP reply for a container's packet that did not fit).
// It is called without the plane's locks and drops what it cannot send.
func (p *PacketPlane) sendReply(reply []byte) {
	if len(reply) == 0 {
		return
	}
	if src, _, err := PacketAddresses(reply); err == nil {
		_ = p.InjectUser(src, reply)
	}
}

func (p *PacketPlane) sendFrame(plan *PacketPlan, peer PacketPeer, target Endpoint, identity [16]byte, packet []byte) error {
	kind := uint8(1)
	if p.spec.RoutePolicy != nil {
		kind = 2
	}
	wire := plan.WireKey
	if wire == ([32]byte{}) {
		wire = p.local
	}
	tag := plan.Policy.FrameNetwork(p.network, target)
	frame := sfcp.Frame{Purpose: sfcp.Packet, Kind: kind, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: wire[:]}, {Tag: 2, Required: true, Value: tag[:]}, {Tag: 3, Required: true, Value: identity[:]}, {Tag: 4, Required: true, Value: packet}}}
	// Drop on failure; never retry packets or fall back to a reliable stream.
	return peer.Session.SendPacket(p.ctx, frame)
}

// packetDst is the destination of a packet that PacketAddresses already
// accepted.
func packetDst(packet []byte) netip.Addr {
	_, dst, _ := PacketAddresses(packet)
	return dst
}
