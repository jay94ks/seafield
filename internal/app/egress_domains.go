// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/logsub"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/upstreamlog"
)

// A domain entry's record stays open for its TTL, cut to this range
// (devel/proposals/app-egress.md, Jay 2026-11-28).
const (
	egressMinTTL = 10 * time.Second
	egressMaxTTL = time.Hour
	// A failed lookup is retried later each time, up to a minute.
	egressRetryFirst = time.Second
	egressRetryMax   = time.Minute
	// egressLookupTimeout bounds one lookup of one name on one upstream.
	egressLookupTimeout = 3 * time.Second
	egressMaxCNAME      = 8
)

// egressDomain is one allowed domain entry of a source's effective list;
// cluster reports that the cluster level allowed it, so its addresses
// may be private (reserved ranges never).
type egressDomain struct {
	entry   netpolicy.Entry
	cluster bool
}

// egressPlan is one container address's lists as setEgress read them from
// committed state: the ranges, the allowed domains with the denies that
// apply to their names and addresses, and where its lookups go.
type egressPlan struct {
	source    network.EgressSource
	scope     upstreamlog.Source // whose lists these are, for the failure log
	domains   []egressDomain
	deny      netpolicy.DenySet
	upstreams []netip.AddrPort
}

// egressLookup is an exact domain this server keeps resolved: when to ask
// again, and how many lookups in a row failed.
type egressLookup struct {
	upstreams []netip.AddrPort
	scopes    []upstreamlog.Source // the apps whose lists name it
	next      time.Time
	failures  int
}

// egressLookupError is a failed lookup and the upstream asked last
// (invalid when there was none to ask).
type egressLookupError struct {
	upstream netip.AddrPort
	err      error
}

func (e *egressLookupError) Error() string { return e.err.Error() }
func (e *egressLookupError) Unwrap() error { return e.err }

// egressLookupFunc asks upstreams for name's IPv4 addresses with their
// TTLs (CNAMEs followed).
type egressLookupFunc func(ctx context.Context, name string, upstreams []netip.AddrPort) (map[netip.Addr]time.Duration, error)

// egressDomains is this server's domain cache for egress: what each
// allowed domain resolved to and until when, kept only in memory (sfcd
// resolves again after a restart). Two events add addresses: the managed
// DNS answering a container (Observe, before the answer is sent, so the
// container's address is always in the kernel set) and sfcd's own lookup
// of an exact domain when its record is about to end. Nothing polls: the
// loop sleeps until the next lookup is due or the plans change.
type egressDomains struct {
	mu      sync.Mutex
	plans   map[netip.Addr]egressPlan
	records map[string]map[netip.Addr]time.Time // name -> address -> until
	applied []network.EgressSource              // what the kernel table was last written with
	written bool
	lookups map[string]*egressLookup
	denied  map[netip.Addr][]netip.Prefix // what each source's flows were last cut for
	apply   func([]network.EgressSource) error
	drop    func(netip.Addr, []netip.Prefix) (uint, error)
	lookup  egressLookupFunc
	// failed, when set, records a failed lookup of name for each app
	// whose list names it, in the node's DNS failure log (kind
	// egress-cache); upstream is "none" when the app has none to ask.
	failed func(src upstreamlog.Source, upstream, name, reason string)
	now    func() time.Time
	wake   chan struct{}
}

func newEgressDomains(apply func([]network.EgressSource) error) *egressDomains {
	return &egressDomains{
		plans:   map[netip.Addr]egressPlan{},
		records: map[string]map[netip.Addr]time.Time{},
		lookups: map[string]*egressLookup{},
		denied:  map[netip.Addr][]netip.Prefix{},
		apply:   apply,
		drop:    network.DropEgressFlows,
		lookup:  lookupEgressName,
		now:     time.Now,
		wake:    make(chan struct{}, 1),
	}
}

func egressTTL(ttl time.Duration) time.Duration {
	return min(max(ttl, egressMinTTL), egressMaxTTL)
}

// egressName is a DNS name as entries hold it: lower case, no final dot.
func egressName(name string) string {
	return strings.TrimSuffix(strings.ToLower(name), ".")
}

// match is the allowed domain entry of p that name falls under, the
// cluster's first; false when none does or a deny takes the name.
func (p egressPlan) match(name string) (egressDomain, bool) {
	if _, denied := p.deny.MatchName(name); denied {
		return egressDomain{}, false
	}
	found, ok := egressDomain{}, false
	for _, d := range p.domains {
		if d.entry.MatchName(name) && (!ok || d.cluster && !found.cluster) {
			found, ok = d, true
		}
	}
	return found, ok
}

