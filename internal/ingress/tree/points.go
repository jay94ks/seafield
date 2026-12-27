// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

func (a *applier) pointOp(op Op) error {
	switch op.Op {
	case OpAliasAdd, OpAliasRemove:
		v, err := decode[AliasValue](op)
		if err != nil {
			return err
		}
		p, err := a.pointAt(op.Address, PointHost, true)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if strings.Contains(v.Alias, ".") || !validHost(v.Alias+"."+p.Address.Host) || IsPattern(v.Alias) {
			return refuse(CodeInvalid, op.Address, "alias %q", v.Alias)
		}
		p.Aliases = slices.Clone(p.Aliases)
		i := slices.Index(p.Aliases, v.Alias)
		if op.Op == OpAliasAdd {
			if i >= 0 {
				return nil
			}
			p.Aliases = append(p.Aliases, v.Alias)
			slices.Sort(p.Aliases)
		} else if i >= 0 {
			p.Aliases = slices.Delete(p.Aliases, i, i+1)
		}
		a.setPoint(*p)
	case OpCertSet:
		v, err := decode[CertValue](op)
		if err != nil {
			return err
		}
		p, err := a.pointAt(op.Address, PointHost, true)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		p.Certificates = v.Certificates
		a.setPoint(*p)
	case OpPortAdd, OpPortUpdate, OpPortRemove:
		p, err := a.pointAt(op.Address, PointPort, op.Op != OpPortRemove)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if op.Op == OpPortRemove {
			a.dropPoint(p.ID)
			return nil
		}
		v, err := decode[PortValue](op)
		if err != nil {
			return err
		}
		p.Ports = v.Ports
		a.setPoint(*p)
	case OpPin, OpUnpin:
		v, err := decode[PlaceValue](op)
		if err != nil {
			return err
		}
		p, err := a.pointAt(op.Address, v.Kind, op.Op == OpPin)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if op.Op == OpPin {
			p.Pinned = true
			a.setPoint(*p)
			return nil
		}
		p.Pinned = false
		if bare(*p) {
			a.dropPoint(p.ID)
		} else {
			a.setPoint(*p)
		}
	case OpMinimalErrors:
		v, err := decode[MinimalErrorsValue](op)
		if err != nil {
			return err
		}
		p, err := a.pointAt(op.Address, PointPort, v.On)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if _, known := a.t.Points[p.ID]; !known {
			p.Pinned = false // the toggle alone does not pin the mappable
		}
		p.MinimalErrors = v.On
		if bare(*p) {
			a.dropPoint(p.ID)
		} else {
			a.setPoint(*p)
		}
	case OpPlacementSet:
		v, err := decode[PlacementValue](op)
		if err != nil {
			return err
		}
		if !a.actor.Admin && !a.actor.System {
			return refuse(CodeNotOwner, op.Address, "only a cluster manager places the ingress")
		}
		if err := validPlacement(v.Placement); err != nil {
			return refuse(CodePlacementInvalid, op.Address, "%v", err)
		}
		p, err := a.pointAt(op.Address, v.Kind, len(v.Placement) > 0)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if _, known := a.t.Points[p.ID]; !known {
			p.Pinned = false // a placement alone does not pin the mappable
		}
		p.Placement = slices.Clone(v.Placement)
		if len(p.Placement) == 0 {
			p.Placement = nil
		}
		if bare(*p) {
			a.dropPoint(p.ID)
		} else {
			a.setPoint(*p)
		}
	case OpDelegate:
		v, err := decode[DelegateValue](op)
		if err != nil {
			return err
		}
		p, err := a.pointAt(op.Address, v.Kind, true)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if v.Owner.Kind != OwnerTenant && v.Owner.Kind != OwnerApp && v.Owner.Kind != OwnerCluster {
			return refuse(CodeInvalid, op.Address, "owner kind %q", v.Owner.Kind)
		}
		p.Owner = v.Owner
		a.setPoint(*p)
	case OpRoutableSet:
		v, err := decode[RoutableValue](op)
		if err != nil {
			return err
		}
		p, err := a.pointAt(op.Address, v.Kind, true)
		if err != nil {
			return err
		}
		if err := a.writePoint(*p); err != nil {
			return err
		}
		if v.Routable != nil {
			k, ok := ParseKind(v.Routable.Kind)
			r, rok := ParseKind(v.Routable.Resolved)
			if !ok || !rok || !r.Exact() || r.Family() != k.Family() || k.Exact() && r != k {
				return refuse(CodeRoutableUnknown, op.Address, "kind %q resolved %q", v.Routable.Kind, v.Routable.Resolved)
			}
			if _, known := Lookup(r); !known {
				return refuse(CodeRoutableUnknown, op.Address, "kind %s", r)
			}
		}
		if err := a.admitVPN(*p, v.Routable); err != nil {
			return err
		}
		p.Routable = v.Routable
		if v.Routable == nil && (bare(*p) || p.Address.L4()) {
			a.dropPoint(p.ID)
			return nil
		}
		a.setPoint(*p)
	case OpACMEReserve, OpACMERelease:
		if !a.actor.System {
			return refuse(CodeMappableReserved, op.Address, "only sfcd or the web automation writes the ACME place")
		}
		addr, err := ParseAddress(op.Address)
		if err != nil {
			return err
		}
		place := Address{Host: addr.Host, Path: ACMEPath}
		id := PointID(PointPath, place)
		if op.Op == OpACMERelease {
			if _, ok := a.t.Points[id]; ok {
				a.dropPoint(id)
			}
			return nil
		}
		o, _, ok := a.ownerAt(place)
		if !ok {
			return refuse(CodeDomainUnknown, op.Address, "no registered domain covers the host")
		}
		for _, s := range a.t.Slots {
			if d, ok := covers(Point{Kind: PointPath, Address: place}, s.Address); ok && d > 0 {
				return refuse(CodeMappableReserved, s.Address.String(), "a slot is under %s", ACMEPath)
			}
		}
		a.setPoint(Point{ID: id, Kind: PointPath, Address: place, Owner: o, Reserved: true,
			Routable: &RoutableRef{Kind: KindACME.String(), Resolved: KindACME.String()}, Auto: &Auto{By: "acme", Revision: a.revision}})
	case OpDomainAdd, OpDomainRemove, OpDomainRequest, OpDomainApprove, OpDomainReject:
		return a.domainOp(op)
	default:
		return refuse(CodeOpNotAllowed, op.Address, "unknown op %q", op.Op)
	}
	return nil
}

