// SPDX-License-Identifier: Apache-2.0

package services

import (
	"crypto/sha256"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/miekg/dns"
)

func projectionReferences(a Authority, p dnsProjection) bool {
	for _, r := range p.Records {
		alloc, ok := a.book.AllocationOf(r.Allocation.Endpoint, r.Allocation.Generation)
		if !ok || alloc != r.Allocation {
			return false
		}
	}
	return true
}
func header(name string, kind uint16, ttl uint32) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: kind, Class: dns.ClassINET, Ttl: ttl}
}
func soa(p dnsProjection, zone string, negative bool) *dns.SOA {
	ttl := p.Config.TTL
	if negative {
		ttl = p.Config.NegativeTTL
	}
	serverZone := zone
	if zone == p.ReverseZone {
		serverZone = p.Config.Zone
	}
	return &dns.SOA{Hdr: header(zone, dns.TypeSOA, ttl), Ns: "ns." + serverZone, Mbox: "hostmaster." + serverZone, Serial: p.Serial, Refresh: 60, Retry: 30, Expire: 3600, Minttl: p.Config.NegativeTTL}
}
func addressRR(name string, a netip.Addr, ttl uint32) dns.RR {
	if a.Is4() {
		return &dns.A{Hdr: header(name, dns.TypeA, ttl), A: net.IP(a.AsSlice())}
	}
	return &dns.AAAA{Hdr: header(name, dns.TypeAAAA, ttl), AAAA: net.IP(a.AsSlice())}
}
func dnsResponse(p dnsProjection, response *dns.Msg) DNSResult {
	response.Compress = true
	response.Truncate(p.Config.MaxResponseBytes)
	return DNSResult{Response: response}
}
func (m DNSManager) privateName(name string) bool {
	for _, zone := range m.protected {
		if dns.IsSubDomain(zone, name) {
			return true
		}
	}
	return false
}

type DNSResult struct {
	Response *dns.Msg
	Forward  *DNSForward
}

// Answer requires the original query pin and a fresh authority/admission view.
// The native adapter derives the origin allocation from actual interface/TUN
// provenance; it never accepts this receipt from unauthenticated packet fields.
func (m DNSManager) Answer(c access.Catalog, n tenancy.Networks, a Authority, h DNSQuery, raw []byte, now Clock, unavailable ...[]DNSAddressReference) (DNSResult, error) {
	return m.AnswerFor(c, n, a, h, raw, now, nil, unavailable...)
}

// AnswerFor is Answer with the upstream list chosen per asking app
// (lookup); nil uses the view's configured list.
func (m DNSManager) AnswerFor(c access.Catalog, n tenancy.Networks, a Authority, h DNSQuery, raw []byte, now Clock, lookup DNSUpstreamLookup, unavailable ...[]DNSAddressReference) (DNSResult, error) {
	return m.AnswerShort(c, n, a, h, raw, now, lookup, false, unavailable...)
}

