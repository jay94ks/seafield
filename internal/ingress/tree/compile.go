// SPDX-License-Identifier: Apache-2.0

package tree

import "sort"

// Children are the children of node id as a Routable sees them: named
// ones by key, then patterns in order, then the wildcard (key "*").
func (v *View) Children(id string) []ChildRef {
	n := v.Nodes[id]
	if n == nil {
		return nil
	}
	var out []ChildRef
	keys := make([]string, 0, len(n.Named))
	for k := range n.Named {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, v.childRef(n.Named[k], k))
	}
	for _, p := range n.Patterns {
		out = append(out, v.childRef(p, v.tree.Slots[p].Address.String()))
	}
	if n.Wildcard != "" {
		out = append(out, v.childRef(n.Wildcard, "*"))
	}
	return out
}

func (v *View) childRef(id, key string) ChildRef {
	_, slot := v.tree.Slots[id]
	return ChildRef{ID: id, Key: key, Slot: slot}
}

// CompileNode builds the handler of the Routable at node id with its
// resolved kind (nil when the node is not code-driven). The kind must be
// registered on this node.
func (v *View) CompileNode(id string) (Handler, Kind, error) {
	n := v.Nodes[id]
	if n == nil || n.Point == nil || n.Point.Routable == nil {
		return nil, Kind{}, nil
	}
	ref := n.Point.Routable
	k, ok := ParseKind(ref.Resolved)
	if !ok || !k.Exact() {
		return nil, k, refuse(CodeRoutableUnknown, n.Address.String(), "kind %q", ref.Resolved)
	}
	r, ok := Lookup(k)
	if !ok {
		return nil, k, refuse(CodeRoutableUnknown, n.Address.String(), "kind %q is not on this node", ref.Resolved)
	}
	exact := ref.Kind == ref.Resolved
	h, _, err := r.Compile(ref.Config, v.Children(id), exact)
	return h, k, err
}