// hostOpen reports whether a resolved address may be opened for a domain
// d: never one a deny holds or a reserved range, a private one only for a
// cluster-level domain.
func (p egressPlan) hostOpen(d egressDomain, a netip.Addr) bool {
	if !a.Is4() {
		return false
	}
	if _, denied := p.deny.Match(netip.AddrPortFrom(a, 0)); denied {
		return false
	}
	for _, r := range netpolicy.ReservedRanges {
		if r.Contains(a) {
			return false
		}
	}
	return d.cluster || network.EgressPublic(a)
}

// sources is every plan with its open hosts, at now. Caller holds mu.
func (c *egressDomains) sources(now time.Time) []network.EgressSource {
	out := make([]network.EgressSource, 0, len(c.plans))
	for _, addr := range slices.SortedFunc(maps.Keys(c.plans), netip.Addr.Compare) {
		p := c.plans[addr]
		s := p.source
		s.Hosts = nil
		for _, name := range slices.Sorted(maps.Keys(c.records)) {
			d, ok := p.match(name)
			if !ok {
				continue
			}
			for _, a := range slices.SortedFunc(maps.Keys(c.records[name]), netip.Addr.Compare) {
				if until := c.records[name][a]; until.After(now) && p.hostOpen(d, a) {
					s.Hosts = append(s.Hosts, network.EgressHost{Addr: a, Until: until})
				}
			}
		}
		out = append(out, s)
	}
	return out
}

// denies is what each source must not reach: its deny ranges and the
// addresses its denied domains resolved to. Caller holds mu.
func (c *egressDomains) denies() map[netip.Addr][]netip.Prefix {
	out := map[netip.Addr][]netip.Prefix{}
	for addr, p := range c.plans {
		list := slices.Clone(p.source.Deny)
		for name, hosts := range c.records {
			if _, denied := p.deny.MatchName(name); denied {
				for a := range hosts {
					list = append(list, netip.PrefixFrom(a, a.BitLen()))
				}
			}
		}
		out[addr] = list
	}
	return out
}

// commit writes the kernel table and cuts the flows of every destination
// newly denied to a source it already had (next, from denies). Caller
// holds mu.
func (c *egressDomains) commit(next map[netip.Addr][]netip.Prefix) error {
	now := c.now()
	c.prune(now)
	sources := c.sources(now)
	var err error
	if !c.written || !egressCovered(c.applied, sources, now) {
		if err = c.apply(sources); err != nil {
			return err
		}
		c.applied, c.written = sources, true
	}
	for addr, list := range next {
		old, known := c.denied[addr]
		if !known {
			continue // a new source has no flows opened under older lists
		}
		var added []netip.Prefix
		for _, p := range list {
			if !slices.Contains(old, p) {
				added = append(added, p)
			}
		}
		if len(added) == 0 || c.drop == nil {
			continue
		}
		if _, derr := c.drop(addr, added); derr != nil {
			err = errors.Join(err, derr)
		}
	}
	c.denied = next
	return err
}

// prune forgets ended addresses and names left without any, so names
// asked once under a wildcard do not pile up. Caller holds mu.
func (c *egressDomains) prune(now time.Time) {
	for name, hosts := range c.records {
		for a, until := range hosts {
			if !until.After(now) {
				delete(hosts, a)
			}
		}
		if len(hosts) == 0 {
			delete(c.records, name)
		}
	}
}

// egressCovered reports whether a table written with old already does
// what next asks at now: the same sources with the same ranges, every
// host of next open in old at least as long, and no host of old still
// open that next lacks (a domain denied or taken off the list must close
// at once, not when its record ends). Ended hosts the kernel drops alone.
func egressCovered(old, next []network.EgressSource, now time.Time) bool {
	if len(old) != len(next) {
		return false
	}
	for i, n := range next {
		o := old[i]
		if o.Source != n.Source || !slices.Equal(o.Allow, n.Allow) || !slices.Equal(o.Deny, n.Deny) {
			return false
		}
		for _, h := range n.Hosts {
			if !slices.ContainsFunc(o.Hosts, func(x network.EgressHost) bool { return x.Addr == h.Addr && !x.Until.Before(h.Until) }) {
				return false
			}
		}
		for _, h := range o.Hosts {
			if h.Until.After(now) && !slices.ContainsFunc(n.Hosts, func(x network.EgressHost) bool { return x.Addr == h.Addr }) {
				return false
			}
		}
	}
	return true
}