// AnswerShort is AnswerFor where, with short set (feature dns-short-name), a
// name outside the zones is first looked for in the cluster: as
// <name>.<asking app>.<zone>, then <name>.<zone>. Only a name with no match
// there goes on to an upstream.
func (m DNSManager) AnswerShort(c access.Catalog, n tenancy.Networks, a Authority, h DNSQuery, raw []byte, now Clock, lookup DNSUpstreamLookup, short bool, unavailable ...[]DNSAddressReference) (DNSResult, error) {
	if len(unavailable) > 1 {
		return DNSResult{}, ErrProtocol
	}
	var hidden map[DNSAddressReference]bool
	if len(unavailable) == 1 {
		var err error
		if hidden, err = hiddenDNSAddresses(unavailable[0]); err != nil {
			return DNSResult{}, err
		}
	}
	v, ok := m.query(h)
	if !ok || !m.referenceActive(a, v.Projection) || m.addressBlocked(a, h.origin.Allocation) || !queryLive(h, v.Projection, now) || sha256.Sum256(raw) != h.origin.Request || !freshDNSProjection(c, n, a, v.Projection) || !originAllowed(a, v.Projection, h.origin.Allocation, now) {
		return DNSResult{}, ErrProtocol
	}
	p := v.Projection
	request, e := DecodeDNSQuery(raw, min(p.Config.MaxResponseBytes, 4096))
	if e != nil {
		return DNSResult{}, e
	}
	q := request.Question[0]
	response := new(dns.Msg)
	response.SetReply(request)
	upstreams := forwardUpstreams(p, lookup, h.origin.Allocation.Endpoint)
	response.RecursionAvailable = len(upstreams) > 0
	zone := ""
	for _, z := range []string{p.Config.ClientZone, p.Config.Zone, p.ReverseZone} {
		if z != "" && dns.IsSubDomain(z, q.Name) && (zone == "" || len(z) > len(zone)) {
			zone = z
		}
	}
	if zone == "" {
		if short && !m.privateName(q.Name) {
			if reply, done, e := m.shortAnswer(a, p, h.origin.Allocation.Endpoint, response, q, hidden); e != nil {
				return DNSResult{}, e
			} else if done {
				return dnsResponse(p, reply), nil
			}
		}
		if m.privateName(q.Name) || len(upstreams) == 0 || !request.RecursionDesired {
			response.Rcode = dns.RcodeRefused
			return dnsResponse(p, response), nil
		}
		if cached, hit := m.cached(h.view, q, upstreams, request.Id, now); hit {
			return DNSResult{Response: cached}, nil
		}
		wire, e := request.Pack()
		if e != nil {
			return DNSResult{}, ErrProtocol
		}
		return DNSResult{Forward: &DNSForward{handle: h, question: q, clientID: request.Id, wire: wire, upstreams: upstreams, maxBytes: p.Config.MaxResponseBytes}}, nil
	}
	response.Authoritative = true
	exists := q.Name == zone
	serverZone := zone
	if zone == p.ReverseZone {
		serverZone = p.Config.Zone
	}
	if q.Name == zone {
		switch q.Qtype {
		case dns.TypeSOA:
			response.Answer = append(response.Answer, soa(p, zone, false))
		case dns.TypeNS:
			response.Answer = append(response.Answer, &dns.NS{Hdr: header(zone, dns.TypeNS, p.Config.TTL), Ns: "ns." + serverZone})
		}
	}
	answers, found, failed, last, inZone, e := m.chaseZone(a, p, zone, q.Name, q.Qtype, hidden)
	if e != nil {
		return DNSResult{}, e
	}
	if failed {
		response.Answer = nil
		response.Rcode = dns.RcodeServerFailure
		return dnsResponse(p, response), nil
	}
	exists = exists || found
	response.Answer = append(response.Answer, answers...)
	if !exists {
		response.Rcode = dns.RcodeNameError
	}
	if len(response.Answer) == 0 || inZone && q.Qtype != dns.TypeCNAME && cnameTarget(response.Answer, last) != "" && !hasType(response.Answer, q.Qtype) {
		response.Ns = []dns.RR{soa(p, zone, true)}
	}
	return dnsResponse(p, response), nil
}

// chaseZone is zoneAnswer following the hand CNAMEs that stay in this zone, so
// a client gets the target's records in the same answer. A target outside the
// zone is the client's own next question (inZone false). last is the name the
// chain ended at.
func (m DNSManager) chaseZone(a Authority, p dnsProjection, zone, qname string, qtype uint16, hidden map[DNSAddressReference]bool) (answers []dns.RR, found, failed bool, last string, inZone bool, err error) {
	last, inZone = qname, true
	answers, found, failed, err = m.zoneAnswer(a, p, zone, qname, qtype, hidden)
	for i := 0; err == nil && i < maxCNAMEChain && !failed && qtype != dns.TypeCNAME && zone == p.Config.Zone; i++ {
		target := cnameTarget(answers, last)
		if target == "" {
			break
		}
		if inZone = dns.IsSubDomain(zone, target); !inZone || target == last || cnameTarget(answers, target) != "" || hasOwner(answers, target) {
			break
		}
		var more []dns.RR
		more, _, failed, err = m.zoneAnswer(a, p, zone, target, qtype, hidden)
		answers, last = append(answers, more...), target
	}
	return answers, found, failed, last, inZone, err
}

func hiddenDNSAddresses(unavailable []DNSAddressReference) (map[DNSAddressReference]bool, error) {
	if len(unavailable) > maxRecords {
		return nil, ErrProtocol
	}
	hidden := map[DNSAddressReference]bool{}
	for _, ref := range unavailable {
		if ref.Endpoint == "" || ref.Generation == 0 || hidden[ref] {
			return nil, ErrProtocol
		}
		hidden[ref] = true
	}
	return hidden, nil
}

