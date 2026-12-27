// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"slices"
	"strings"
)

// Match is where a request landed.
type Match struct {
	// Slot is the slot that answers ("" when nothing matched: 404).
	Slot string
	// Chain is the mappables passed, from the domain down (for on/off,
	// error rules and inherited settings, read child to parent).
	Chain []string
	// Rest is the path left for the target (after the slot's own part).
	Rest string
	// Port is the port group node (the request's listener port).
	Port string
	// NoPort is set when the host has no group for the listener port.
	NoPort bool
	// Routable is the code-driven node the request reached ("" when none):
	// its Handler decides from here (Rest is the path below it).
	Routable string
}

// routable reports whether n hands requests to a Routable other than the
// built-in host and path kinds.
func routableNode(n *Node) bool {
	if n.Point == nil || n.Point.Routable == nil {
		return false
	}
	k, _ := ParseKind(n.Point.Routable.Resolved)
	return k.Module != "ingress"
}

// Match finds the slot for a request on listener port to host and path.
// Named children win, then patterns in Order, then the wildcard; path
// keys match at `/` boundaries only.
func (v *View) Match(host string, port uint16, path string) Match {
	m := v.match(host, port, path)
	if m.Slot != "" {
		if ok, _ := v.Permitted(m.Slot); !ok {
			// Answers like an unknown path: never a shorter prefix or a
			// wildcard of another owner. The port stays as for any unknown
			// path: the host itself is still known.
			return Match{Chain: m.Chain, Port: m.Port}
		}
	}
	return m
}

func (v *View) match(host string, port uint16, path string) Match {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	var m Match
	domain := ""
	for d := range v.Domains {
		if under(host, d) && len(d) > len(domain) {
			domain = d
		}
	}
	if domain == "" {
		return m
	}
	n := v.Nodes[v.Domains[domain]]
	rest := hostLabels(host)[len(hostLabels(domain)):]
	for {
		m.Chain = append(m.Chain, n.ID)
		if routableNode(n) {
			m.Routable, m.Rest = n.ID, path
			return m
		}
		if n.Point != nil && n.Point.Pending {
			return Match{Chain: m.Chain}
		}
		if len(rest) == 0 {
			break
		}
		next, used := v.hostChild(n, rest)
		if next == "" {
			return m
		}
		if _, isSlot := v.tree.Slots[next]; isSlot {
			m.Slot, m.Rest = next, path
			return m
		}
		if next == n.ID { // alias
			rest = rest[used:]
			continue
		}
		n = v.Nodes[next]
		rest = rest[used:]
	}
	// endpoint host: port group
	if n.Ports == nil {
		if n.Wildcard != "" {
			m.Slot, m.Rest = n.Wildcard, path
		}
		return m
	}
	group := ""
	found := false
	for k, id := range n.Ports {
		pn := v.Nodes[id]
		ports := pn.Address.Ports
		if k == "" {
			ports = DefaultPorts
		}
		if slices.Contains(ports, port) {
			group, found = id, true
			break
		}
	}
	if !found {
		m.NoPort = true
		return m
	}
	m.Port = group
	pn := v.Nodes[group]
	m.Chain = append(m.Chain, pn.ID)
	// A Routable on the port group itself takes the whole path (a
	// registry at an authority with a port other than 443).
	if routableNode(pn) {
		m.Routable, m.Rest = pn.ID, path
		return m
	}
	n = v.Nodes[pn.Path]
	seg := segments(path)
	// above is the path steps passed, for the fallback to a `*` above a
	// middle step no child of which matched.
	var above []pathStep
	for {
		m.Chain = append(m.Chain, n.ID)
		if routableNode(n) {
			m.Routable, m.Rest = n.ID, joinPath(seg)
			return m
		}
		next, used := v.pathChild(n, seg)
		if next == "" {
			return v.upperWildcard(m, n, above)
		}
		if _, isSlot := v.tree.Slots[next]; isSlot {
			m.Slot = next
			m.Rest = joinPath(seg[used:])
			return m
		}
		above = append(above, pathStep{node: n, chain: len(m.Chain), seg: seg})
		n = v.Nodes[next]
		seg = seg[used:]
	}
}

// pathStep is one path node the walk passed: the length of the chain up to
// and including it, and the segments left at it.
type pathStep struct {
	node  *Node
	chain int
	seg   []string
}