// setPlans replaces the plans (from committed state), forgets names no
// plan allows any more, and starts keeping each exact domain resolved.
func (c *egressDomains) setPlans(plans []egressPlan) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plans = map[netip.Addr]egressPlan{}
	for _, p := range plans {
		c.plans[p.source.Source] = p
	}
	// An exact domain is asked through the upstreams of the first app
	// that names it; one without any upstream is still a lookup, which
	// fails (no address, recorded) instead of being skipped silently.
	wanted := map[string]*egressLookup{}
	for _, addr := range slices.SortedFunc(maps.Keys(c.plans), netip.Addr.Compare) {
		p := c.plans[addr]
		for _, d := range p.domains {
			if d.entry.Wildcard {
				continue
			}
			w := wanted[d.entry.Name]
			if w == nil {
				w = &egressLookup{upstreams: p.upstreams}
				wanted[d.entry.Name] = w
			}
			if !slices.Contains(w.scopes, p.scope) {
				w.scopes = append(w.scopes, p.scope)
			}
		}
	}
	// Before records of names now denied are forgotten: their addresses'
	// flows are cut.
	denies := c.denies()
	for name := range c.records {
		if !c.allowed(name) {
			delete(c.records, name)
		}
	}
	for name := range c.lookups {
		if _, ok := wanted[name]; !ok {
			delete(c.lookups, name)
		}
	}
	now := c.now()
	for name, w := range wanted {
		if l, ok := c.lookups[name]; ok {
			l.upstreams, l.scopes = w.upstreams, w.scopes
			continue
		}
		w.next = now
		c.lookups[name] = w
	}
	c.signal()
	return c.commit(denies)
}

// allowed reports whether some plan allows name. Caller holds mu.
func (c *egressDomains) allowed(name string) bool {
	for _, p := range c.plans {
		if _, ok := p.match(name); ok {
			return true
		}
	}
	return false
}

func (c *egressDomains) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// answerHosts is the IPv4 addresses an answer gives for qname, following
// its CNAMEs, with each record's TTL.
func answerHosts(qname string, answer []dns.RR) map[netip.Addr]time.Duration {
	names := map[string]bool{dns.CanonicalName(qname): true}
	for range egressMaxCNAME {
		grew := false
		for _, rr := range answer {
			if c, ok := rr.(*dns.CNAME); ok && names[dns.CanonicalName(c.Hdr.Name)] && !names[dns.CanonicalName(c.Target)] {
				names[dns.CanonicalName(c.Target)], grew = true, true
			}
		}
		if !grew {
			break
		}
	}
	out := map[netip.Addr]time.Duration{}
	for _, rr := range answer {
		a, ok := rr.(*dns.A)
		if !ok || !names[dns.CanonicalName(a.Hdr.Name)] {
			continue
		}
		addr, ok := netip.AddrFromSlice(a.A.To4())
		if !ok {
			continue
		}
		ttl := time.Duration(a.Hdr.Ttl) * time.Second
		if old, seen := out[addr]; !seen || ttl > old {
			out[addr] = ttl
		}
	}
	return out
}

// Observe takes the managed DNS's answer to source before it is sent.
// When the question is a domain source's lists allow, the answer's
// addresses are opened for their TTL (cut to 10s..1h) and the answer's
// TTLs are lowered so the container never holds an address longer than
// the kernel set does.
func (c *egressDomains) Observe(source netip.Addr, response *dns.Msg) {
	if c == nil || response == nil || response.Rcode != dns.RcodeSuccess || len(response.Question) != 1 {
		return
	}
	q := response.Question[0]
	if q.Qclass != dns.ClassINET || q.Qtype != dns.TypeA && q.Qtype != dns.TypeCNAME {
		return
	}
	name := egressName(q.Name)
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.plans[source]
	if !ok {
		return
	}
	if _, ok = p.match(name); !ok {
		return
	}
	hosts := answerHosts(q.Name, response.Answer)
	if len(hosts) == 0 {
		return
	}
	now := c.now()
	changed := c.record(name, hosts, now)
	if changed {
		if err := c.commit(c.denies()); err != nil {
			logsub.Warnf(logsub.Egress, "egress-cache: open %s for %s: %v", name, source, err)
		}
	}
	// The answer may not outlive what the kernel holds for its addresses.
	held := egressMaxTTL
	for a := range hosts {
		held = min(held, c.records[name][a].Sub(now))
	}
	limit := uint32(max(held, 0) / time.Second)
	for _, rr := range response.Answer {
		if h := rr.Header(); h.Ttl > limit {
			h.Ttl = limit
		}
	}
}

// record adds name's hosts for their TTLs; changed reports that the
// kernel table must be written again: a new address, or one whose time
// is extended past a quarter of its TTL (smaller extensions keep the
// table and the answer's TTL is lowered instead). Caller holds mu.
func (c *egressDomains) record(name string, hosts map[netip.Addr]time.Duration, now time.Time) (changed bool) {
	held := c.records[name]
	if held == nil {
		held = map[netip.Addr]time.Time{}
		c.records[name] = held
	}
	for a, until := range held {
		if !until.After(now) {
			delete(held, a)
		}
	}
	for a, ttl := range hosts {
		ttl = egressTTL(ttl)
		until := now.Add(ttl)
		old, seen := held[a]
		if seen && old.Sub(now) >= ttl*3/4 {
			continue
		}
		if !seen || until.After(old) {
			held[a], changed = until, true
		}
	}
	return changed
}

