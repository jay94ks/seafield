// SPDX-License-Identifier: Apache-2.0

package network

import (
	"crypto/sha256"
	"encoding/binary"
	"net/netip"
)

// Endpoint is compiled from committed objects, never learned from a packet.
type Endpoint struct {
	Owner       [32]byte
	Network, ID [16]byte
	Address     netip.Addr
}

func NetworkID(cluster [32]byte, name string) [16]byte {
	b := append([]byte("sfc-network-1\x00"), cluster[:]...)
	b = append(b, []byte(name)...)
	h := sha256.Sum256(b)
	return [16]byte(h[:16])
}
func EndpointID(cluster [32]byte, network, owner, key string, generation uint64, address netip.Addr) [16]byte {
	b := append([]byte("sfc-endpoint-1\x00"), cluster[:]...)
	for _, part := range []string{network, owner, key, address.String()} {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(part)))
		b = append(b, part...)
	}
	b = binary.LittleEndian.AppendUint64(b, generation)
	h := sha256.Sum256(b)
	return [16]byte(h[:16])
}

// PacketPolicy admits a packet between two endpoints of one network, or
// between the two networks of an open virtual bridge (virtual-bridge.md 6).
// A bridge only widens which networks may meet; direction, protocol and
// ports are the TUN's nft rules, since only conntrack knows a reply.
type PacketPolicy struct {
	byAddress map[netip.Addr]Endpoint
	bridged   map[[2][16]byte]bool
	members   map[[16]byte]map[[32]byte]bool
}

// BridgedNetworks is one open virtual bridge's two packet networks.
type BridgedNetworks [2][16]byte

func bridgePair(a, b [16]byte) [2][16]byte {
	if string(b[:]) < string(a[:]) {
		a, b = b, a
	}
	return [2][16]byte{a, b}
}

// reaches: the same network, or the two sides of an open bridge.
func (p PacketPolicy) reaches(a, b [16]byte) bool {
	return a == b || p.bridged[bridgePair(a, b)]
}

// crosses: a packet between a source in one network and a destination in
// another that network's plane may carry: one of the two is its own, and
// the other is its own or across an open bridge. A server in both bridged
// networks sends a packet of its own Bridge in one through its TUN in the
// other, and takes one for its Bridge there the same way.
func (p PacketPolicy) crosses(network, source, destination [16]byte) bool {
	return (source == network || destination == network) && p.reaches(network, source) && p.reaches(network, destination)
}

// member: owner has an endpoint in network.
func (p PacketPolicy) member(network [16]byte, owner [32]byte) bool {
	return p.members[network][owner]
}

// FrameNetwork names the plane a packet goes to on the receiving server: the
// destination's network, unless the receiver is a member of this one too
// (it then takes it on the same plane and its kernel hands it across).
func (p PacketPolicy) FrameNetwork(network [16]byte, target Endpoint) [16]byte {
	if target.Network != network && p.member(network, target.Owner) {
		return network
	}
	return target.Network
}

func NewPacketPolicy(endpoints []Endpoint, bridges ...BridgedNetworks) (PacketPolicy, error) {
	p := PacketPolicy{byAddress: make(map[netip.Addr]Endpoint, len(endpoints))}
	for _, b := range bridges {
		if b[0] == b[1] || b[0] == [16]byte{} || b[1] == [16]byte{} {
			return PacketPolicy{}, ErrPolicy
		}
		if p.bridged == nil {
			p.bridged = map[[2][16]byte]bool{}
		}
		p.bridged[bridgePair(b[0], b[1])] = true
	}
	ids := map[[16]byte]bool{}
	for _, e := range endpoints {
		if !packetAddress(e.Address) || e.Owner == [32]byte{} || e.Network == [16]byte{} || e.ID == [16]byte{} || ids[e.ID] {
			return PacketPolicy{}, ErrPolicy
		}
		if _, exists := p.byAddress[e.Address]; exists {
			return PacketPolicy{}, ErrPolicy
		}
		p.byAddress[e.Address], ids[e.ID] = e, true
		if p.members == nil {
			p.members = map[[16]byte]map[[32]byte]bool{}
		}
		if p.members[e.Network] == nil {
			p.members[e.Network] = map[[32]byte]bool{}
		}
		p.members[e.Network][e.Owner] = true
	}
	return p, nil
}
func packetAddress(a netip.Addr) bool {
	return a.IsValid() && !a.Is4In6() && a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && a != netip.MustParseAddr("255.255.255.255")
}

