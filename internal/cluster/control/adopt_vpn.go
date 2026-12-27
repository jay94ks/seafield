// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// AdoptVirtualAppAction and AdoptVPNAddressAction register one virtual app and
// one reserved VPN address from an export of an older cluster. Their payload is
// exportbundle.Adoption; a later import replaces or takes back what it made.
const (
	AdoptVirtualAppAction = "adopt-virtual-app"
	AdoptVPNAddressAction = "adopt-vpn-address"
)

// VPNAddressAdoption is the Data of a "vpn-addresses" item. The address is in
// the key holder's configuration file, so it comes over unchanged.
type VPNAddressAdoption struct {
	Tenant, App string
	User        string
	Credential  string
	Pool        string
	Address     string
}

func virtualAppTarget(tenant, app string) string { return tenant + "/" + app }

func vpnAddressTarget(tenant, app, user, credential string) string {
	return tenant + "/" + app + "/" + user + "/" + credential
}

func virtualAppContent(v VirtualApp) VirtualApp {
	v.Revision = 0
	return v
}

func vpnAddressContent(a VPNAddress, pool string) VPNAddressAdoption {
	return VPNAddressAdoption{Tenant: a.Tenant, App: a.App, User: a.User, Credential: a.Credential, Pool: pool, Address: a.Address}
}

// writeVirtualApps stores the book. The provenance of a row that is gone goes
// with it.
func (p Policy) writeVirtualApps(s state.State, next uint64, b VirtualApps, last VirtualAppChange) (map[string][]byte, state.Code) {
	var kept []settingProvenance
	for _, r := range b.Adopted {
		if slices.ContainsFunc(b.Apps, func(v VirtualApp) bool { return virtualAppTarget(v.Tenant, v.App) == r.Target }) {
			kept = append(kept, r)
		}
	}
	raw, err := json.Marshal(virtualAppsCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: next, Apps: b.Apps, Adopted: kept, Last: last})
	if err != nil || len(raw) > 4<<20 {
		p.note("the book does not encode or is too large")
		return nil, state.Invalid
	}
	return writeCheckpoint(s, VirtualAppsKey, p.Cluster, p.TrustRoot, next, raw)
}

// writeVPNAddresses is writeVirtualApps for the reserved addresses.
func (p Policy) writeVPNAddresses(s state.State, next uint64, b VPNAddresses, last VPNAddressChange) (map[string][]byte, state.Code) {
	var kept []settingProvenance
	for _, r := range b.Adopted {
		if slices.ContainsFunc(b.Addresses, func(a VPNAddress) bool { return vpnAddressTarget(a.Tenant, a.App, a.User, a.Credential) == r.Target }) {
			kept = append(kept, r)
		}
	}
	raw, err := json.Marshal(vpnAddressesCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: next, Pools: b.Pools, Addresses: b.Addresses, Adopted: kept, Last: last})
	if err != nil || len(raw) > 4<<20 {
		p.note("the book does not encode or is too large")
		return nil, state.Invalid
	}
	return writeCheckpoint(s, VPNAddressesKey, p.Cluster, p.TrustRoot, next, raw)
}