// bare reports whether a point carries nothing but its existence.
func bare(p Point) bool {
	return !p.Domain && !p.Pinned && !p.Reserved && !p.Pending && !p.Off && !p.MinimalErrors && p.Placement == nil && p.Certificates == nil && p.Aliases == nil &&
		p.Ports == nil && p.Routable == nil && p.Errors == nil && p.Disabled == nil
}

func (a *applier) domainOp(op Op) error {
	addr, err := ParseAddress(op.Address)
	if err != nil {
		return err
	}
	if hostPattern(addr.Host) {
		return refuse(CodeInvalid, op.Address, "a domain is no pattern")
	}
	host := Address{Host: addr.Host}
	id := PointID(PointHost, host)
	cur, exists := a.t.Points[id]
	switch op.Op {
	case OpDomainAdd:
		if !a.actor.Admin {
			return refuse(CodeNotOwner, op.Address, "only a cluster manager adds a domain")
		}
		v, err := decode[DomainValue](op)
		if err != nil {
			return err
		}
		if v.Owner.Kind == "" {
			v.Owner = Owner{Kind: OwnerCluster}
		}
		if exists && cur.Domain {
			return refuse(CodeSlotTaken, op.Address, "domain exists")
		}
		if o, _, ok := a.ownerAt(host); ok {
			_ = o
			return refuse(CodeHostConflict, op.Address, "under a registered domain: request or delegate it")
		}
		p := Point{ID: id, Kind: PointHost, Address: host, Owner: v.Owner, Domain: true}
		if a.actor.StampSince {
			p.Since = a.revision
		}
		a.setPoint(p)
	case OpDomainRemove:
		if !a.actor.Admin {
			return refuse(CodeNotOwner, op.Address, "only a cluster manager removes a domain")
		}
		if !exists || !cur.Domain {
			return refuse(CodeSlotUnknown, op.Address, "no such domain")
		}
		for _, s := range a.t.Slots {
			if under(hostBase(s.Address.Host), host.Host) {
				return refuse(CodeSlotInUse, s.Address.String(), "slots remain under the domain")
			}
		}
		for pid, p := range a.t.Points {
			if pid != id && under(p.Address.Host, host.Host) {
				a.dropPoint(pid)
			}
		}
		a.dropPoint(id)
	case OpDomainRequest:
		if a.actor.Owner.Kind != OwnerTenant {
			return refuse(CodeNotOwner, op.Address, "a tenant requests a host")
		}
		if exists {
			return refuse(CodeSlotTaken, op.Address, "already mapped or requested")
		}
		o, _, ok := a.ownerAt(host)
		if !ok {
			return refuse(CodeDomainUnknown, op.Address, "no registered domain covers the host")
		}
		if o.Kind != OwnerCluster {
			return refuse(CodeHostConflict, op.Address, "owned by tenant %s", o.Tenant)
		}
		p := Point{ID: id, Kind: PointHost, Address: host, Owner: a.actor.Owner, Pending: true}
		if a.actor.User != "" {
			p.Request = &HostRequest{By: a.actor.User, At: a.actor.At}
		}
		a.setPoint(p)
	case OpDomainApprove, OpDomainReject:
		if !a.actor.Admin {
			return refuse(CodeNotOwner, op.Address, "only a cluster manager decides")
		}
		if !exists || !cur.Pending {
			return refuse(CodeSlotUnknown, op.Address, "no pending request")
		}
		if op.Op == OpDomainReject {
			a.dropPoint(id)
			return nil
		}
		cur.Pending, cur.Request = false, nil
		a.setPoint(cur)
	}
	return nil
}

