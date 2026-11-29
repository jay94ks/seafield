// SPDX-License-Identifier: Apache-2.0

package netpolicy

import (
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
)

// Kind is the form of one entry.
type Kind uint8

const (
	// Addr is one address ("203.0.113.10"); on every port in a deny.
	Addr Kind = 1 << iota
	// AddrPort is an address and port ("1.1.1.1:53", "[2001:db8::1]:53").
	AddrPort
	// Prefix is a masked range ("198.51.100.0/24").
	Prefix
	// Domain is one name ("api.example.com") or every name below one
	// ("*.example.com", not example.com itself).
	Domain
	// Server is each server's own resolver (DNS only, Jay 23:27 KST).
	Server
)

// Kinds is a set of Kind.
type Kinds uint8

func (k Kinds) has(kind Kind) bool { return Kinds(kind)&k != 0 }

// ServerEntry is the text of the Server entry.
const ServerEntry = "server"

// Entry is one parsed, canonical entry. Entries are comparable: two
// entries are the same exactly when they are ==.
type Entry struct {
	Kind Kind
	// Prefix holds the address of Addr and AddrPort entries as a single-
	// address range, and the range of Prefix entries.
	Prefix netip.Prefix
	Port   uint16 // AddrPort only
	// Name is the lower-case A-label name of a Domain entry, without the
	// "*." of a wildcard and without a trailing dot.
	Name     string
	Wildcard bool
}

// String is the canonical text Parse reads back to the same Entry.
func (e Entry) String() string {
	switch e.Kind {
	case Addr:
		return e.Prefix.Addr().String()
	case AddrPort:
		return netip.AddrPortFrom(e.Prefix.Addr(), e.Port).String()
	case Prefix:
		return e.Prefix.String()
	case Domain:
		if e.Wildcard {
			return "*." + e.Name
		}
		return e.Name
	case Server:
		return ServerEntry
	}
	return ""
}

// AddrPort is the address and port of an AddrPort entry.
func (e Entry) AddrPort() netip.AddrPort { return netip.AddrPortFrom(e.Prefix.Addr(), e.Port) }

// Lists names the two lists of a level.
type List uint8

const (
	Allow List = iota + 1
	Deny
)

func (l List) String() string {
	if l == Deny {
		return "deny"
	}
	return "allow"
}

// Grammar is what one feature accepts at each level and list.
type Grammar struct {
	// Allow and Deny are the kinds each level accepts in that list; a
	// level missing from the map has no such list.
	Allow, Deny map[Level]Kinds
	// DefaultPort turns an allowed Addr into an AddrPort on this port
	// (DNS: 53). 0 keeps addresses as written.
	DefaultPort uint16
	// IPv4Only refuses IPv6 entries (egress until IPv6 egress exists).
	IPv4Only bool
	// AllowLimit and DenyLimit are how many entries one level may hold in
	// that list; 0 is no limit (egress, Jay 23:22 KST).
	AllowLimit, DenyLimit int
	// Ordered keeps the allowed list in the order written and lets a
	// delta reorder it (DNS asks upstreams in order).
	Ordered bool
}

// DNS is the grammar of upstream DNS settings: up to four upstreams per
// level written as an address (port 53) or address:port, the Server entry
// only on the cluster list; up to 32 denies of addresses, address:port,
// ranges or the Server entry on every level.
var DNS = Grammar{
	Allow: map[Level]Kinds{
		Cluster: Kinds(Addr | AddrPort | Server),
		Tenant:  Kinds(Addr | AddrPort),
		Network: Kinds(Addr | AddrPort),
		App:     Kinds(Addr | AddrPort),
	},
	Deny: map[Level]Kinds{
		Cluster: Kinds(Addr | AddrPort | Prefix | Server),
		Tenant:  Kinds(Addr | AddrPort | Prefix | Server),
		Network: Kinds(Addr | AddrPort | Prefix | Server),
		App:     Kinds(Addr | AddrPort | Prefix | Server),
	},
	DefaultPort: 53,
	AllowLimit:  4,
	DenyLimit:   32,
	Ordered:     true,
}

