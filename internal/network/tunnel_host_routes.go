// SPDX-License-Identifier: Apache-2.0

package network

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// Every TUN of a server carries the same server address, so the main-table
// /32 of a remote server belongs to the sfc-system TUN alone. A tenant TUN
// still has to carry replies from its containers to a remote server's host
// Ingress (whose connections come from that server's address). Those routes
// go in the tenant TUN's own host table, and one rule per local pool sends
// only packets from that pool there. A packet from anywhere else, the host
// included, never sees the table and keeps using the main table.

const hostRulePriority = 10100

func validHostRoutes(s TunnelSpec) bool {
	if len(s.HostRoutes) == 0 {
		return len(s.HostSources) == 0
	}
	if s.RoutePolicy != nil || len(s.HostRoutes) > 64 || len(s.HostSources) == 0 || len(s.HostSources) > 8 {
		return false
	}
	for _, list := range [][]netip.Prefix{s.HostRoutes, s.HostSources} {
		previous := ""
		for _, p := range list {
			if !p.IsValid() || !packetAddress(p.Addr()) || p != p.Masked() || p.Bits() == 0 || p.String() <= previous {
				return false
			}
			previous = p.String()
		}
	}
	for _, p := range s.HostRoutes {
		// a server address, or an open virtual bridge's pool
		if p.Bits() != p.Addr().BitLen() && !slices.Contains(s.BridgeRoutes, p) || slices.ContainsFunc(s.Routes, p.Overlaps) || slices.ContainsFunc(s.HostSources, p.Overlaps) {
			return false
		}
	}
	return true
}