// MaxPlaces is the most Places one mappable names.
const MaxPlaces = 64

// validPlacement checks a Placement: at most MaxPlaces distinct Places,
// each naming a node ID and/or a gateway kind (external or local); a
// Place naming neither would mean "everywhere", which is no Placement.
func validPlacement(places []Place) error {
	if len(places) > MaxPlaces {
		return fmt.Errorf("at most %d places", MaxPlaces)
	}
	seen := map[Place]bool{}
	for _, p := range places {
		if p.Node == "" && p.Gateway == "" {
			return fmt.Errorf("a place names a node or a gateway")
		}
		if p.Node != "" && !validNodeID(p.Node) {
			return fmt.Errorf("node %q", p.Node)
		}
		if p.Gateway != "" && p.Gateway != "external" && p.Gateway != "local" {
			return fmt.Errorf("gateway %q: external or local", p.Gateway)
		}
		if seen[p] {
			return fmt.Errorf("place %s/%s twice", p.Node, p.Gateway)
		}
		seen[p] = true
	}
	return nil
}

// validNodeID is a node ID's shape: 1 to 63 of a-z, 0-9 and '-', not
// starting or ending with '-'.
func validNodeID(s string) bool {
	if len(s) == 0 || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// DomainTouched says what is set on a domain point or lies under it besides its
// owner and the provenance of its adoption: a setting of its own (certificate,
// alias, port, placement, on/off state), another point under its host (a host
// requested or delegated, a mapped path) or a slot (a route). It is "" for a
// domain that carries nothing, and names one thing otherwise. A domain that is
// touched is not given another owner or removed from outside, which would drop
// what is under it.
func (t Tree) DomainTouched(d Point) string {
	clean := d
	clean.Owner, clean.Domain, clean.Adopted, clean.Since = Owner{}, false, nil, 0
	if !bare(clean) {
		return "a setting of its own (certificate, alias, port, placement or on/off state)"
	}
	for _, id := range slices.Sorted(maps.Keys(t.Points)) {
		if other := t.Points[id]; id != d.ID && under(other.Address.Host, d.Address.Host) {
			return "the host " + other.Address.String()
		}
	}
	for _, id := range slices.Sorted(maps.Keys(t.Slots)) {
		if slot := t.Slots[id]; under(hostBase(slot.Address.Host), d.Address.Host) {
			return "the route " + slot.Address.String()
		}
	}
	return ""
}
