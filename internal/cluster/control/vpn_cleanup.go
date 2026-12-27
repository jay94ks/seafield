// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// vpnRowsCleanup: the catalog actions that take rows out of the virtual app
// and VPN address books along with what they delete, so a later tenant, user
// or key of the same name inherits nothing.
func vpnRowsCleanup(action string) bool {
	return action == DeleteUserAction || action == DeleteVPNKeyAction || action == "finish-tenant-retirement"
}

// dropVPNRows is the writes of one cleanup; nothing when no row matches, so a
// cluster that never used the books writes neither. gone says whether the
// reservation or virtual app goes; user, when set, also leaves every virtual
// app's user list.
func (p Policy) dropVPNRows(s state.State, op UserOperation, tenant, user string, address func(VPNAddress) bool) (map[string][]byte, state.Code) {
	writes := map[string][]byte{}
	add := func(key string, revision uint64, v any) state.Code {
		raw, err := json.Marshal(v)
		if err != nil {
			return state.Invalid
		}
		out, code := writeCheckpoint(s, key, p.Cluster, p.TrustRoot, revision, raw)
		for k, value := range out {
			writes[k] = value
		}
		return code
	}
	addresses, err := p.VPNAddresses(s)
	if err != nil {
		return nil, state.Invalid
	}
	if slices.ContainsFunc(addresses.Addresses, address) {
		rows := slices.DeleteFunc(slices.Clone(addresses.Addresses), address)
		pools := slices.DeleteFunc(slices.Clone(addresses.Pools), func(x VPNPool) bool {
			return !slices.ContainsFunc(rows, func(a VPNAddress) bool { return a.Tenant == x.Tenant && a.App == x.App })
		})
		next := addresses.Revision + 1
		if code := add(VPNAddressesKey, next, vpnAddressesCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: next, Pools: pools, Addresses: rows, Last: VPNAddressChange{Origin: op, From: addresses.Revision, To: next}}); code != state.Applied {
			return nil, code
		}
	}
	apps, err := p.VirtualApps(s)
	if err != nil {
		return nil, state.Invalid
	}
	changed, next := false, apps.Revision+1
	rows := []VirtualApp{}
	for _, v := range apps.Apps {
		if tenant != "" && v.Tenant == tenant {
			changed = true
			continue
		}
		if user != "" && slices.Contains(v.Users, user) {
			v.Users = slices.DeleteFunc(slices.Clone(v.Users), func(u string) bool { return u == user })
			v.Revision, changed = next, true
		}
		rows = append(rows, v)
	}
	if changed {
		if code := add(VirtualAppsKey, next, virtualAppsCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: next, Apps: rows, Last: VirtualAppChange{Origin: op, From: apps.Revision, To: next}}); code != state.Applied {
			return nil, code
		}
	}
	return writes, state.Applied
}

// vpnCleanup is the cleanup of one applied catalog change.
func (p Policy) vpnCleanup(s state.State, change Change, origin []*UserOperation) (map[string][]byte, state.Code) {
	if !vpnRowsCleanup(change.Action) {
		return nil, state.Applied
	}
	if len(origin) == 1 && origin[0] != nil {
		return p.vpnCleanupOf(s, change, *origin[0])
	}
	// An account's client key without a session finishes a tenant too, and
	// the books keep a signed origin: rather than leave the rows for whoever
	// gets the name next, refuse while any are there.
	writes, code := p.vpnCleanupOf(s, change, UserOperation{})
	if code != state.Applied || len(writes) == 0 {
		return writes, code
	}
	p.note("virtual apps or VPN addresses would be left behind: do this from a logged in session")
	return state.Refuse("virtual apps or VPN addresses remain: run this from a logged in session")
}

// vpnCleanupOf is vpnCleanup for one signed operation.
func (p Policy) vpnCleanupOf(s state.State, change Change, op UserOperation) (map[string][]byte, state.Code) {
	switch change.Action {
	case DeleteUserAction:
		var v access.UserDelete
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		return p.dropVPNRows(s, op, "", v.User, func(a VPNAddress) bool { return a.User == v.User })
	case DeleteVPNKeyAction:
		var v access.VPNKeyDelete
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		return p.dropVPNRows(s, op, "", "", func(a VPNAddress) bool { return a.User == v.User && a.Credential == v.Credential })
	}
	var v TenantRetirementSelection
	if canonical(change.Payload, &v) != nil {
		return nil, state.Invalid
	}
	return p.dropVPNRows(s, op, v.Tenant, "", func(a VPNAddress) bool { return a.Tenant == v.Tenant })
}
