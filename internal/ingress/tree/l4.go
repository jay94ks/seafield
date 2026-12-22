// SPDX-License-Identifier: Apache-2.0

package tree

// PortGrants is the administrator's port permit book as admission reads it
// (permit.PortBook): the tree package does not import it, so the check stays
// a pure function of the tree and the grants.
type PortGrants interface {
	Allows(tenant, node string, port uint16) bool
	// Checked says what the tenant holds on the node, for the reason log.
	Checked(tenant, node string) string
}

// AdmitL4 is the admission of a tcp or udp seat for tenant: the seat must be
// an L4 address and the tenant must hold the port on that node (Jay
// 2026-12-14: tcp and udp have no host to be granted by, so an
// administrator grants port ranges). The refusal text is fixed and names no
// grant of anyone else; detail is for the node's log, with the tenant, node,
// port and the grants that were checked. HTTP addresses are not admitted
// here: domain ownership decides those.
func AdmitL4(tenant string, a Address, grants PortGrants) (detail string, err error) {
	at := a.String()
	if !a.L4() {
		return "the address is not an L4 seat", refuse(CodeInvalid, at, "not an L4 seat")
	}
	if len(a.Ports) != 1 {
		return "an L4 seat has exactly one port", refuse(CodeInvalid, at, "an L4 seat has exactly one port")
	}
	if grants == nil || !grants.Allows(tenant, a.Node, a.Ports[0]) {
		detail = "tenant " + tenant + " may not use " + a.Proto + " port " + itoa(int(a.Ports[0])) + " on node " + a.Node
		if grants != nil {
			detail += ": " + grants.Checked(tenant, a.Node)
		}
		return detail, refuse(CodePortNotPermitted, at, "no port grant covers this seat")
	}
	return "", nil
}