// Holds reports whether the applied view of the network answers label, a name
// of the cluster zone such as "service.app", with an address. It reads the view
// the way a query would and changes nothing. ErrDNSNotServing means the view
// cannot answer now, which is not the same as the name not being there.
func (m DNSManager) Holds(c access.Catalog, n tenancy.Networks, a Authority, tenant, id, label string, unavailable []DNSAddressReference) (bool, error) {
	v, ok := m.views[m.current[dnsKey(tenant, id)]]
	if !ok || v.Retired || !v.Projection.Config.Enabled || !m.referenceActive(a, v.Projection) || !freshDNSProjection(c, n, a, v.Projection) {
		return false, ErrDNSNotServing
	}
	hidden, err := hiddenDNSAddresses(unavailable)
	if err != nil {
		return false, err
	}
	p := v.Projection
	name, err := canonicalName(label, p.Config.Zone)
	if err != nil {
		return false, err
	}
	for _, kind := range []uint16{dns.TypeA, dns.TypeAAAA} {
		answers, _, failed, _, _, err := m.chaseZone(a, p, p.Config.Zone, name, kind, hidden)
		if err != nil {
			return false, err
		}
		if failed {
			return false, ErrDNSNotServing
		}
		if hasType(answers, kind) {
			return true, nil
		}
	}
	return false, nil
}

// shortAnswer answers q from the cluster when q, read as relative to the
// asking app's zone and then to the zone, names something there. done is
// false when nothing matches (the caller then forwards). The records are
// given the asked name as their owner, as a search domain would give it.
func (m DNSManager) shortAnswer(a Authority, p dnsProjection, asker string, response *dns.Msg, q dns.Question, hidden map[DNSAddressReference]bool) (*dns.Msg, bool, error) {
	base := strings.TrimSuffix(strings.ToLower(q.Name), ".")
	if base == "" || p.Config.Zone == "" {
		return response, false, nil
	}
	zone := p.Config.Zone
	suffixes := []string{}
	for _, r := range p.Records {
		if r.Allocation.Endpoint != asker || asker == "" || !dns.IsSubDomain(zone, r.Name) {
			continue
		}
		if i := strings.Index(r.Name, "."); i > 0 && r.Name[i+1:] != zone && !slices.Contains(suffixes, r.Name[i+1:]) {
			suffixes = append(suffixes, r.Name[i+1:])
		}
	}
	slices.Sort(suffixes)
	suffixes = append(suffixes, zone)
	for _, suffix := range suffixes {
		candidate, err := Domain(base + "." + suffix)
		if err != nil || !dns.IsSubDomain(zone, candidate) || candidate == zone {
			continue
		}
		answers, exists, failed, err := m.zoneAnswer(a, p, zone, candidate, q.Qtype, hidden)
		if err != nil {
			return response, false, err
		}
		if failed {
			response.Rcode = dns.RcodeServerFailure
			return response, true, nil
		}
		if !exists {
			continue
		}
		response.Authoritative = true
		for _, rr := range answers {
			if rr.Header().Name == candidate {
				rr.Header().Name = q.Name
			}
			response.Answer = append(response.Answer, rr)
		}
		if len(response.Answer) == 0 {
			response.Ns = []dns.RR{soa(p, zone, true)}
		}
		return response, true, nil
	}
	return response, false, nil
}

// servedOriginals is p's records and, for every hidden one, the record of the
// older generation of the same endpoint that is still held: a replaced Task
// keeps running beside its successor, and its address is answered until the
// successor is available. The view and its hash stay as committed. An address
// whose retirement has started is not added.
func (m DNSManager) servedOriginals(a Authority, p dnsProjection, hidden map[DNSAddressReference]bool) []dnsRecord {
	records := p.Records
	for _, r := range p.Records {
		if !hidden[DNSAddressReference{Endpoint: r.Allocation.Endpoint, Generation: r.Allocation.Generation}] {
			continue
		}
		older, held := a.book.Older(r.Allocation.Endpoint, r.Allocation.Generation)
		if !held || older.Pool != r.Allocation.Pool || older.Owner != r.Allocation.Owner || m.addressBlocked(a, older) || hidden[DNSAddressReference{Endpoint: older.Endpoint, Generation: older.Generation}] {
			continue
		}
		r.Address, r.Allocation = older.Address, older
		records = append(records[:len(records):len(records)], r)
	}
	return records
}

func cnameTarget(answers []dns.RR, owner string) string {
	for _, rr := range answers {
		if c, ok := rr.(*dns.CNAME); ok && c.Hdr.Name == owner {
			return c.Target
		}
	}
	return ""
}

