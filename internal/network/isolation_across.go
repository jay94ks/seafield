// SPDX-License-Identifier: Apache-2.0

package network

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

// IsolationAcross is one open virtual bridge as one of this server's managed
// Bridges sees it (virtual-bridge.md 6 nft): the other network's pools,
// reached through Tunnel: this network's TUN, or on a server in both
// networks its TUN or its own Bridge in the other one. Start lets this side
// open a connection, Accept the other side; a reply to an open one always
// passes (conntrack's reply direction). Protocol and Ports narrow only the side
// that starts: a connection's every original-direction packet has the same
// protocol and destination port.
type IsolationAcross struct {
	Bridge, Tunnel string
	Prefixes       []netip.Prefix
	Start, Accept  bool             `json:",omitempty"`
	Protocol       uint8            `json:",omitempty"`
	Ports          []RoutePortRange `json:",omitempty"`
}

func normalizeIsolationAcross(s IsolationSpec) ([]IsolationAcross, error) {
	if len(s.Across) > 4096 {
		return nil, ErrPolicy
	}
	out := slices.Clone(s.Across)
	for i := range out {
		a := &out[i]
		a.Prefixes = slices.Clone(a.Prefixes)
		a.Ports = slices.Clone(a.Ports)
		slices.SortFunc(a.Prefixes, func(x, y netip.Prefix) int { return strings.Compare(x.String(), y.String()) })
		a.Prefixes = slices.Compact(a.Prefixes)
		bridge := slices.ContainsFunc(s.Bridges, func(b IsolationBridge) bool { return b.Device == a.Bridge && b.Managed })
		// Through this network's TUN, or, on a server in both networks,
		// its TUN or its own Bridge in the other one.
		tunnel := slices.ContainsFunc(s.Tunnels, func(t IsolationTunnel) bool { return t.Device == a.Tunnel }) ||
			a.Tunnel != a.Bridge && slices.ContainsFunc(s.Bridges, func(b IsolationBridge) bool { return b.Device == a.Tunnel && b.Managed })
		if !bridge || !tunnel || len(a.Prefixes) == 0 || len(a.Prefixes) > 64 || len(a.Ports) > 32 ||
			a.Protocol != 0 && a.Protocol != unix.IPPROTO_TCP && a.Protocol != unix.IPPROTO_UDP || len(a.Ports) != 0 && a.Protocol == 0 {
			return nil, fmt.Errorf("%w: across exception on Bridge %s through %s is not this server's", ErrPolicy, a.Bridge, a.Tunnel)
		}
		for _, p := range a.Prefixes {
			known := slices.ContainsFunc(s.Prefixes, func(t TenantPrefix) bool { return t.Prefix.Bits() <= p.Bits() && t.Prefix.Contains(p.Addr()) })
			if !p.IsValid() || p != p.Masked() || p.Bits() == 0 || !packetAddress(p.Addr()) || !known {
				return nil, fmt.Errorf("%w: across exception on Bridge %s: %s is no network's pool", ErrPolicy, a.Bridge, p)
			}
		}
		for _, r := range a.Ports {
			if r.First == 0 || r.First > r.Last {
				return nil, ErrPolicy
			}
		}
	}
	slices.SortFunc(out, func(x, y IsolationAcross) int {
		a, _ := json.Marshal(x)
		b, _ := json.Marshal(y)
		return strings.Compare(string(a), string(b))
	})
	return slices.CompactFunc(out, func(x, y IsolationAcross) bool {
		a, _ := json.Marshal(x)
		b, _ := json.Marshal(y)
		return string(a) == string(b)
	}), nil
}

// isolationAcrossRules go into one Bridge's out_ (outgoing: leaving the
// Bridge for the TUN) or in_ chain, before the other tenants' prefixes are
// dropped. A packet this side may start (or the other side, coming in)
// returns; so does any packet of an established connection travelling in
// its reply direction; everything else falls through to the drops.
func isolationAcrossRules(a IsolationAcross, outgoing bool, iface isolationInterfaceMatch, address isolationAddressMatch) [][]expr.Any {
	key, allowed := expr.MetaKeyIIFNAME, a.Accept
	if outgoing {
		key, allowed = expr.MetaKeyOIFNAME, a.Start
	}
	var rules [][]expr.Any
	for _, prefix := range a.Prefixes {
		base := append(iface(key, a.Tunnel), address(prefix, outgoing)...)
		if allowed {
			for _, l4 := range acrossL4(a) {
				rule := append(slices.Clone(base), l4...)
				rules = append(rules, append(rule, &expr.Verdict{Kind: expr.VerdictReturn}))
			}
		}
		rules = append(rules, append(slices.Clone(base), isolationReply()...))
	}
	return rules
}

// acrossL4 is one match per port range, or one for the protocol, or one
// empty match for every protocol.
func acrossL4(a IsolationAcross) [][]expr.Any {
	if a.Protocol == 0 {
		return [][]expr.Any{nil}
	}
	proto := []expr.Any{&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{a.Protocol}}}
	if len(a.Ports) == 0 {
		return [][]expr.Any{proto}
	}
	var out [][]expr.Any
	for _, r := range a.Ports {
		first, last := make([]byte, 2), make([]byte, 2)
		binary.BigEndian.PutUint16(first, r.First)
		binary.BigEndian.PutUint16(last, r.Last)
		match := append(slices.Clone(proto), &expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2})
		if r.First == r.Last {
			match = append(match, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: first})
		} else {
			match = append(match, &expr.Range{Op: expr.CmpOpEq, Register: 1, FromData: first, ToData: last})
		}
		out = append(out, match)
	}
	return out
}
