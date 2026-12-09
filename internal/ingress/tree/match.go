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
	for {
		m.Chain = append(m.Chain, n.ID)
		if routableNode(n) {
			m.Routable, m.Rest = n.ID, joinPath(seg)
			return m
		}
		next, used := v.pathChild(n, seg)
		if next == "" {
			return m
		}
		if _, isSlot := v.tree.Slots[next]; isSlot {
			m.Slot = next
			m.Rest = joinPath(seg[used:])
			return m
		}
		n = v.Nodes[next]
		seg = seg[used:]
	}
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