// Egress is the grammar of the app egress allow lists: the app lists one
// address or domain per entry, the tenant and cluster ranges or domains;
// only the tenant and cluster have deny lists. IPv4 only for now, no
// count limit.
var Egress = Grammar{
	Allow: map[Level]Kinds{
		Cluster: Kinds(Addr | Prefix | Domain),
		Tenant:  Kinds(Addr | Prefix | Domain),
		App:     Kinds(Addr | Domain),
	},
	Deny: map[Level]Kinds{
		Cluster: Kinds(Addr | Prefix | Domain),
		Tenant:  Kinds(Addr | Prefix | Domain),
	},
	IPv4Only: true,
}

func (g Grammar) kinds(level Level, list List) (Kinds, bool) {
	m := g.Allow
	if list == Deny {
		m = g.Deny
	}
	k, ok := m[level]
	return k, ok
}

func (g Grammar) limit(list List) int {
	if list == Deny {
		return g.DenyLimit
	}
	return g.AllowLimit
}

// Parse reads one entry written for level and list, makes it canonical and
// checks it against the grammar and, for an allowed entry, the address
// classes. It does not look at denies or other levels.
func (g Grammar) Parse(level Level, list List, s string) (Entry, error) {
	kinds, ok := g.kinds(level, list)
	if !ok {
		return Entry{}, fail(CodeInvalid, s, level.String()+" has no "+list.String()+" list")
	}
	if s == "" || len(s) > 260 || strings.TrimSpace(s) != s {
		return Entry{}, fail(CodeInvalid, s, "empty or padded entry")
	}
	e, err := parseAny(s)
	if err != nil {
		return Entry{}, err
	}
	if e.Kind == Addr && list == Allow && g.DefaultPort != 0 && kinds.has(AddrPort) {
		e = Entry{Kind: AddrPort, Prefix: e.Prefix, Port: g.DefaultPort}
	}
	if !kinds.has(e.Kind) {
		if e.Kind == Prefix {
			// The usual case: a range on a list that takes single
			// addresses (an app's egress list takes no ranges).
			return Entry{}, fail(CodeInvalid, s, "the "+level.String()+" "+list.String()+" list takes no ranges, only single addresses or domains")
		}
		return Entry{}, fail(CodeInvalid, s, "this list does not take this kind of entry")
	}
	if g.IPv4Only && e.Kind&(Addr|AddrPort|Prefix) != 0 && !e.Prefix.Addr().Is4() {
		return Entry{}, fail(CodeInvalid, s, "IPv6 entries are not accepted yet")
	}
	if list == Allow && e.Kind&(Addr|AddrPort|Prefix) != 0 {
		switch ClassifyPrefix(e.Prefix) {
		case Reserved:
			return Entry{}, fail(CodeReserved, s, "reserved range")
		case Private:
			if level != Cluster {
				return Entry{}, fail(CodePrivate, s, "private ranges are cluster-only")
			}
		}
	}
	return e, nil
}

// parseAny reads any entry form; the grammar decides what is allowed.
func parseAny(s string) (Entry, error) {
	if s == ServerEntry {
		return Entry{Kind: Server}, nil
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil || p.Addr().Zone() != "" || p.Addr().Is4In6() {
			return Entry{}, fail(CodeInvalid, s, "not a range")
		}
		if p != p.Masked() {
			return Entry{}, fail(CodeInvalid, s, "range has host bits set")
		}
		return Entry{Kind: Prefix, Prefix: p}, nil
	}
	if a, err := netip.ParseAddr(s); err == nil {
		if a.Zone() != "" || a.Is4In6() {
			return Entry{}, fail(CodeInvalid, s, "zoned or mapped address")
		}
		return Entry{Kind: Addr, Prefix: netip.PrefixFrom(a, a.BitLen())}, nil
	}
	if u, err := netip.ParseAddrPort(s); err == nil {
		a := u.Addr()
		if u.Port() == 0 || a.Zone() != "" || a.Is4In6() {
			return Entry{}, fail(CodeInvalid, s, "bad address and port")
		}
		return Entry{Kind: AddrPort, Prefix: netip.PrefixFrom(a, a.BitLen()), Port: u.Port()}, nil
	}
	return parseDomain(s)
}