func hasOwner(answers []dns.RR, owner string) bool {
	for _, rr := range answers {
		if rr.Header().Name == owner {
			return true
		}
	}
	return false
}

func hasType(answers []dns.RR, kind uint16) bool {
	for _, rr := range answers {
		if rr.Header().Rrtype == kind {
			return true
		}
	}
	return false
}

// zoneAnswer is qname's own records of qtype in zone: the name server's
// address, registered names and hand records. exists reports that qname (or
// a name under it) is in the zone; failed that a registered address is no
// longer held, so the answer is SERVFAIL.
func (m DNSManager) zoneAnswer(a Authority, p dnsProjection, zone, qname string, qtype uint16, hidden map[DNSAddressReference]bool) (answers []dns.RR, exists, failed bool, err error) {
	if qname == "ns."+zone && zone != p.ReverseZone {
		exists = true
		for _, member := range p.Members {
			if qtype == dns.TypeA && member.Gateway.Is4() || qtype == dns.TypeAAAA && member.Gateway.Is6() {
				answers = append(answers, addressRR(qname, member.Gateway, p.Config.TTL))
			}
		}
	}
	records := p.Records
	if len(hidden) > 0 {
		records = m.servedOriginals(a, p, hidden)
	}
	for _, r := range records {
		name := r.Name
		if zone == p.ReverseZone {
			if !p.Local.Prefix.Contains(r.Address) {
				continue
			}
			var e error
			name, e = dns.ReverseAddr(r.Address.String())
			if e != nil {
				return nil, false, false, ErrProtocol
			}
		}
		if !dns.IsSubDomain(zone, name) || !dns.IsSubDomain(qname, name) {
			continue
		}
		if hidden[DNSAddressReference{Endpoint: r.Allocation.Endpoint, Generation: r.Allocation.Generation}] {
			exists = true // reserved name with no currently available address
			continue
		}
		alloc, held := a.book.AllocationOf(r.Allocation.Endpoint, r.Allocation.Generation)
		if !held || alloc != r.Allocation || m.addressBlocked(a, r.Allocation) {
			return nil, true, true, nil
		}
		ttl := p.Config.TTL
		exists = true
		if name != qname {
			continue
		}
		switch {
		case zone == p.ReverseZone && qtype == dns.TypePTR:
			answers = append(answers, &dns.PTR{Hdr: header(name, dns.TypePTR, ttl), Ptr: r.Name})
		case zone != p.ReverseZone && (qtype == dns.TypeA && r.Address.Is4() || qtype == dns.TypeAAAA && r.Address.Is6()):
			answers = append(answers, addressRR(name, r.Address, ttl))
		}
	}
	if zone != p.Config.Zone {
		return answers, exists, false, nil
	}
	for _, r := range p.Config.Records {
		if !dns.IsSubDomain(qname, r.Name) {
			continue
		}
		exists = true
		if r.Name != qname {
			continue
		}
		if r.Type != "CNAME" && dns.StringToType[r.Type] != qtype {
			continue
		}
		_, rr, e := ParseDNSRecord(r)
		if e != nil {
			return nil, false, false, ErrProtocol
		}
		ttl := p.Config.TTL
		if r.TTL != 0 {
			ttl = min(ttl, r.TTL)
		}
		rr.Header().Ttl = ttl
		answers = append(answers, rr)
	}
	return answers, exists, false, nil
}

// DNSForward/Exchange bind the response to the original view, query and selected
// configured peer. The native miekg client supplies a fresh dns.Id() exchange ID.
type DNSForward struct {
	handle    DNSQuery
	question  dns.Question
	clientID  uint16
	wire      []byte
	upstreams []netip.AddrPort
	maxBytes  int
}
type DNSExchange struct {
	plan DNSForward
	id   uint16
	peer netip.AddrPort
}

