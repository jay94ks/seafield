// SPDX-License-Identifier: Apache-2.0

package tree

import "encoding/json"

// VPNEntrances is the virtual apps book as admission reads it (the tree
// package does not import it, so the check stays a pure function of the tree
// and the book).
type VPNEntrances interface {
	// Entrance says whether node may be an entrance of tenant's virtual app.
	Entrance(tenant, app, node string) VPNEntrance
}

// VPNEntrance is the answer of VPNEntrances.
type VPNEntrance uint8

const (
	// VPNNoApp: the tenant has no such virtual app (another tenant's app is
	// the same answer: it is not named).
	VPNNoApp VPNEntrance = iota
	// VPNNotEntrance: the app exists and its entrances do not list the node.
	VPNNotEntrance
	// VPNEntranceOK: the node is an entrance of the app.
	VPNEntranceOK
)

// The refusal texts of a VPN seat. They are committed (FSM) texts: fixed,
// naming no tenant, app, node or grant of anyone.
const (
	VPNTextNoApp      = "ingress: the tenant has no such virtual app"
	VPNTextNotGateway = "ingress: the node is not an entrance of the virtual app"
	VPNTextSeatTaken  = "ingress: the virtual app already has a seat on this node"
	VPNTextNoTenant   = "ingress: a VPN seat is written for a tenant"
	VPNTextNoName     = "ingress: a VPN seat names its virtual app"
)

// VPNApp is the virtual app a VPN seat's Routable config names, "" when it
// names none or the config does not read.
func VPNApp(config json.RawMessage) string {
	var c struct{ App string }
	if len(config) == 0 || json.Unmarshal(config, &c) != nil {
		return ""
	}
	return c.App
}

func isVPN(r *RoutableRef) bool {
	if r == nil {
		return false
	}
	k, ok := ParseKind(r.Resolved)
	return ok && k.Family() == FamilyVPN
}

// admitVPN checks a VPN seat the acting person is about to set on p: the
// virtual app is the tenant's, the seat's node is one of its entrances and
// no other seat of that app is on the node. The port permit already held
// when the seat was created (admitL4). Editing a seat that keeps its app
// does not check again, so a changed entrance list never strands a record
// the tenant must still be able to edit or delete.
func (a *applier) admitVPN(p Point, next *RoutableRef) error {
	if !isVPN(next) {
		return nil
	}
	at := p.Address.String()
	app := VPNApp(next.Config)
	if app == "" {
		return refuse(CodeInvalid, at, VPNTextNoName)
	}
	if isVPN(p.Routable) && VPNApp(p.Routable.Config) == app {
		return nil
	}
	tenant := p.Owner.Tenant
	if tenant == "" {
		return refuse(CodeVPNNotPermitted, at, VPNTextNoTenant)
	}
	var verdict VPNEntrance
	if a.actor.VPN != nil {
		verdict = a.actor.VPN.Entrance(tenant, app, p.Address.Node)
	}
	switch verdict {
	case VPNNoApp:
		a.note("virtual app " + app + " of tenant " + tenant + " does not exist")
		return refuse(CodeVPNNotPermitted, at, VPNTextNoApp)
	case VPNNotEntrance:
		a.note("node " + p.Address.Node + " is not an entrance of virtual app " + app + " of tenant " + tenant)
		return refuse(CodeVPNNotPermitted, at, VPNTextNotGateway)
	}
	for id, q := range a.t.Points {
		if id != p.ID && q.Address.Node == p.Address.Node && q.Owner.Tenant == tenant && isVPN(q.Routable) && VPNApp(q.Routable.Config) == app {
			a.note("virtual app " + app + " of tenant " + tenant + " already has the seat " + q.Address.String())
			return refuse(CodeVPNNotPermitted, at, VPNTextSeatTaken)
		}
	}
	return nil
}

func (a *applier) note(s string) {
	if a.actor.Note != nil {
		a.actor.Note(s)
	}
}