// adoptVirtualApp is the adopt-virtual-app reduction. The declaration passes
// the checks of the put command after its node ids are replaced.
func (p Policy) adoptVirtualApp(s state.State, users access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "virtual-apps")
	if code != state.Applied {
		return refused, code
	}
	b, err := p.VirtualApps(s)
	if err != nil || b.Revision == ^uint64(0) {
		return nil, state.Invalid
	}
	var q VirtualAppPut
	i := slices.IndexFunc(b.Apps, func(v VirtualApp) bool { return virtualAppTarget(v.Tenant, v.App) == a.OldID })
	if len(a.Data) != 0 && (!strictAdoptData(a.Data, &q) || virtualAppTarget(q.Tenant, q.App) != a.OldID || !validID(q.Tenant) || !validID(q.App) || !validID(q.Network)) {
		return refuseAdopt(AdoptDigestMismatch, "adopt virtual-apps: the item's data is not the virtual app "+a.OldID)
	}
	var rec *adoptedSetting
	if j := slices.IndexFunc(b.Adopted, func(r settingProvenance) bool { return r.Target == a.OldID }); j >= 0 && i >= 0 {
		rec = b.Adopted[j].record(writtenDigest(virtualAppContent(b.Apps[i])) != b.Adopted[j].Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the virtual app "+a.OldID)
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && i >= 0:
		return refuseAdopt(AdoptExists, "adopt virtual-apps: the virtual app "+a.OldID+" already exists")
	}
	reserved, err := p.VPNAddresses(s)
	if err != nil {
		return nil, state.Invalid
	}
	holds := func(tenant, app string) bool {
		return slices.ContainsFunc(reserved.Addresses, func(x VPNAddress) bool { return x.Tenant == tenant && x.App == app })
	}
	next := b.Revision + 1
	b.Adopted = slices.DeleteFunc(slices.Clone(b.Adopted), func(r settingProvenance) bool { return r.Target == a.OldID })
	if len(a.Data) == 0 {
		old := b.Apps[i]
		if holds(old.Tenant, old.App) {
			return refuseAdopt(AdoptCheckRefused, "adopt virtual-apps: keys still hold addresses in "+a.OldID)
		}
		b.Apps = slices.Delete(slices.Clone(b.Apps), i, i+1)
	} else {
		for _, list := range []*[]string{&q.Gateways, &q.Anchors} {
			ids, missing, err := p.NewNodeIDs(s, *list)
			if err != nil {
				return nil, state.Invalid
			}
			if missing != "" {
				return refuseAdopt(AdoptCheckRefused, "adopt virtual-apps: "+a.OldID+" names the old node "+missing+", which was not re-registered")
			}
			*list = sortedCopy(ids)
		}
		v := VirtualApp{Tenant: q.Tenant, App: q.App, Network: q.Network, Pool: q.Pool, Users: sortedCopy(q.Users), Gateways: q.Gateways, Anchors: q.Anchors, Revision: next}
		if len(q.Egress) != 0 {
			r, err := netpolicy.Egress.Normalize(netpolicy.App, q.Egress, nil)
			if err != nil || len(r.Deny) != 0 {
				return refuseAdopt(AdoptDigestMismatch, "adopt virtual-apps: the egress list of "+a.OldID+" does not normalize")
			}
			v.Egress = r.Allow
		}
		if !validVirtualApp(v, next) {
			return refuseAdopt(AdoptCheckRefused, "adopt virtual-apps: "+a.OldID+" is out of bounds")
		}
		if fixed, detail, code := p.virtualAppFits(s, users, v); code != state.Applied {
			return nil, code
		} else if fixed != "" {
			p.note(detail)
			return refuseAdopt(AdoptCheckRefused, "adopt virtual-apps: "+a.OldID+": "+detail)
		}
		if i >= 0 && b.Apps[i].Pool != v.Pool && holds(v.Tenant, v.App) {
			return refuseAdopt(AdoptCheckRefused, "adopt virtual-apps: keys hold addresses in the old range of "+a.OldID)
		}
		if i < 0 && len(b.Apps) >= MaxVirtualApps {
			return refuseAdopt(AdoptCheckRefused, "adopt virtual-apps: the book is full")
		}
		b.Apps = slices.DeleteFunc(slices.Clone(b.Apps), func(x VirtualApp) bool { return x.Tenant == v.Tenant && x.App == v.App })
		b.Apps = append(b.Apps, v)
		slices.SortFunc(b.Apps, func(x, y VirtualApp) int {
			return cmp.Compare(virtualAppKey(x.Tenant, x.App), virtualAppKey(y.Tenant, y.App))
		})
		b.Adopted = append(b.Adopted, provenanceOf(a, a.OldID, virtualAppContent(v)))
	}
	return p.writeVirtualApps(s, next, b, VirtualAppChange{Origin: op, From: b.Revision, To: next})
}