// run keeps the exact domains resolved until ctx ends: it wakes when a
// lookup is due or the plans change, and asks each due name once.
func (c *egressDomains) run(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		c.mu.Lock()
		now := c.now()
		c.prune(now)
		var due []string
		next := now.Add(time.Hour)
		for name, l := range c.lookups {
			if !l.next.After(now) {
				due = append(due, name)
			} else if l.next.Before(next) {
				next = l.next
			}
		}
		work := map[string][]netip.AddrPort{}
		for _, name := range due {
			work[name] = c.lookups[name].upstreams
			// Not due again until this lookup reports.
			c.lookups[name].next = now.Add(egressRetryMax)
		}
		c.mu.Unlock()
		for _, name := range slices.Sorted(maps.Keys(work)) {
			lctx, cancel := context.WithTimeout(ctx, egressLookupTimeout*time.Duration(len(work[name])+1))
			hosts, err := c.lookup(lctx, name, work[name])
			cancel()
			c.resolved(name, hosts, err)
		}
		if len(due) != 0 {
			continue
		}
		timer.Reset(max(next.Sub(now), 0))
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

// resolved takes one lookup's result: the addresses are opened and the
// name is asked again a tenth of its shortest TTL before that ends; a
// failure leaves the name without new addresses and retries later each
// time (1s doubling up to 60s), logged with kind egress-cache.
func (c *egressDomains) resolved(name string, hosts map[netip.Addr]time.Duration, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.lookups[name]
	if !ok {
		return
	}
	now := c.now()
	if err == nil && len(hosts) == 0 {
		err = errEgressNoAddress
	}
	if err != nil {
		wait := egressRetryFirst << min(l.failures, 6)
		l.failures++
		l.next = now.Add(min(wait, egressRetryMax))
		logsub.Warnf(logsub.Egress, "egress-cache: resolve %s failed (%d in a row): %v", name, l.failures, err)
		if c.failed != nil {
			upstream := "none"
			var le *egressLookupError
			if errors.As(err, &le) && le.upstream.IsValid() {
				upstream = le.upstream.String()
			}
			for _, src := range l.scopes {
				c.failed(src, upstream, name, err.Error())
			}
		}
		return
	}
	l.failures = 0
	shortest := egressMaxTTL
	for _, ttl := range hosts {
		shortest = min(shortest, egressTTL(ttl))
	}
	l.next = now.Add(shortest - max(shortest/10, time.Second))
	if c.record(name, hosts, now) {
		if err := c.commit(c.denies()); err != nil {
			logsub.Warnf(logsub.Egress, "egress-cache: open %s: %v", name, err)
		}
	}
}

var errEgressNoAddress = errors.New("no IPv4 address")

// lookupEgressName asks each upstream in order for name's A records until
// one answers; NXDOMAIN or an answer without addresses is a failure.
func lookupEgressName(ctx context.Context, name string, upstreams []netip.AddrPort) (map[netip.Addr]time.Duration, error) {
	if len(upstreams) == 0 {
		return nil, &egressLookupError{err: errors.New("no upstream resolver")}
	}
	var last error
	var asked netip.AddrPort
	for _, up := range upstreams {
		asked = up
		request := new(dns.Msg)
		request.SetQuestion(dns.Fqdn(name), dns.TypeA)
		request.SetEdns0(1232, false)
		for _, tcp := range []bool{false, true} {
			qctx, cancel := context.WithTimeout(ctx, egressLookupTimeout)
			response, err := services.ExchangeDNSUpstream(qctx, up, request, tcp, 4096)
			cancel()
			if err != nil {
				last = err
				break
			}
			if response.Truncated && !tcp {
				continue
			}
			if response.Rcode != dns.RcodeSuccess {
				last = errors.New(dns.RcodeToString[response.Rcode])
				break
			}
			hosts := answerHosts(name, response.Answer)
			if len(hosts) == 0 {
				last = errEgressNoAddress
				break
			}
			return hosts, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, &egressLookupError{upstream: asked, err: last}
}

// egressHostResolvers is this server's own resolvers for the cluster's
// Server entry: systemd-resolved's upstream list when its stub is in use,
// else resolv.conf.
func egressHostResolvers() []netip.AddrPort {
	for _, path := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		if raw, err := os.ReadFile(path); err == nil {
			if host := netpolicy.HostResolvers(raw); len(host) != 0 {
				return host
			}
		}
	}
	return nil
}
