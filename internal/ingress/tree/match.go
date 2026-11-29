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
