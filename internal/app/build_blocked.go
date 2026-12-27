// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// A build that fails names what its network refused it, and the command
// that would allow it.

const (
	maxBuildNames   = 256
	maxBlockedShown = 3
	// buildBlockedMark starts the note in a result's reason.
	buildBlockedMark = "the build network refused "
)

// remember keeps the names job's resolver answered with an address.
func (s *buildResolvers) remember(job [32]byte, response *dns.Msg) {
	if response == nil || len(response.Question) == 0 {
		return
	}
	// The name ends up in a command a person may paste into a shell, and the
	// build chooses what it asks: only a name the egress list itself would
	// take is kept.
	name, ok := adviceName(strings.TrimSuffix(response.Question[0].Name, "."))
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, answer := range response.Answer {
		a, ok := answer.(*dns.A)
		if !ok {
			continue
		}
		address, ok := netip.AddrFromSlice(a.A.To4())
		if !ok {
			continue
		}
		if s.names == nil {
			s.names = map[[32]byte]map[netip.Addr]string{}
		}
		if s.names[job] == nil {
			s.names[job] = map[netip.Addr]string{}
		}
		if len(s.names[job]) < maxBuildNames {
			s.names[job][address] = name
		}
	}
}

// adviceName is asked as "sfcli egress allow add" would store it.
func adviceName(asked string) (string, bool) {
	name := strings.ToLower(asked)
	e, err := netpolicy.Egress.Parse(netpolicy.Tenant, netpolicy.Allow, name)
	return name, err == nil && e.Kind == netpolicy.Domain && !e.Wildcard && e.String() == name
}

// closedReason is why allowing would not open a destination, or "". inside
// are the address ranges the cluster itself uses.
func closedReason(deny netpolicy.DenySet, inside []netip.Prefix, b network.BlockedDestination, name string) string {
	if netpolicy.Classify(b.Addr) == netpolicy.Reserved {
		return "a reserved or cluster address"
	}
	for _, p := range inside {
		if p.Contains(b.Addr) {
			return "an address inside the cluster"
		}
	}
	if _, ok := deny.Match(netip.AddrPortFrom(b.Addr, b.Port)); ok {
		return "on the deny list"
	}
	if name != "" {
		if _, ok := deny.MatchName(name); ok {
			return "on the deny list"
		}
	}
	return ""
}

func (s *buildResolvers) name(job [32]byte, address netip.Addr) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.names[job][address]
}

// blockedNote is what follows a failed build's reason: the first refused
// destinations and how to allow the first one that allowing opens. closed
// says why one stays closed whatever is allowed.
func blockedNote(tenant string, blocked []network.BlockedDestination, name func(netip.Addr) string, closed func(network.BlockedDestination, string) string) string {
	if len(blocked) == 0 {
		return ""
	}
	var shown []string
	// The command allows a name when one is known; a private address can
	// only be allowed on the cluster's lists.
	allow, where, named := "", "", false
	for _, b := range blocked {
		protocol := "tcp"
		if b.Protocol == unix.IPPROTO_UDP {
			protocol = "udp"
		}
		entry, what := net.JoinHostPort(b.Addr.String(), strconv.Itoa(int(b.Port)))+"/"+protocol, b.Addr.String()
		n := name(b.Addr)
		if n != "" {
			entry, what = entry+" ("+n+")", n
		}
		why := closed(b, n)
		if why != "" {
			entry += " [" + why + "]"
		}
		if isName := what != b.Addr.String(); why == "" && (allow == "" || isName && !named) {
			allow, named, where = what, isName, " --tenant "+tenant
			if !network.EgressPublic(b.Addr) {
				where, allow = " --cluster", b.Addr.String()
			}
		}
		if len(shown) < maxBlockedShown {
			shown = append(shown, entry)
		}
	}
	more := ""
	if n := len(blocked) - len(shown); n > 0 {
		more = " and " + strconv.Itoa(n) + " more"
	}
	note := buildBlockedMark + strings.Join(shown, ", ") + more
	if allow != "" {
		note += ". To allow: sfcli egress allow add " + allow + where
	}
	return note
}

// withBlocked adds note to reason, cutting reason so that the note stays
// whole.
func withBlocked(reason, note string) string {
	if note == "" || strings.Contains(reason, buildBlockedMark) {
		return reason
	}
	if room := imagebuild.MaxResultReason - len(note) - len("; "); len(reason) > room {
		reason = imagebuild.ResultReason(reason[:max(room, 0)])
	}
	if reason == "" {
		return imagebuild.ResultReason(note)
	}
	return imagebuild.ResultReason(reason + "; " + note)
}

// nameBlocked adds what spec's network refused to a failed result that is
// about to be recorded. A recorded outcome is never changed.
func (r *Runtime) nameBlocked(spec imagebuild.JobSpec, result imagebuild.JobResult) imagebuild.JobResult {
	if result.Code != "BUILD_FAILED" && result.Code != "TIMEOUT" || r.imageBuild.native == nil {
		return result
	}
	if record, err := r.imageBuild.native.Record(spec); err != nil || record.Outcome != nil {
		if err == nil {
			return *record.Outcome
		}
		return result
	}
	job := spec.Digest()
	blocked, err := network.ReadBlocked(job)
	if err != nil {
		logsub.Warnf(logsub.Network, "build %s of tenant %s: what its network refused cannot be read: %v", spec.ID, spec.Tenant, err)
		return result
	}
	deny, inside := r.buildClosed(spec.Tenant)
	result.Reason = withBlocked(result.Reason, blockedNote(spec.Tenant, blocked, func(a netip.Addr) string { return r.imageBuild.resolvers.name(job, a) },
		func(b network.BlockedDestination, name string) string { return closedReason(deny, inside, b, name) }))
	return result
}

// buildClosed is what stays closed to tenant's builds: its deny entries,
// the networks of the cluster and this server's own addresses. What cannot
// be read is left out; the note then only suggests too much.
func (r *Runtime) buildClosed(tenant string) (netpolicy.DenySet, []netip.Prefix) {
	var inside []netip.Prefix
	if own, err := net.InterfaceAddrs(); err == nil {
		for _, a := range own {
			if n, ok := a.(*net.IPNet); ok {
				if addr, ok := netip.AddrFromSlice(n.IP); ok {
					inside = append(inside, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
				}
			}
		}
	}
	view, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		logsub.Warnf(logsub.Network, "builds of tenant %s: the lists cannot be read for the advice: %v", tenant, err)
		return nil, inside
	}
	if projection, err := r.controlPolicy.ReadProjection(view.State); err == nil {
		for _, definition := range projection.Resources.Networks.AllNetworks() {
			for _, pool := range definition.Pools {
				inside = append(inside, pool.Prefix)
			}
		}
	}
	eff, err := r.controlPolicy.EffectiveEgress(view.State, netpolicy.Scope{Tenant: tenant})
	if err != nil {
		logsub.Warnf(logsub.Network, "builds of tenant %s: the lists cannot be read for the advice: %v", tenant, err)
	}
	return eff.Deny, inside
}
