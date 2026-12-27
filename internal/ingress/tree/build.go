// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"slices"
	"sort"
	"strings"
)

// Node is one mappable of the built tree: an explicit Point or one the
// split made (Point nil, ID derived from its address so every node gets the
// same one).
type Node struct {
	ID      string
	Kind    string
	Address Address
	Point   *Point
	Parent  string
	// Implicit marks the default port group of a host that uses no other
	// group, and a path root with nothing but its children: shown folded.
	Implicit bool
	// Named children by key (host labels joined by "." or path segments
	// joined by "/"), each a node ID or a slot ID.
	Named map[string]string
	// Patterns are pattern slots in match order.
	Patterns []string
	// Wildcard is the fallback slot (`*`, or the slot at this node's own
	// address); "" when none.
	Wildcard string
	// Ports are the port group nodes of a host endpoint, by PortKey.
	Ports map[string]string
	// Path is the path root node of a port group node.
	Path string
}

// View is the built tree of one Tree.
type View struct {
	Nodes map[string]*Node
	// Domains are the top-level host nodes by host.
	Domains map[string]string
	// SlotParent is each served slot's node.
	SlotParent map[string]string
	// Orphans are slots no registered domain covers.
	Orphans []string
	// unpermitted are the slots whose owner no longer holds the place
	// (permit.go); they never serve.
	unpermitted map[string]string
	tree        Tree
}

// Tree is the records the view was built from.
func (v *View) Tree() Tree { return v.tree }

// Build computes the shape: hosts split at dot boundaries and paths at `/`
// boundaries only where they diverge, explicit points never merge.
func Build(t Tree) *View {
	v := &View{Nodes: map[string]*Node{}, Domains: map[string]string{}, SlotParent: map[string]string{}, tree: t}
	domains := []string{}
	for _, p := range t.Points {
		if p.Kind == PointHost && p.Domain {
			domains = append(domains, p.Address.Host)
		}
	}
	sort.Slice(domains, func(i, j int) bool {
		return len(domains[i]) > len(domains[j]) || len(domains[i]) == len(domains[j]) && domains[i] < domains[j]
	})
	domainOf := func(h string) string {
		for _, d := range domains {
			if under(h, d) {
				return d
			}
		}
		return ""
	}
	// group the records by domain
	type group struct {
		hosts    map[string]bool // concrete endpoint hosts
		patterns []string        // host-level pattern / wildcard slots
	}
	groups := map[string]*group{}
	for _, d := range domains {
		groups[d] = &group{hosts: map[string]bool{d: true}}
	}
	hostSlots := map[string][]string{} // host → slots under it
	for _, p := range t.Points {
		if d := domainOf(p.Address.Host); d != "" {
			groups[d].hosts[p.Address.Host] = true
		}
	}
	slotIDs := sortedKeys(t.Slots)
	for _, id := range slotIDs {
		s := t.Slots[id]
		if s.Internal {
			continue
		}
		d := domainOf(hostBase(s.Address.Host))
		if d == "" {
			v.Orphans = append(v.Orphans, id)
			continue
		}
		if hostPattern(s.Address.Host) {
			groups[d].patterns = append(groups[d].patterns, id)
			continue
		}
		groups[d].hosts[s.Address.Host] = true
		hostSlots[s.Address.Host] = append(hostSlots[s.Address.Host], id)
	}
	for _, d := range domains {
		g := groups[d]
		v.Domains[d] = v.buildHosts(t, d, g.hosts, g.patterns, hostSlots)
	}
	v.computePermits()
	return v
}

// hostPattern reports whether some label of h is a pattern.
func hostPattern(h string) bool {
	for _, l := range strings.Split(h, ".") {
		if IsPattern(l) {
			return true
		}
	}
	return false
}

// hostBase is h without its pattern labels (`*.cdn.example.com` →
// `cdn.example.com`).
func hostBase(h string) string {
	l := strings.Split(h, ".")
	i := 0
	for i < len(l) && IsPattern(l[i]) {
		i++
	}
	return strings.Join(l[i:], ".")
}