func (p DNSForward) Upstreams() []netip.AddrPort { return slices.Clone(p.upstreams) }
func (p DNSForward) Exchange(peer netip.AddrPort, exchangeID uint16) (DNSExchange, error) {
	if !slices.Contains(p.upstreams, peer) {
		return DNSExchange{}, ErrProtocol
	}
	p.wire = slices.Clone(p.wire)
	p.upstreams = slices.Clone(p.upstreams)
	return DNSExchange{p, exchangeID, peer}, nil
}
func (e DNSExchange) Request() (*dns.Msg, error) {
	q := new(dns.Msg)
	if q.Unpack(e.plan.wire) != nil {
		return nil, ErrProtocol
	}
	q.Id = e.id
	// Upstream and client are separate transactions. Advertise OUR original
	// view's bounded receive size and never forward a client's OPT/options.
	q.Extra = nil
	q.SetEdns0(uint16(e.plan.maxBytes), false)
	return q, nil
}
func (m DNSManager) FinishForward(c access.Catalog, n tenancy.Networks, a Authority, e DNSExchange, peer netip.AddrPort, raw []byte, now Clock) (*dns.Msg, error) {
	v, ok := m.query(e.plan.handle)
	if !ok || !m.referenceActive(a, v.Projection) || m.addressBlocked(a, e.plan.handle.origin.Allocation) || !queryLive(e.plan.handle, v.Projection, now) || peer != e.peer || !slices.Contains(e.plan.upstreams, peer) || !freshDNSProjection(c, n, a, v.Projection) || !originAllowed(a, v.Projection, e.plan.handle.origin.Allocation, now) || m.privateName(e.plan.question.Name) || len(raw) > e.plan.maxBytes {
		return nil, ErrProtocol
	}
	r := new(dns.Msg)
	if r.Unpack(raw) != nil || !r.Response || r.Opcode != dns.OpcodeQuery || r.Id != e.id || r.Truncated || len(r.Question) != 1 || r.Question[0].Qtype != e.plan.question.Qtype || r.Question[0].Qclass != dns.ClassINET || r.Rcode != dns.RcodeSuccess && r.Rcode != dns.RcodeNameError {
		return nil, ErrProtocol
	}
	name, err := Domain(r.Question[0].Name)
	if err != nil || name != e.plan.question.Name {
		return nil, ErrProtocol
	}
	// Follow only a bounded CNAME chain for this question. Never expose an
	// upstream's unrelated or now-private answer/additional data to a tenant.
	allowed := map[string]bool{name: true}
	edges := map[string]string{}
	next := name
	for i := 0; i < 8; i++ {
		found := false
		for _, rr := range r.Answer {
			cname, ok := rr.(*dns.CNAME)
			if !ok {
				continue
			}
			owner, er := Domain(cname.Hdr.Name)
			if er != nil {
				return nil, ErrProtocol
			}
			if owner != next {
				continue
			}
			target, er := Domain(cname.Target)
			if er != nil || m.privateName(target) || allowed[target] {
				return nil, ErrProtocol
			}
			allowed[target] = true
			edges[owner] = target
			next = target
			found = true
			break
		}
		if !found {
			break
		}
	}
	seenCNAME := map[string]bool{}
	for _, rr := range r.Answer {
		owner, er := Domain(rr.Header().Name)
		if er != nil || !allowed[owner] || m.privateName(owner) || rr.Header().Class != dns.ClassINET || rr.Header().Rrtype != e.plan.question.Qtype && rr.Header().Rrtype != dns.TypeCNAME {
			return nil, ErrProtocol
		}
		if cname, ok := rr.(*dns.CNAME); ok {
			target, er := Domain(cname.Target)
			if er != nil || edges[owner] != target || seenCNAME[owner] {
				return nil, ErrProtocol
			}
			seenCNAME[owner] = true
		} else if edges[owner] != "" {
			return nil, ErrProtocol
		}
	}
	if len(r.Ns) > 1 {
		return nil, ErrProtocol
	}
	for _, rr := range r.Ns {
		soa, ok := rr.(*dns.SOA)
		if !ok {
			return nil, ErrProtocol
		}
		zone, er := Domain(soa.Hdr.Name)
		if er != nil || soa.Hdr.Class != dns.ClassINET || !dns.IsSubDomain(zone, next) || m.privateName(zone) {
			return nil, ErrProtocol
		}
	}
	r.Id = e.plan.clientID
	r.Question = []dns.Question{e.plan.question}
	r.Extra = nil
	r.AuthenticatedData = false
	r.CheckingDisabled = false
	r.Authoritative = false
	r.RecursionAvailable = true
	maximum := v.Projection.Config.TTL
	if r.Rcode == dns.RcodeNameError || len(r.Answer) == 0 {
		maximum = min(maximum, v.Projection.Config.NegativeTTL)
	}
	for _, section := range [][]dns.RR{r.Answer, r.Ns} {
		for _, rr := range section {
			rr.Header().Ttl = min(rr.Header().Ttl, maximum)
			if soa, ok := rr.(*dns.SOA); ok {
				soa.Minttl = min(soa.Minttl, v.Projection.Config.NegativeTTL)
			}
		}
	}
	return r, nil
}