// upperWildcard answers a request that ended at the path node n with no child
// matching. An automatic middle step (no Point: nobody pinned or delegated
// it) sends the request to the nearest `*` above it, as if the request had
// matched that `*` directly: the chain ends at the node holding it and the
// rest is the path below that node. A step with a Point still answers 404, and
// the search stops at a Point: it considers that Point's own `*` and goes no
// higher. Patterns above are not tried again, only `*`.
func (v *View) upperWildcard(m Match, n *Node, above []pathStep) Match {
	if n.Point != nil {
		return m
	}
	for at := len(above) - 1; at >= 0; at-- {
		a := above[at]
		if _, isSlot := v.tree.Slots[a.node.Wildcard]; isSlot {
			return Match{Slot: a.node.Wildcard, Chain: slices.Clone(m.Chain[:a.chain]), Rest: joinPath(a.seg), Port: m.Port}
		}
		if a.node.Point != nil {
			break
		}
	}
	return m
}

// hostChild picks the child for the remaining labels (from the top).
func (v *View) hostChild(n *Node, rest []string) (string, int) {
	best, bestLen := "", 0
	for key, id := range n.Named {
		k := hostLabels(key)
		if len(k) <= len(rest) && slices.Equal(k, rest[:len(k)]) && len(k) > bestLen {
			best, bestLen = id, len(k)
		}
	}
	if best != "" {
		return best, bestLen
	}
	for _, id := range n.Patterns {
		rel := strings.TrimSuffix(v.tree.Slots[id].Address.Host, "."+n.Address.Host)
		k := hostLabels(rel)
		if len(k) != len(rest) {
			continue
		}
		ok := true
		for i := range k {
			if !MatchSegment(k[i], rest[i]) {
				ok = false
				break
			}
		}
		if ok {
			return id, len(rest)
		}
	}
	if n.Wildcard != "" {
		return n.Wildcard, len(rest)
	}
	return "", 0
}

// pathChild picks the child for the remaining segments.
func (v *View) pathChild(n *Node, rest []string) (string, int) {
	best, bestLen := "", 0
	for key, id := range n.Named {
		k := strings.Split(key, "/")
		if len(k) <= len(rest) && slices.Equal(k, rest[:len(k)]) && len(k) > bestLen {
			best, bestLen = id, len(k)
		}
	}
	if best != "" {
		return best, bestLen
	}
	if len(rest) > 0 {
		for _, id := range n.Patterns {
			seg := v.tree.Slots[id].Address.Segments()
			if MatchSegment(seg[len(seg)-1], rest[0]) {
				return id, 1
			}
		}
	}
	if n.Wildcard != "" {
		return n.Wildcard, 0
	}
	return "", 0
}

// Placement is the Placement that holds for a match: the nearest one
// set on a point of its chain, child to parent; nil when none is set
// (every ingress node serves it).
func (v *View) Placement(m Match) []Place {
	for at := len(m.Chain) - 1; at >= 0; at-- {
		if n := v.Nodes[m.Chain[at]]; n != nil && n.Point != nil && len(n.Point.Placement) > 0 {
			return n.Point.Placement
		}
	}
	return nil
}

// Placed is the one judgment of where a match is served, shared by the
// ingress runtime (which answers it) and the certificate key read (which
// hands that node the key): no Placement means every node; otherwise a
// Place naming the node (or any node) and the gateway (or any gateway).
// gateway "" stands for a gateway the caller cannot name (a node.yaml
// gateway the cluster has no record of): the node must be named.
func (v *View) Placed(m Match, node, gateway string) bool {
	places := v.Placement(m)
	if places == nil {
		return true
	}
	for _, p := range places {
		if (p.Node == "" || p.Node == node) && (p.Gateway == "" || gateway == "" || p.Gateway == gateway) {
			return true
		}
	}
	return false
}

// CertificateHolder reports whether node may hold the TLS key for host:
// the tree answers host on a Secured port, and either the Placement there
// names the node, or (no Placement) one of the node's committed gateways
// (kind → ports) listens on that port. A node.yaml gateway the cluster
// has no record of gets the key only when the Placement names its node.
func (v *View) CertificateHolder(host, node string, gateways map[string][]uint16) bool {
	ports := map[uint16]bool{}
	for _, p := range DefaultPorts {
		ports[p] = true
	}
	for _, n := range v.Nodes {
		for _, p := range n.Address.Ports {
			ports[p] = true
		}
	}
	for _, list := range gateways {
		for _, p := range list {
			ports[p] = true
		}
	}
	for p := range ports {
		m := v.Match(host, p, "/")
		if m.Port == "" || !v.tree.PortSettings(v.Nodes[m.Port].Address, p).Secured {
			continue
		}
		if v.Placement(m) != nil {
			if v.Placed(m, node, "") {
				return true
			}
			continue
		}
		for _, list := range gateways {
			if slices.Contains(list, p) {
				return true
			}
		}
	}
	return false
}

