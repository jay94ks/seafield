// SPDX-License-Identifier: Apache-2.0

package netpolicy

import (
	"net/netip"
	"slices"
)

// Class is what an address range may be used for.
type Class uint8

const (
	// Public may be used at every level.
	Public Class = iota + 1
	// Private (RFC 1918, CGNAT, ULA) may be used only at the cluster
	// level: a tenant could reach other tenants or the LAN with it
	// (Jay 2026-11-28 23:03 KST).
	Private
	// Reserved is never used: the cluster's own system range, loopback,
	// unspecified, link-local, multicast and other special-purpose ranges.
	Reserved
)

func (c Class) String() string {
	switch c {
	case Public:
		return "public"
	case Private:
		return "private"
	case Reserved:
		return "reserved"
	}
	return "unknown"
}

// SystemRange is the cluster's fixed system range (sfc-system and server
// IPs, 10.254.0.0/16).
var SystemRange = netip.MustParsePrefix("10.254.0.0/16")

func prefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, v := range s {
		out[i] = netip.MustParsePrefix(v)
	}
	return out
}

// ReservedRanges are never allowed. The documentation ranges are here too,
// so the examples in the design docs (203.0.113.10) are refused for real.
var ReservedRanges = append([]netip.Prefix{SystemRange}, prefixes(
	"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "192.0.0.0/24", "192.0.2.0/24",
	"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
	"::/128", "::1/128", "::ffff:0:0/96", "100::/64", "2001:db8::/32", "fe80::/10", "ff00::/8",
)...)

// PrivateRanges are allowed only at the cluster level.
var PrivateRanges = prefixes("10.0.0.0/8", "100.64.0.0/10", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7")

// Classify is the class of one address. Reserved wins over Private, so the
// system range inside 10/8 is Reserved.
func Classify(a netip.Addr) Class {
	a = a.Unmap()
	for _, p := range ReservedRanges {
		if p.Contains(a) {
			return Reserved
		}
	}
	for _, p := range PrivateRanges {
		if p.Contains(a) {
			return Private
		}
	}
	return Public
}

// ClassifyPrefix is the class of a range: the class of the reserved or
// private range that holds all of it, else Public. A wider range that only
// overlaps private space (0.0.0.0/0 at the tenant level) is Public; the
// enforcing side still never opens private or reserved destinations for a
// level that may not use them.
func ClassifyPrefix(p netip.Prefix) Class {
	p = p.Masked()
	for _, r := range ReservedRanges {
		if covers(r, p) {
			return Reserved
		}
	}
	for _, r := range PrivateRanges {
		if covers(r, p) {
			return Private
		}
	}
	return Public
}

// covers reports whether outer holds all of inner.
func covers(outer, inner netip.Prefix) bool {
	return outer.Addr().BitLen() == inner.Addr().BitLen() && outer.Bits() <= inner.Bits() && outer.Contains(inner.Addr())
}

// NonPublicIPv4 is every IPv4 range that is not Public, without ranges
// another one already holds, in address order: the destinations an egress
// exception never reaches (network.EgressNonPublic).
func NonPublicIPv4() []netip.Prefix {
	var all []netip.Prefix
	for _, p := range append(slices.Clone(ReservedRanges), PrivateRanges...) {
		if p.Addr().Is4() {
			all = append(all, p)
		}
	}
	var out []netip.Prefix
	for _, p := range all {
		held := false
		for _, q := range all {
			if q != p && covers(q, p) {
				held = true
				break
			}
		}
		if !held {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return out
}