func (v *View) point(kind string, a Address) *Point {
	if p, ok := v.tree.Points[PointID(kind, a)]; ok {
		return &p
	}
	return nil
}

func (v *View) node(kind string, a Address, parent string) *Node {
	id := PointID(kind, a)
	n := &Node{ID: id, Kind: kind, Address: a, Point: v.point(kind, a), Parent: parent, Named: map[string]string{}}
	v.Nodes[id] = n
	return n
}

// buildHosts builds domain d's host nodes and returns the domain node ID.
func (v *View) buildHosts(t Tree, d string, hosts map[string]bool, patterns []string, hostSlots map[string][]string) string {
	dl := len(hostLabels(d))
	// keys are the label sequences below d
	keys := [][]string{}
	for h := range hosts {
		if h != d {
			keys = append(keys, hostLabels(h)[dl:])
		}
	}
	var walk func(prefix []string, parent string, keys [][]string) string
	walk = func(prefix []string, parent string, keys [][]string) string {
		host := hostFromLabels(append(hostLabels(d), prefix...))
		n := v.node(PointHost, Address{Host: host}, parent)
		if hosts[host] {
			v.buildPorts(n, hostSlots[host])
		}
		if n.Point != nil {
			for _, a := range n.Point.Aliases {
				n.Named[a] = n.ID
			}
		}
		for first, sub := range byFirst(keys) {
			// compress: extend while one next label and the prefix is no endpoint
			key := []string{first}
			rest := sub
			for {
				h := hostFromLabels(append(append(hostLabels(d), prefix...), key...))
				if hosts[h] || len(rest) == 0 {
					break
				}
				nexts := byFirst(rest)
				if len(nexts) != 1 {
					break
				}
				var only string
				for k := range nexts {
					only = k
				}
				key = append(key, only)
				rest = nexts[only]
			}
			label := hostFromLabels(key)
			child := walk(append(slices.Clone(prefix), key...), n.ID, rest)
			n.Named[label] = child
		}
		return n.ID
	}
	root := walk(nil, "", keys)
	// host pattern and wildcard slots hang under the node of their base
	for _, id := range patterns {
		s := t.Slots[id]
		base := hostBase(s.Address.Host)
		nid := PointID(PointHost, Address{Host: base})
		n, ok := v.Nodes[nid]
		if !ok {
			n = v.Nodes[root]
		}
		rel := strings.TrimSuffix(s.Address.Host, "."+n.Address.Host)
		if rel == "*" {
			n.Wildcard = id
		} else {
			n.Patterns = append(n.Patterns, id)
		}
		v.SlotParent[id] = n.ID
	}
	for _, n := range v.Nodes {
		v.sortPatterns(n)
	}
	return root
}

// byFirst groups label (or segment) sequences by their first element; the
// sequence that is the element alone keeps an empty rest.
func byFirst(keys [][]string) map[string][][]string {
	out := map[string][][]string{}
	for _, k := range keys {
		if len(k) == 0 {
			continue
		}
		rest := k[1:]
		if len(rest) == 0 {
			if _, ok := out[k[0]]; !ok {
				out[k[0]] = nil
			}
			continue
		}
		out[k[0]] = append(out[k[0]], rest)
	}
	return out
}

// buildPorts hangs the port groups and path trees of endpoint host n.
func (v *View) buildPorts(n *Node, slots []string) {
	byPort := map[string][]string{}
	keys := map[string]Address{}
	for _, id := range slots {
		a := v.tree.Slots[id].Address
		byPort[a.PortKey()] = append(byPort[a.PortKey()], id)
		keys[a.PortKey()] = Address{Host: a.Host, Ports: a.Ports, Path: "/"}
	}
	for _, p := range v.tree.Points {
		if (p.Kind == PointPort || p.Kind == PointPath) && p.Address.Host == n.Address.Host {
			if _, ok := keys[p.Address.PortKey()]; !ok {
				keys[p.Address.PortKey()] = Address{Host: p.Address.Host, Ports: p.Address.Ports, Path: "/"}
			}
		}
	}
	if len(keys) == 0 {
		return
	}
	n.Ports = map[string]string{}
	for _, k := range sortedKeys(keys) {
		a := keys[k]
		pn := v.node(PointPort, a, n.ID)
		pn.Implicit = k == "" && len(keys) == 1 && pn.Point == nil
		n.Ports[k] = pn.ID
		pn.Path = v.buildPath(pn, a, byPort[k])
	}
}