// Hosts lists every concrete host the tree names (points and slots,
// sorted); a pattern host names none.
func (v *View) Hosts() []string {
	seen := map[string]bool{}
	var out []string
	add := func(h string) {
		if h != "" && !hostPattern(h) && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	for _, p := range v.tree.Points {
		add(p.Address.Host)
	}
	for _, s := range v.tree.Slots {
		if !s.Internal {
			add(s.Address.Host)
		}
	}
	slices.Sort(out)
	return out
}

// CertificateHolderDomain reports whether node may hold the TLS key for host
// when host is a registered domain, or any name under one, and no route names
// it (the cluster's own error page answers it): the Placement of the nearest
// host point at or above the name, else the domain's, names the node when one
// is set (none is required), and one of the node's committed gateways listens
// on a secured port of the domain. The certificate itself must still cover
// host (the caller checks Serves). A host point that is only requested
// (Pending) is skipped; a disabled one still limits (hostPlacements). Names a
// route reaches are decided by CertificateHolder alone.
func (v *View) CertificateHolderDomain(host, node string, gateways map[string][]uint16) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	domain, ok := v.registeredHostDomain(host)
	if !ok {
		return false
	}
	for _, places := range v.hostPlacements(host) {
		if !placesName(places, node) {
			return false
		}
	}
	for _, list := range gateways {
		for _, p := range list {
			if v.tree.PortSettings(Address{Host: domain}, p).Secured {
				return true
			}
		}
	}
	return false
}

func placesName(places []Place, node string) bool {
	for _, p := range places {
		if p.Node == "" || p.Node == node {
			return true
		}
	}
	return false
}

// hostPlacements are the Placements that all must name a node for it to hold
// the key of host: the nearest enabled host point at or above the name that
// sets one (child to parent along what the tree has for it), and before it
// the Placement of every disabled point on the way, which can only narrow:
// turning a host off never sends its key to more nodes. A Pending point is an
// unapproved request and is skipped. Nil when none sets one.
func (v *View) hostPlacements(host string) [][]Place {
	var out [][]Place
	chain := v.match(host, 0, "/").Chain
	for at := len(chain) - 1; at >= 0; at-- {
		n := v.Nodes[chain[at]]
		if n == nil || n.Point == nil || len(n.Point.Placement) == 0 || n.Point.Pending {
			continue
		}
		if a := n.Point.Address; len(a.Ports) != 0 || a.Node != "" || (a.Path != "" && a.Path != "/") {
			continue
		}
		out = append(out, n.Point.Placement)
		if n.Point.Disabled == nil {
			break
		}
	}
	return out
}

// registeredHostDomain is the deepest registered domain host is, or sits
// under at any depth.
func (v *View) registeredHostDomain(host string) (string, bool) {
	for h := host; h != ""; {
		if _, ok := v.Domains[h]; ok {
			return h, true
		}
		i := strings.IndexByte(h, '.')
		if i < 0 {
			break
		}
		h = h[i+1:]
	}
	return "", false
}

// CertificateHolderForDomains is CertificateHolderFor over the registered
// domain apexes: a wildcard or apex certificate that covers one.
func (v *View) CertificateHolderForDomains(covers func(host string) bool, node string, gateways map[string][]uint16) bool {
	for d := range v.Domains {
		if covers(d) && v.CertificateHolderDomain(d, node, gateways) {
			return true
		}
	}
	return false
}

// RegisteredHost reports whether host is a registered domain or a name under
// one, at any depth.
func (v *View) RegisteredHost(host string) bool {
	_, ok := v.registeredHostDomain(strings.TrimSuffix(strings.ToLower(host), "."))
	return ok
}

// CertificateHolderFor reports whether node may hold the key of a
// certificate: it may serve any host the certificate covers (covers), by the
// CertificateHolder judgment. A host named in the tree under its own port or
// Placement does not decide for the other hosts the same certificate covers.
func (v *View) CertificateHolderFor(covers func(host string) bool, node string, gateways map[string][]uint16) bool {
	for _, h := range v.Hosts() {
		if covers(h) && v.CertificateHolder(h, node, gateways) {
			return true
		}
	}
	return false
}

// SlotPlacement is the Placement that holds for slot: the nearest one set on
// the slot's point or above it, child to parent; nil when none is set. It is
// Placement for a slot named by ID instead of a request match.
func (v *View) SlotPlacement(slot string) []Place {
	for id, hops := v.SlotParent[slot], 0; id != "" && hops < 64; hops++ {
		n := v.Nodes[id]
		if n == nil {
			return nil
		}
		if n.Point != nil && len(n.Point.Placement) > 0 {
			return n.Point.Placement
		}
		id = n.Parent
	}
	return nil
}
