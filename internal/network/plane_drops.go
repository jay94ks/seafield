// SPDX-License-Identifier: Apache-2.0

package network

import (
	"encoding/hex"
	"net/netip"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A plane drops a packet it cannot carry without a word: the sender's own
// retransmission is the only recovery. To find out why an address stopped
// answering (x8app surge 2026-12-08), each plane logs one dropped packet,
// with the reason, at most once per dropLogEvery. Only addresses and short
// owner/endpoint prefixes are logged, never keys or payload.
const dropLogEvery = 10 * time.Second

// Addresses is every endpoint address the policy admits, sorted.
func (p PacketPolicy) Addresses() []netip.Addr {
	out := make([]netip.Addr, 0, len(p.byAddress))
	for a := range p.byAddress {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b netip.Addr) int { return a.Compare(b) })
	return out
}

// EndpointAt is the endpoint the policy holds for address.
func (p PacketPolicy) EndpointAt(a netip.Addr) (Endpoint, bool) {
	e, ok := p.byAddress[a]
	return e, ok
}

func (p *PacketPlane) dropLogDue() bool {
	now := time.Now().UnixNano()
	last := p.dropLogged.Load()
	return now-last >= int64(dropLogEvery) && p.dropLogged.CompareAndSwap(last, now)
}

func short(b []byte) string { return hex.EncodeToString(b[:min(4, len(b))]) }

// noteOutboundDrop names why read() dropped a packet from the local TUN.
func (p *PacketPlane) noteOutboundDrop(plan *PacketPlan, packet []byte, reason string) {
	if !p.dropLogDue() {
		return
	}
	src, dst, _ := PacketAddresses(packet)
	detail := reason
	if reason == "no endpoint" {
		detail = p.endpointReason(plan, src, dst)
	}
	logsub.Infof(logsub.Network, "TUN packet plane %s: dropped an outgoing packet %s → %s: %s", short(p.network[:]), src, dst, detail)
}

// noteInboundDrop names why receive() refused a frame from a peer.
func (p *PacketPlane) noteInboundDrop(s *sfcp.Session, f sfcp.Frame) {
	if !p.dropLogDue() {
		return
	}
	reason := "malformed frame"
	src, dst := netip.Addr{}, netip.Addr{}
	plan := p.plan.Load()
	switch {
	case p.ctx.Err() != nil:
		reason = "plane stopped"
	case s == nil || plan == nil || len(f.Fields) < 4 || len(f.Fields[2].Value) != 16:
	default:
		src, dst, _ = PacketAddresses(f.Fields[3].Value)
		reason = p.inboundReason(plan, s, f, src, dst)
	}
	logsub.Infof(logsub.Network, "TUN packet plane %s: refused an incoming packet %s → %s: %s", short(p.network[:]), src, dst, reason)
}

func (p *PacketPlane) endpointReason(plan *PacketPlan, src, dst netip.Addr) string {
	a, source := plan.Policy.byAddress[src]
	b, target := plan.Policy.byAddress[dst]
	switch {
	case !source:
		return "source address is no endpoint of this network"
	case !target:
		return "destination address is no endpoint of this network"
	case a.Owner != p.local:
		return "source endpoint belongs to " + short(a.Owner[:]) + ", not this server"
	case b.Owner == p.local:
		return "destination endpoint is on this server"
	}
	return "networks do not meet"
}

func (p *PacketPlane) inboundReason(plan *PacketPlan, s *sfcp.Session, f sfcp.Frame, src, dst netip.Addr) string {
	a, source := plan.Policy.byAddress[src]
	if !source {
		return "source address is no endpoint of this network"
	}
	peer, known := plan.Peers[a.Owner]
	if !known {
		return "no peer for source owner " + short(a.Owner[:])
	}
	if s.Via() != "" && !src.Unmap().Is4() {
		return "relay paths carry IPv4 only"
	}
	if !p.carries(peer, s, a.Network) {
		return "the peer's path is not current"
	}
	b, target := plan.Policy.byAddress[dst]
	switch {
	case !target:
		return "destination address is no endpoint of this network"
	case b.Owner != p.local:
		return "destination endpoint belongs to " + short(b.Owner[:]) + ", not this server"
	case b.ID != [16]byte(f.Fields[2].Value):
		return "frame names endpoint " + short(f.Fields[2].Value) + ", policy has " + short(b.ID[:])
	}
	return "admission refused (wire key, network, MTU or gate)"
}
