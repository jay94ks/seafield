// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"errors"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
)

// Adopted is where a re-registered network came from: the export item's
// digest, its old ID (tenant/name) and its old revision. It is the network's
// provenance, the same record every adopted kind keeps.
type Adopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
}

// AdoptedLeft is what the adoption (or the last replacement) left of an adopted
// member: its revision, and the toggles and packet queue of the network. A
// member that is not as it says was changed in this cluster since, and a later
// export does not overwrite it.
type AdoptedLeft struct {
	Revision    uint64
	Toggles     []NetworkToggle `json:",omitempty"`
	PacketQueue *PacketQueue    `json:",omitempty"`
}

func (a Adopted) valid() bool {
	if len(a.ExportDigest) != 64 || a.OldID == "" || len(a.OldID) > 256 {
		return false
	}
	for _, c := range a.ExportDigest {
		if c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}

// AdoptedNetwork is one adopted logical network.
type AdoptedNetwork struct {
	Tenant, Name string
	Adopted      Adopted
}

// AdoptStatus says whether the logical network tenant/name was adopted from
// the export item with digest: "same", "other" (a network of that name exists,
// adopted from something else or not adopted at all) or "none".
func (n Networks) AdoptStatus(tenant, name, digest string) string {
	found := false
	for _, v := range n.networks {
		if v.System || v.Tenant != tenant || v.ID != name && v.Logical != name {
			continue
		}
		found = true
		if v.Adopted != nil && v.Adopted.ExportDigest == digest {
			return "same"
		}
	}
	if found {
		return "other"
	}
	return "none"
}

// AdoptedNetworks lists the logical networks adopted from an export, by
// tenant and name.
func (n Networks) AdoptedNetworks() []AdoptedNetwork {
	seen := map[string]bool{}
	var out []AdoptedNetwork
	for _, v := range n.networks {
		if v.Adopted == nil || v.System || seen[key(v.Tenant, v.Logical)] {
			continue
		}
		seen[key(v.Tenant, v.Logical)] = true
		out = append(out, AdoptedNetwork{Tenant: v.Tenant, Name: v.Logical, Adopted: *v.Adopted})
	}
	slices.SortFunc(out, func(a, b AdoptedNetwork) int {
		if c := strings.Compare(a.Tenant, b.Tenant); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// AdoptTUN registers a TUN network from an export: CreateTUN's rules (pools,
// quotas, the new cluster's tunnel addresses and owner keys) with the
// provenance written on every member. It never takes over a network of the
// same name (ErrConflict), and a refusal changes nothing.
func (n Networks) AdoptTUN(c access.Catalog, quotas Quotas, actor string, d TUNDefinition, a Adopted) (Networks, error) {
	if !a.valid() {
		return n, ErrPolicy
	}
	next, err := n.CreateTUN(c, quotas, actor, n.revision, d)
	if err != nil {
		return n, err
	}
	for k, v := range next.networks {
		if v.Tenant == d.Tenant && v.Logical == d.Name && v.Adopted == nil {
			next.networks[k] = adoptedMember(v, a)
		}
	}
	return next, nil
}

// adoptedMember is v with the provenance a, and what it is left as.
func adoptedMember(v Network, a Adopted) Network {
	v.Adopted = &Adopted{ExportDigest: a.ExportDigest, OldID: a.OldID, OldRevision: a.OldRevision}
	v.Left = &AdoptedLeft{Revision: v.Revision, Toggles: slices.Clone(v.Toggles), PacketQueue: clonePacketQueue(v.PacketQueue)}
	return ownNetwork(v)
}

// ErrNotInPlace: the export's network differs from the adopted one in
// something no ordinary action of the new cluster changes in place (a pool, a
// member, the gateway mode): that takes the ordinary retire and a new network.
var ErrNotInPlace = errors.New("the network differs in something that is not changed in place")

// ReplaceAdoptedTUN takes the changed export's network over the adopted one
// that replaces says (the digest it was adopted from): the toggles and the
// packet queue, the two things the ordinary actions change in place, through
// the same functions. It takes nothing over that a person changed since the
// adoption (ErrChangedHere), an export older than the adopted one
// (ErrOlderExport), a network not adopted from replaces (ErrNotAdopted), and a
// difference in pools, members or gateway mode (ErrNotInPlace); a refusal
// changes nothing.
func (n Networks) ReplaceAdoptedTUN(c access.Catalog, quotas Quotas, actor string, d TUNDefinition, replaces string, a Adopted) (Networks, error) {
	if !a.valid() || replaces == "" {
		return n, ErrPolicy
	}
	if !c.SystemAllowed(actor) {
		return n, access.ErrDenied
	}
	members, err := n.adoptedAsLeft(d.Tenant, d.Name, replaces, a.OldRevision)
	if err != nil {
		return n, err
	}
	mode := d.GatewayMode
	if mode == "" {
		mode = members[0].GatewayMode
	}
	if len(d.Members) != len(members) || mode != members[0].GatewayMode {
		return n, ErrNotInPlace
	}
	for _, m := range d.Members {
		i := slices.IndexFunc(members, func(v Network) bool { return v.Node == m.Node })
		if i < 0 || !slices.Equal(members[i].Pools, m.Pools) {
			return n, ErrNotInPlace
		}
	}
	want := slices.Clone(d.Toggles)
	slices.Sort(want)
	want = slices.Compact(want)
	next := n
	have := members[0].Toggles
	for _, t := range append(slices.Clone(have), want...) {
		on := slices.Contains(want, t)
		if slices.Contains(have, t) == on {
			continue
		}
		if next, err = next.SetToggle(c, actor, next.revision, d.Tenant, d.Name, t, on); err != nil {
			return n, err
		}
		have = membersOf(next, d.Tenant, d.Name)[0].Toggles
	}
	if !samePacketQueue(members[0].PacketQueue, d.PacketQueue) {
		if next, err = next.SetPacketQueue(c, quotas, actor, next.revision, d.Tenant, d.Name, d.PacketQueue); err != nil {
			return n, err
		}
	}
	// The record moves last, on every member, to what the replacement left.
	q, err := next.clone()
	if err != nil {
		return n, err
	}
	for _, v := range membersOf(next, d.Tenant, d.Name) {
		q.networks[key(v.Tenant, v.ID)] = adoptedMember(v, a)
	}
	return q, nil
}

func membersOf(n Networks, tenant, name string) []Network {
	var out []Network
	for _, v := range n.networks {
		if v.Tenant == tenant && v.Logical == name && !v.System {
			out = append(out, v)
		}
	}
	return out
}

// adoptedAsLeft is the members of the logical network tenant/name when every
// one was adopted from the export digest replaces and none was changed here
// since: ErrNotAdopted (another provenance, or no network), ErrChangedHere (a
// member joined here, a toggle or packet queue another person set, a change
// or drain under way) or ErrOlderExport (oldRevision is below the adopted one).
func (n Networks) adoptedAsLeft(tenant, name, replaces string, oldRevision uint64) ([]Network, error) {
	members := membersOf(n, tenant, name)
	if len(members) == 0 {
		return nil, access.ErrNotAdopted
	}
	for _, v := range members {
		if v.Adopted == nil || v.Adopted.ExportDigest != replaces {
			// A member without the record was joined here; one of another
			// export is not the one the request replaces.
			for _, w := range members {
				if w.Adopted != nil && w.Adopted.ExportDigest == replaces {
					return nil, access.ErrChangedHere
				}
			}
			return nil, access.ErrNotAdopted
		}
	}
	for _, v := range members {
		if oldRevision < v.Adopted.OldRevision {
			return nil, access.ErrOlderExport
		}
		if v.Left == nil || v.Draining || v.PendingChange != 0 || v.Revision != v.Left.Revision || !slices.Equal(v.Toggles, v.Left.Toggles) || !samePacketQueue(v.PacketQueue, v.Left.PacketQueue) {
			return nil, access.ErrChangedHere
		}
	}
	return members, nil
}

// ErrAttached: the network is still in use (a route, a bridge) by something the
// import does not replace.
var ErrAttached = errors.New("the network is still attached to a route or a bridge")

// without returns n without the logical network tenant/name, refusing while a
// route or a bridge still names it.
func (n Networks) without(tenant, name string, members []Network) (Networks, error) {
	for _, r := range n.routes {
		for _, v := range members {
			if r.Source.Tenant == v.Tenant && r.Source.Network == v.ID || r.Destination.Tenant == v.Tenant && r.Destination.Network == v.ID {
				return n, ErrAttached
			}
		}
	}
	if len(n.BridgesOf(BridgeEnd{tenant, name})) != 0 {
		return n, ErrAttached
	}
	q, err := n.clone()
	if err != nil {
		return n, err
	}
	for _, v := range members {
		delete(q.networks, key(v.Tenant, v.ID))
	}
	q.settleBridges()
	return q, nil
}

// RemoveAdoptedNetwork takes the whole logical network tenant/name away: every
// member, while all are as the adoption left them. It is for a cluster whose
// nodes made no interface or address for it yet (the standby record says so; the
// caller checks), so there is no native source of a node to close first. A
// route or a bridge that names it stops it (ErrAttached); a refusal changes
// nothing.
func (n Networks) RemoveAdoptedNetwork(c access.Catalog, actor, tenant, name, replaces string, oldRevision uint64) (Networks, error) {
	if replaces == "" {
		return n, ErrPolicy
	}
	if !c.SystemAllowed(actor) {
		return n, access.ErrDenied
	}
	members, err := n.adoptedAsLeft(tenant, name, replaces, oldRevision)
	if err != nil {
		return n, err
	}
	return n.without(tenant, name, members)
}

// ReplaceAdoptedNetworkWhole takes the changed export's network over the
// adopted one by removing every member and adopting the export's definition
// whole (members, pools, gateway mode, toggles, packet queue), under the same
// conditions as RemoveAdoptedNetwork.
func (n Networks) ReplaceAdoptedNetworkWhole(c access.Catalog, quotas Quotas, actor string, d TUNDefinition, replaces string, a Adopted) (Networks, error) {
	if !a.valid() || replaces == "" {
		return n, ErrPolicy
	}
	if !c.SystemAllowed(actor) {
		return n, access.ErrDenied
	}
	members, err := n.adoptedAsLeft(d.Tenant, d.Name, replaces, a.OldRevision)
	if err != nil {
		return n, err
	}
	rest, err := n.without(d.Tenant, d.Name, members)
	if err != nil {
		return n, err
	}
	return rest.AdoptTUN(c, quotas, actor, d, a)
}
