// SPDX-License-Identifier: Apache-2.0

package tree

// IsPassthrough reports whether p is the point of a TLS passthrough seat: a
// port point whose Routable is of the passthrough family.
func (p Point) IsPassthrough() bool {
	if p.Kind != PointPort || p.Routable == nil {
		return false
	}
	k, ok := ParseKind(p.Routable.Resolved)
	return ok && k.Family() == FamilyPassthrough
}

// Passthrough says whether m, the match of a host on a gateway port, reached
// a TLS passthrough seat, and the seat's address (its point's and its slot's
// address text, the key the node serves it under). A host on a port is either
// passed through or terminated, so a match that reached the seat's slot is
// passed through whatever else the tree says of the host.
func (v *View) Passthrough(m Match) (string, bool) {
	if m.Port == "" || m.Slot == "" {
		return "", false
	}
	n := v.Nodes[m.Port]
	if n == nil || n.Point == nil || !n.Point.IsPassthrough() {
		return "", false
	}
	return n.Point.Address.String(), true
}