// buildPath builds the path tree of one port group and returns its root.
func (v *View) buildPath(port *Node, base Address, slots []string) string {
	// required branch points: explicit path points and pattern parents
	required := map[string]bool{"/": true}
	for _, p := range v.tree.Points {
		if p.Kind == PointPath && p.Address.Endpoint() == base.Endpoint() {
			required[p.Address.Path] = true
		}
	}
	leaves := map[string]string{} // path → slot (named, or the slot at a node)
	var patterned []string
	for _, id := range slots {
		s := v.tree.Slots[id]
		seg := s.Address.Segments()
		if len(seg) > 0 && IsPattern(seg[len(seg)-1]) {
			required[joinPath(seg[:len(seg)-1])] = true
			patterned = append(patterned, id)
			continue
		}
		leaves[s.Address.Path] = id
	}
	keys := [][]string{}
	for p := range required {
		keys = append(keys, segments(p))
	}
	for p := range leaves {
		keys = append(keys, segments(p))
	}
	// a node is required, or where keys diverge, or a leaf with keys below
	isNode := func(prefix []string, below [][]string) bool {
		p := joinPath(prefix)
		if required[p] {
			return true
		}
		if len(byFirst(below)) >= 2 {
			return true
		}
		_, leaf := leaves[p]
		return leaf && len(below) > 0
	}
	var walk func(prefix []string, parent string, below [][]string) string
	walk = func(prefix []string, parent string, below [][]string) string {
		a := Address{Host: base.Host, Ports: base.Ports, Path: joinPath(prefix)}
		n := v.node(PointPath, a, parent)
		if id, ok := leaves[a.Path]; ok {
			n.Wildcard = id
			v.SlotParent[id] = n.ID
		}
		for first, sub := range byFirst(below) {
			key := []string{first}
			rest := sub
			for {
				cur := append(slices.Clone(prefix), key...)
				if isNode(cur, rest) || len(rest) == 0 {
					break
				}
				nexts := byFirst(rest)
				var only string
				for k := range nexts {
					only = k
				}
				key = append(key, only)
				rest = nexts[only]
			}
			cur := append(slices.Clone(prefix), key...)
			label := strings.Join(key, "/")
			if isNode(cur, rest) {
				n.Named[label] = walk(cur, n.ID, rest)
				continue
			}
			if id, ok := leaves[joinPath(cur)]; ok {
				n.Named[label] = id
				v.SlotParent[id] = n.ID
			}
		}
		return n.ID
	}
	var below [][]string
	for _, k := range keys {
		if len(k) > 0 {
			below = append(below, k)
		}
	}
	root := walk(nil, port.ID, dedupe(below))
	for _, id := range patterned {
		s := v.tree.Slots[id]
		seg := s.Address.Segments()
		parent := Address{Host: base.Host, Ports: base.Ports, Path: joinPath(seg[:len(seg)-1])}
		n := v.Nodes[PointID(PointPath, parent)]
		if seg[len(seg)-1] == "*" {
			n.Wildcard = id
		} else {
			n.Patterns = append(n.Patterns, id)
		}
		v.SlotParent[id] = n.ID
	}
	rn := v.Nodes[root]
	rn.Implicit = rn.Point == nil && rn.Wildcard == "" && len(rn.Patterns) == 0
	return root
}

func dedupe(keys [][]string) [][]string {
	seen := map[string]bool{}
	var out [][]string
	for _, k := range keys {
		s := strings.Join(k, "/")
		if !seen[s] {
			seen[s] = true
			out = append(out, k)
		}
	}
	return out
}

func (v *View) sortPatterns(n *Node) {
	sort.SliceStable(n.Patterns, func(i, j int) bool {
		a, b := v.tree.Slots[n.Patterns[i]], v.tree.Slots[n.Patterns[j]]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.ID < b.ID
	})
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