// adoptVPNAddress is the adopt-vpn-address reduction: the reservation as it
// was, at the same address, for a key the account holds here.
func (p Policy) adoptVPNAddress(s state.State, users access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "vpn-addresses")
	if code != state.Applied {
		return refused, code
	}
	b, err := p.VPNAddresses(s)
	if err != nil || b.Revision == ^uint64(0) {
		return nil, state.Invalid
	}
	var d VPNAddressAdoption
	if len(a.Data) != 0 && (!strictAdoptData(a.Data, &d) || vpnAddressTarget(d.Tenant, d.App, d.User, d.Credential) != a.OldID || !validID(d.Tenant) || !validID(d.App) || !validID(d.User) || d.Credential == "" || len(d.Credential) > 128) {
		return refuseAdopt(AdoptDigestMismatch, "adopt vpn-addresses: the item's data is not the reservation "+a.OldID)
	}
	i := slices.IndexFunc(b.Addresses, func(x VPNAddress) bool { return vpnAddressTarget(x.Tenant, x.App, x.User, x.Credential) == a.OldID })
	var rec *adoptedSetting
	if j := slices.IndexFunc(b.Adopted, func(r settingProvenance) bool { return r.Target == a.OldID }); j >= 0 && i >= 0 {
		pool, _ := b.Pool(b.Addresses[i].Tenant, b.Addresses[i].App)
		rec = b.Adopted[j].record(writtenDigest(vpnAddressContent(b.Addresses[i], pool.Prefix)) != b.Adopted[j].Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the reservation "+a.OldID)
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && i >= 0:
		return refuseAdopt(AdoptExists, "adopt vpn-addresses: the reservation "+a.OldID+" already exists")
	}
	next := b.Revision + 1
	b.Adopted = slices.DeleteFunc(slices.Clone(b.Adopted), func(r settingProvenance) bool { return r.Target == a.OldID })
	rows := slices.Clone(b.Addresses)
	if i >= 0 {
		rows = slices.Delete(rows, i, i+1)
	}
	pools := slices.DeleteFunc(slices.Clone(b.Pools), func(x VPNPool) bool {
		return !slices.ContainsFunc(rows, func(r VPNAddress) bool { return r.Tenant == x.Tenant && r.App == x.App })
	})
	if len(a.Data) != 0 {
		refuse := func(why string) (map[string][]byte, state.Code) {
			return refuseAdopt(AdoptCheckRefused, "adopt vpn-addresses: "+a.OldID+": "+why)
		}
		u, ok := users.User(d.User)
		if !ok || !slices.ContainsFunc(u.Credentials, func(c access.Credential) bool { return c.ID == d.Credential && c.Method == access.VPNKey }) {
			return refuse("the account or its VPN key is not adopted yet")
		}
		virtual, err := p.VirtualApps(s)
		if err != nil {
			return nil, state.Invalid
		}
		app, declared := virtual.Lookup(d.Tenant, d.App)
		if !declared || app.Pool != d.Pool {
			return refuse("its virtual app, with the range " + d.Pool + ", is not adopted yet")
		}
		pool, ok := ValidVPNPool(d.Pool)
		addr, err := netip.ParseAddr(d.Address)
		// Not the network address, the app's own gateway or the broadcast.
		if !ok || err != nil || addr.String() != d.Address || !pool.Contains(addr) || addr == pool.Addr() || addr == pool.Addr().Next() || !pool.Contains(addr.Next()) {
			return refuse("the address is not a client address of " + d.Pool)
		}
		if slices.ContainsFunc(rows, func(r VPNAddress) bool { return r.Tenant == d.Tenant && r.App == d.App && r.Address == d.Address }) {
			return refuse("another key holds the address " + d.Address)
		}
		if have, ok := (VPNAddresses{Pools: pools}).Pool(d.Tenant, d.App); ok && have.Prefix != d.Pool {
			return refuse("the app's reservations come from " + have.Prefix)
		} else if !ok {
			if len(pools) >= MaxVPNPools {
				return refuse("too many apps hold reservations")
			}
			pools = append(pools, VPNPool{Tenant: d.Tenant, App: d.App, Prefix: d.Pool})
			slices.SortFunc(pools, func(x, y VPNPool) int { return cmp.Compare(vpnPoolKey(x), vpnPoolKey(y)) })
		}
		if len(rows) >= MaxVPNAddresses {
			return refuse("the book is full")
		}
		row := VPNAddress{Tenant: d.Tenant, App: d.App, User: d.User, Credential: d.Credential, Address: d.Address, Revision: next}
		rows = append(rows, row)
		slices.SortFunc(rows, func(x, y VPNAddress) int { return cmp.Compare(vpnAddressKey(x), vpnAddressKey(y)) })
		b.Adopted = append(b.Adopted, provenanceOf(a, a.OldID, vpnAddressContent(row, d.Pool)))
	}
	b.Pools, b.Addresses = pools, rows
	return p.writeVPNAddresses(s, next, b, VPNAddressChange{Origin: op, From: b.Revision, To: next})
}

func adoptedItems(list []settingProvenance) map[string]AdoptedItem {
	out := map[string]AdoptedItem{}
	for _, r := range list {
		out[r.OldID] = AdoptedItem{Digest: r.ExportDigest, NewID: r.Target}
	}
	return out
}

// AdoptedVirtualApps lists the virtual apps registered from an export.
func (p Policy) AdoptedVirtualApps(s state.State) (map[string]AdoptedItem, error) {
	b, err := p.VirtualApps(s)
	return adoptedItems(b.Adopted), err
}

// AdoptedVPNAddresses lists the reservations registered from an export.
func (p Policy) AdoptedVPNAddresses(s state.State) (map[string]AdoptedItem, error) {
	b, err := p.VPNAddresses(s)
	return adoptedItems(b.Adopted), err
}