// domainProfile is the IDNA profile certstore uses for domains, so a name
// written for egress and for a certificate reads the same.
var domainProfile = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.Transitional(false), idna.VerifyDNSLength(true))

// parseDomain reads "name" or "*.name" into lower-case A-labels without a
// trailing dot (the form sfcli domain uses). The name needs at least two
// labels; "*" may only be the whole first label.
func parseDomain(s string) (Entry, error) {
	name, wild := strings.CutPrefix(s, "*.")
	name = strings.TrimSuffix(name, ".")
	ascii, err := domainProfile.ToASCII(name)
	if err != nil {
		return Entry{}, fail(CodeInvalid, s, "not an address, range or domain")
	}
	ascii = strings.ToLower(ascii)
	labels := strings.Split(ascii, ".")
	if len(ascii) > 253 || len(labels) < 2 {
		return Entry{}, fail(CodeInvalid, s, "not an address, range or domain")
	}
	for _, l := range labels {
		if !ldh(l) {
			return Entry{}, fail(CodeInvalid, s, "not an address, range or domain")
		}
	}
	return Entry{Kind: Domain, Name: ascii, Wildcard: wild}, nil
}

func ldh(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Covers reports whether this deny entry takes out entry e of an allowed
// list wherever it is resolved: the same Server entry, a range holding all
// of e's addresses on e's port (or on every port), or a domain e lies in.
// A deny that covers only part of e (a smaller range, a domain whose
// addresses e's range holds) does not take e out; the enforcing side
// applies it per address with Match.
func (d Entry) Covers(e Entry) bool {
	switch d.Kind {
	case Server:
		return e.Kind == Server
	case Domain:
		if e.Kind != Domain {
			return false
		}
		if !d.Wildcard {
			return !e.Wildcard && e.Name == d.Name
		}
		return e.Name == d.Name && e.Wildcard || strings.HasSuffix(e.Name, "."+d.Name)
	case Addr, Prefix, AddrPort:
		if e.Kind&(Addr|AddrPort|Prefix) == 0 || !covers(d.Prefix, e.Prefix) {
			return false
		}
		return d.Kind != AddrPort || e.Kind == AddrPort && e.Port == d.Port
	}
	return false
}

// MatchAddr reports whether this deny entry blocks address a on port
// (0 when the caller has no port, such as egress).
func (d Entry) MatchAddr(a netip.AddrPort) bool {
	if d.Kind&(Addr|AddrPort|Prefix) == 0 || !d.Prefix.Contains(a.Addr().Unmap()) {
		return false
	}
	return d.Kind != AddrPort || d.Port == a.Port()
}

// MatchName reports whether this deny entry blocks name (lower-case
// A-label, no trailing dot).
func (d Entry) MatchName(name string) bool {
	if d.Kind != Domain {
		return false
	}
	if d.Wildcard {
		return strings.HasSuffix(name, "."+d.Name)
	}
	return name == d.Name
}

// Canonical checks a stored entry: it parses as a kind this level and list
// take and is already in canonical text. Unlike Parse it skips the address
// classes, so a stored entry stays readable if a range is later added to
// ReservedRanges or PrivateRanges; new entries still go through Parse.
func (g Grammar) Canonical(level Level, list List, s string) bool {
	kinds, ok := g.kinds(level, list)
	if !ok {
		return false
	}
	e, err := parseAny(s)
	if err != nil || e.String() != s || !kinds.has(e.Kind) {
		return false
	}
	if e.Kind == Addr && list == Allow && g.DefaultPort != 0 && kinds.has(AddrPort) {
		return false // stored with its port, as Parse writes it
	}
	return !g.IPv4Only || e.Kind&(Addr|AddrPort|Prefix) == 0 || e.Prefix.Addr().Is4()
}
