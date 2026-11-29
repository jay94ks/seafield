// SPDX-License-Identifier: Apache-2.0

package services

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/netpolicy"
)

// DNSUpstreamLookup is the upstream list for the service that asked:
// tenant, app and service from its task endpoint, all "" for an origin that
// is no app task (the network's own list). sfcd builds it from one committed snapshot (upstream
// DNS levels: cluster → tenant → network → app, denies win;
// devel/design/upstream-dns-levels.md) with "server" already expanded to
// this server's resolvers. It is not part of the hashed DNS projection, so
// a level change never rewrites a network's DNS view.
type DNSUpstreamLookup func(tenant, app, service string) []netip.AddrPort

// MaxDNSForwardUpstreams is how many upstreams one forward tries, in order.
const MaxDNSForwardUpstreams = 8

// UpstreamsMode is a managed network's choice between the levels above it
// and its own list (Jay 2026-11-28 23:29 KST).
const (
	// UpstreamsFollow (the empty value): the tenant's setting, which itself
	// follows the cluster's; Upstreams must be empty.
	UpstreamsFollow = ""
	// UpstreamsOwn: Upstreams replaces what the levels above allow; the
	// apps' own additions come after it and every level's denies still win.
	UpstreamsOwn = "own"
)

// taskApp is the tenant, app and service of a task endpoint
// (workload/task/<tenant>/<app>/<service>[/<node>/<replica>]/...), or "",
// "", "".
func taskApp(endpoint string) (string, string, string) {
	rest, ok := strings.CutPrefix(endpoint, "workload/task/")
	if !ok {
		return "", "", ""
	}
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 3 || !id(parts[0]) || !id(parts[1]) || !id(parts[2]) {
		return "", "", ""
	}
	return parts[0], parts[1], parts[2]
}

// forwardUpstreams is the list a query from origin forwards to: the
// lookup's list when sfcd gave one, else the view's configured list (an
// app-declared DNS service). Entries that would loop back into the
// network (a member gateway) or are not unicast are dropped.
func forwardUpstreams(p dnsProjection, lookup DNSUpstreamLookup, endpoint string) []netip.AddrPort {
	list := p.Config.Upstreams
	if lookup != nil {
		list = lookup(taskApp(endpoint))
	}
	out := make([]netip.AddrPort, 0, min(len(list), MaxDNSForwardUpstreams))
	for _, u := range list {
		if len(out) == MaxDNSForwardUpstreams {
			break
		}
		if !u.IsValid() || u.Port() == 0 || u.Addr().IsUnspecified() || u.Addr().IsMulticast() || u.Addr().Is4In6() || u.Addr().Zone() != "" || slices.Contains(out, u) || slices.ContainsFunc(p.Members, func(s Source) bool { return s.Gateway == u.Addr() }) {
			continue
		}
		out = append(out, u)
	}
	return out
}

// validOwnUpstreams: following keeps no list; an own list holds up to
// four network-level upstreams (netpolicy.DNS, so no private range, no
// "server", canonical address:port).
func validOwnUpstreams(p ManagedDNSPolicy) bool {
	switch p.UpstreamMode {
	case UpstreamsFollow:
		return len(p.Upstreams) == 0
	case UpstreamsOwn:
		_, err := OwnUpstreamsRecord(p.Upstreams)
		return err == nil
	}
	return false
}

// OwnUpstreamsRecord is a network's own list as a netpolicy record (the
// network level of the upstream DNS levels).
func OwnUpstreamsRecord(list []netip.AddrPort) (netpolicy.LevelRecord, error) {
	in := make([]string, 0, len(list))
	for _, u := range list {
		in = append(in, u.String())
	}
	rec, err := netpolicy.DNS.Normalize(netpolicy.Network, in, nil)
	if err != nil {
		return rec, err
	}
	if !slices.Equal(rec.Allow, in) && len(in) != 0 {
		return rec, &netpolicy.Error{Code: netpolicy.CodeInvalid, Reason: "upstreams not canonical"}
	}
	return rec, nil
}