// Overlay is every remote prefix the plane, firewall and topology route
// through this TUN: Routes and HostRoutes, sorted.
func (s TunnelSpec) Overlay() []netip.Prefix {
	out := append(slices.Clone(s.Routes), s.HostRoutes...)
	slices.SortFunc(out, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func hostTable(s TunnelSpec) int {
	digest := sha256.Sum256([]byte("sfc-host-table-1\x00" + s.Owner + "\x00" + s.Network))
	return int(binary.BigEndian.Uint32(digest[:4])&0x3fffffff | 0x40000000)
}

func hostRouteFor(link netlink.Link, p netip.Prefix, s TunnelSpec) netlink.Route {
	r := routeFor(link, p, s)
	r.Table = hostTable(s)
	return r
}

func hostRule(s TunnelSpec, source netip.Prefix) netlink.Rule {
	rule := netlink.NewRule()
	rule.Family = unix.AF_INET6
	if source.Addr().Is4() {
		rule.Family = unix.AF_INET
	}
	rule.Priority, rule.Table, rule.Src, rule.Protocol = hostRulePriority, hostTable(s), prefixNet(source), unix.RTPROT_STATIC
	return *rule
}

// ownHostRule is the exact shape hostRule writes, for any source.
func ownHostRule(got netlink.Rule, s TunnelSpec) bool {
	return got.Table == hostTable(s) && got.Priority == hostRulePriority && got.Src != nil && got.Dst == nil && got.IifName == "" && got.OifName == "" && !got.Invert && got.Mark == 0 && got.Mask == nil && got.Goto == -1 && got.TunID == 0 && got.Protocol == unix.RTPROT_STATIC
}

// hostRules lists the rules that look up this TUN's host table. Any of them
// not in the exact shape hostRule writes is foreign.
func hostRules(s TunnelSpec) ([]netlink.Rule, error) {
	var out []netlink.Rule
	for _, family := range []int{unix.AF_INET, unix.AF_INET6} {
		rules, err := netlink.RuleList(family)
		if family == unix.AF_INET6 && errors.Is(err, unix.EAFNOSUPPORT) {
			continue // a kernel without IPv6 holds no IPv6 rules
		}
		if err != nil {
			return nil, err
		}
		for _, got := range rules {
			if got.Table != hostTable(s) {
				continue
			}
			if !ownHostRule(got, s) {
				return nil, fmt.Errorf("%w: foreign rule %s for host table %d", ErrKernelOwnership, got.String(), hostTable(s))
			}
			out = append(out, got)
		}
	}
	return out, nil
}

func ruleSource(r netlink.Rule) netip.Prefix {
	a, _ := netip.AddrFromSlice(r.Src.IP)
	ones, _ := r.Src.Mask.Size()
	return netip.PrefixFrom(a.Unmap(), ones)
}

// hostTableRoutes lists the routes of this TUN's host table. Any of them not
// on this link in the shape hostRouteFor writes is foreign.
func hostTableRoutes(link netlink.Link, s TunnelSpec) (map[netip.Prefix]netlink.Route, error) {
	routes, err := netlink.RouteListFiltered(netlink.FAMILY_ALL, &netlink.Route{Table: hostTable(s)}, netlink.RT_FILTER_TABLE)
	if err != nil {
		return nil, err
	}
	out := map[netip.Prefix]netlink.Route{}
	for _, r := range routes {
		if r.Dst == nil || link == nil {
			return nil, fmt.Errorf("%w: host table %d: route %s with no TUN or no destination", ErrKernelOwnership, hostTable(s), r.String())
		}
		a, ok := netip.AddrFromSlice(r.Dst.IP)
		ones, _ := r.Dst.Mask.Size()
		p := netip.PrefixFrom(a.Unmap(), ones)
		if !ok || !sameRoute(r, hostRouteFor(link, p, s)) {
			return nil, fmt.Errorf("%w: host table %d: foreign route %s (want on %s)", ErrKernelOwnership, hostTable(s), r.String(), link.Attrs().Name)
		}
		out[p] = r
	}
	return out, nil
}

// ensureHostRoutes makes the host table hold exactly HostRoutes and the rules
// exactly HostSources. A spec with no host routes leaves neither.
func ensureHostRoutes(link netlink.Link, s TunnelSpec) error {
	rules, err := hostRules(s)
	if err != nil {
		return err
	}
	routes, err := hostTableRoutes(link, s)
	if err != nil {
		return err
	}
	// Rules go first when narrowing and last when widening, so no source ever
	// looks up a table that is missing routes it was promised.
	for _, r := range rules {
		if !slices.Contains(s.HostSources, ruleSource(r)) {
			if err := netlink.RuleDel(&r); err != nil {
				return err
			}
		}
	}
	for p, r := range routes {
		if !slices.Contains(s.HostRoutes, p) {
			if err := netlink.RouteDel(&r); err != nil {
				return err
			}
		}
	}
	for _, p := range s.HostRoutes {
		if _, ok := routes[p]; !ok {
			r := hostRouteFor(link, p, s)
			if err := netlink.RouteAdd(&r); err != nil {
				return err
			}
		}
	}
	for _, source := range s.HostSources {
		if !slices.ContainsFunc(rules, func(r netlink.Rule) bool { return ruleSource(r) == source }) {
			rule := hostRule(s, source)
			if err := netlink.RuleAdd(&rule); err != nil {
				return err
			}
		}
	}
	exact, err := inspectHostRoutes(link, s)
	if err != nil || !exact {
		return errors.Join(err, ErrKernelOwnership)
	}
	return nil
}

// inspectHostRoutes reports whether the host table and its rules are exactly
// what the spec says.
func inspectHostRoutes(link netlink.Link, s TunnelSpec) (bool, error) {
	err := hostRoutesDiffer(link, s)
	if errors.Is(err, errHostRoutesDiffer) {
		return false, nil
	}
	return err == nil, err
}

var errHostRoutesDiffer = fmt.Errorf("%w: %w: host table differs from the spec", ErrKernelOwnership, errTunnelDrift)

// hostRoutesDiffer is nil when the host table and its rules are exactly what
// the spec says, else what differs (errHostRoutesDiffer) or why they could
// not be read.
func hostRoutesDiffer(link netlink.Link, s TunnelSpec) error {
	rules, err := hostRules(s)
	if err != nil {
		return err
	}
	routes, err := hostTableRoutes(link, s)
	if err != nil {
		return err
	}
	differ := func(format string, args ...any) error {
		return fmt.Errorf("%w (table %d): "+format, append([]any{errHostRoutesDiffer, hostTable(s)}, args...)...)
	}
	for _, r := range rules {
		if !slices.Contains(s.HostSources, ruleSource(r)) {
			return differ("rule from %s not in the spec", ruleSource(r))
		}
	}
	if len(rules) != len(s.HostSources) {
		return differ("%d rule(s), want %d (%v)", len(rules), len(s.HostSources), s.HostSources)
	}
	for _, p := range s.HostRoutes {
		if _, ok := routes[p]; !ok {
			return differ("route %s missing (%d of %d present)", p, len(routes), len(s.HostRoutes))
		}
	}
	if len(routes) != len(s.HostRoutes) {
		for p := range routes {
			if !slices.Contains(s.HostRoutes, p) {
				return differ("route %s not in the spec", p)
			}
		}
		return differ("%d route(s), want %d", len(routes), len(s.HostRoutes))
	}
	return nil
}

// removeHostRules drops this TUN's host rules once its device (and with it
// every host table route) is gone.
func removeHostRules(s TunnelSpec) error {
	rules, err := hostRules(s)
	if err != nil {
		return err
	}
	for _, r := range rules {
		if err := netlink.RuleDel(&r); err != nil {
			return err
		}
	}
	return nil
}

// LocalHostRoutes is the spec this server applies for a committed tenant TUN
// source: its remote server addresses move from Routes to HostRoutes, looked
// up from sources (this member's own pools). The committed source keeps the
// plain shape, so the cluster's state and every permit digest stay as they
// are; only the local kernel layout changes. The system network keeps its
// server addresses in the main table and never calls this.
func LocalHostRoutes(s TunnelSpec, sources []netip.Prefix) TunnelSpec {
	s = s.Clone()
	if s.RoutePolicy != nil || len(s.HostRoutes) != 0 || len(sources) == 0 {
		return s
	}
	routes := s.Routes[:0:0]
	for _, p := range s.Routes {
		if SharedServerPrefix(p) && p.Bits() == p.Addr().BitLen() {
			s.HostRoutes = append(s.HostRoutes, p)
		} else {
			routes = append(routes, p)
		}
	}
	if len(s.HostRoutes) == 0 {
		return s
	}
	s.Routes = routes
	s.HostSources = slices.Clone(sources)
	slices.SortFunc(s.HostSources, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
	s.HostSources = slices.Compact(s.HostSources)
	return s
}

// CommittedLayout undoes LocalHostRoutes and WithBridgeRoutes: the host routes go back into
// Routes in the committed (string) order and HostSources is dropped. A
// native permit hashes the committed source, so a journal holding the local
// layout is checked against the permit through this.
func (s TunnelSpec) CommittedLayout() TunnelSpec {
	if len(s.HostRoutes) == 0 && len(s.HostSources) == 0 && len(s.BridgeRoutes) == 0 {
		return s
	}
	s = s.Clone()
	bridged := func(p netip.Prefix) bool { return slices.Contains(s.BridgeRoutes, p) }
	s.HostRoutes = slices.DeleteFunc(s.HostRoutes, bridged)
	s.Routes = slices.DeleteFunc(s.Routes, bridged) // a journal written by #1668's layout
	s.BridgeRoutes = nil
	s.Routes = append(s.Routes, s.HostRoutes...)
	slices.SortFunc(s.Routes, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
	s.HostRoutes, s.HostSources = nil, nil
	return s
}

// WithBridgeRoutes adds the prefixes an open virtual bridge reaches through
// this TUN (the other network's pools, virtual-bridge.md 6) to the TUN's own
// host table, looked up only from sources (this member's pools), and names
// them in BridgeRoutes so CommittedLayout takes them out again. Not the main
// table: one server can hold two networks bridged to the same third one
// (lab B5 2026-12-07, jay4 with n2 and n3 both bridged to n1), and each
// network's packets must leave through its own TUN. A prefix the spec
// already routes, or one that overlaps a route, an address or a source, is
// left out. No prefixes, no sources, or a route policy, leaves the spec as
// it is: a TUN with no open bridge has exactly its committed bytes.
func WithBridgeRoutes(s TunnelSpec, prefixes, sources []netip.Prefix) TunnelSpec {
	s = s.Clone()
	if s.RoutePolicy != nil || len(s.BridgeRoutes) != 0 || len(sources) == 0 {
		return s
	}
	hostSources := slices.Clone(s.HostSources)
	if len(hostSources) == 0 {
		hostSources = slices.Clone(sources)
	}
	for _, p := range prefixes {
		p = p.Masked()
		if !p.IsValid() || !packetAddress(p.Addr()) || p.Bits() == 0 || slices.ContainsFunc(s.Overlay(), p.Overlaps) || slices.ContainsFunc(s.Addresses, p.Overlaps) || slices.ContainsFunc(hostSources, p.Overlaps) || len(s.HostRoutes) >= 64 {
			continue
		}
		s.HostRoutes = append(s.HostRoutes, p)
		s.BridgeRoutes = append(s.BridgeRoutes, p)
	}
	if len(s.BridgeRoutes) == 0 {
		return s
	}
	sortPrefixes := func(list []netip.Prefix) []netip.Prefix {
		slices.SortFunc(list, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
		return slices.Compact(list)
	}
	s.HostRoutes = sortPrefixes(s.HostRoutes)
	s.BridgeRoutes = sortPrefixes(s.BridgeRoutes)
	s.HostSources = sortPrefixes(hostSources)
	return s
}

// validBridgeRoutes: each bridge route is a host table route. A TUN journal
// written by #1668 (main afd68d42..f09040ca, lab 2026-12-07) holds them in
// Routes, the main table; such a record still decodes, so this server can
// read its own journal, relayout it onto the host table and prune the main
// route. Without it every TUN journal of a server that had an open bridge
// failed to decode after the upgrade and its isolation stopped.
func validBridgeRoutes(s TunnelSpec) bool {
	if len(s.BridgeRoutes) == 0 {
		return true
	}
	previous := ""
	for _, p := range s.BridgeRoutes {
		if s.RoutePolicy != nil || slices.Contains(s.HostRoutes, p) == slices.Contains(s.Routes, p) || p.String() <= previous {
			return false
		}
		previous = p.String()
	}
	return true
}