// PacketAddresses validates the complete IP envelope. Source routing cannot
// substitute an unapproved ultimate destination after endpoint admission.
func PacketAddresses(b []byte) (netip.Addr, netip.Addr, error) {
	invalid := func() (netip.Addr, netip.Addr, error) { return netip.Addr{}, netip.Addr{}, ErrPolicy }
	if len(b) < 20 {
		return invalid()
	}
	var src, dst netip.Addr
	switch b[0] >> 4 {
	case 4:
		h := int(b[0]&15) * 4
		if h < 20 || h > len(b) || int(binary.BigEndian.Uint16(b[2:4])) != len(b) {
			return invalid()
		}
		for i := 20; i < h; {
			kind := b[i]
			if kind == 0 {
				break
			}
			if kind == 1 {
				i++
				continue
			}
			if i+2 > h || b[i+1] < 2 || i+int(b[i+1]) > h || kind == 131 || kind == 137 {
				return invalid()
			}
			i += int(b[i+1])
		}
		src, dst = netip.AddrFrom4([4]byte(b[12:16])), netip.AddrFrom4([4]byte(b[16:20]))
	case 6:
		if len(b) < 40 || int(binary.BigEndian.Uint16(b[4:6]))+40 != len(b) {
			return invalid()
		}
		src, dst = netip.AddrFrom16([16]byte(b[8:24])), netip.AddrFrom16([16]byte(b[24:40]))
		next, offset := b[6], 40
		for {
			if next == 43 {
				return invalid()
			}
			if next != 0 && next != 60 && next != 44 && next != 51 {
				break
			}
			if offset+8 > len(b) {
				return invalid()
			}
			n := (int(b[offset+1]) + 1) * 8
			if next == 51 {
				n = (int(b[offset+1]) + 2) * 4
			}
			if next == 44 {
				n = 8
				// Non-initial fragments contain no parseable upper header.
				// A routing header is forbidden even as fragment Next Header.
				if b[offset] != 6 && b[offset] != 17 && b[offset] != 58 && b[offset] != 50 && b[offset] != 59 {
					return invalid()
				}
				if binary.BigEndian.Uint16(b[offset+2:offset+4])&0xfff8 != 0 {
					break
				}
			}
			if offset+n > len(b) {
				return invalid()
			}
			next, offset = b[offset], offset+n
		}
	default:
		return invalid()
	}
	if !packetAddress(src) || !packetAddress(dst) {
		return invalid()
	}
	return src, dst, nil
}

func (p PacketPolicy) Outbound(local [32]byte, network [16]byte, mtu int, packet []byte) (Endpoint, error) {
	return p.outbound(local, network, mtu, packet, false)
}

// LocalRoute is only for two tenant route owners on this exact node. Ordinary
// same-tenant PacketPolicy admission still rejects a local destination.
func (p PacketPolicy) LocalRoute(local [32]byte, network [16]byte, mtu int, packet []byte) (Endpoint, error) {
	return p.outbound(local, network, mtu, packet, true)
}

func (p PacketPolicy) outbound(local [32]byte, network [16]byte, mtu int, packet []byte, relay bool) (Endpoint, error) {
	src, dst, err := PacketAddresses(packet)
	a, source := p.byAddress[src]
	b, target := p.byAddress[dst]
	if err != nil || mtu < 1280 || len(packet) > mtu || !source || !target || a.Owner != local || (b.Owner == local) != relay || !p.crosses(network, a.Network, b.Network) {
		return Endpoint{}, ErrPolicy
	}
	return b, nil
}
func (p PacketPolicy) Inbound(local, sender [32]byte, network, endpoint [16]byte, mtu int, packet []byte) error {
	return p.inbound(local, sender, network, endpoint, mtu, packet, false)
}

func (p PacketPolicy) LocalInbound(local [32]byte, network, endpoint [16]byte, mtu int, packet []byte) error {
	return p.inbound(local, local, network, endpoint, mtu, packet, true)
}

func (p PacketPolicy) inbound(local, sender [32]byte, network, endpoint [16]byte, mtu int, packet []byte, relay bool) error {
	src, dst, err := PacketAddresses(packet)
	a, source := p.byAddress[src]
	b, target := p.byAddress[dst]
	if err != nil || mtu < 1280 || len(packet) > mtu || !source || !target || (sender == local) != relay || a.Owner != sender || b.Owner != local || !p.crosses(network, a.Network, b.Network) || b.ID != endpoint {
		return ErrPolicy
	}
	return nil
}

// UserOutbound judges a packet a virtual owner's user sent in at this node
// (the anchor side of a VPN): the source is an endpoint of virtual, the
// destination belongs to the same or a bridged network, container or another
// user (a user is one virtual container: users of one app, or of two apps in
// one network, reach each other as containers do). A destination on this very
// node is allowed: the packet is written to the TUN, where the kernel delivers
// it.
func (p PacketPolicy) UserOutbound(virtual [32]byte, network [16]byte, mtu int, packet []byte) (Endpoint, error) {
	src, dst, err := PacketAddresses(packet)
	a, source := p.byAddress[src]
	b, target := p.byAddress[dst]
	if err != nil || mtu < 1280 || len(packet) > mtu || !source || !target || a.Owner != virtual || !p.crosses(network, a.Network, b.Network) {
		return Endpoint{}, ErrPolicy
	}
	return b, nil
}

// InboundTo is Inbound for a node that also serves virtual owners: a packet
// for an endpoint of an owner serves reports true is taken here (and handed to
// that owner's delivery) as a packet for this node is. serves may be nil. A
// packet from a user to a user is taken the same way: it is delivered here, and
// never sent on.
func (p PacketPolicy) InboundTo(local, sender [32]byte, network, endpoint [16]byte, mtu int, packet []byte, serves func(owner [32]byte) bool) error {
	src, dst, err := PacketAddresses(packet)
	a, source := p.byAddress[src]
	b, target := p.byAddress[dst]
	if err != nil || mtu < 1280 || len(packet) > mtu || !source || !target || a.Owner != sender || sender == local || !p.crosses(network, a.Network, b.Network) || b.ID != endpoint {
		return ErrPolicy
	}
	if b.Owner == local {
		return nil
	}
	if serves != nil && serves(b.Owner) {
		return nil
	}
	return ErrPolicy
}
