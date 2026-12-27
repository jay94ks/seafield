// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// reusesTenantName reports whether command creates a tenant over a deleted
// one: create-tenant in an entry that names AppTenantNameReuseV1.
func (p Policy) reusesTenantName(c access.Catalog, command state.Command, change Change) bool {
	var v TenantID
	if change.Action != "create-tenant" || !command.Uses(buildinfo.From(buildinfo.AppTenantNameReuseV1)) || canonical(change.Payload, &v) != nil {
		return false
	}
	t, ok := c.Tenant(v.ID)
	return ok && t.Phase == access.TenantDeleted
}

// createsOverDeleted reports whether op is a create-tenant under the name of a
// deleted tenant, which sfcd names AppTenantNameReuseV1 on.
func (p Policy) createsOverDeleted(s state.State, op UserOperation) bool {
	var v TenantID
	if op.Change.Action != "create-tenant" || canonical(op.Change.Payload, &v) != nil {
		return false
	}
	c, err := p.Catalog(s)
	if err != nil {
		return false
	}
	t, ok := c.Tenant(v.ID)
	return ok && t.Phase == access.TenantDeleted
}

// recreateTenant is create-tenant over a deleted tenant's row
// (devel/design/tenant-retirement-runtime.md): one entry removes everything
// the books still hold under the name and writes the new, empty row.
//
// The conditions to keep: a book that holds records of a tenant is listed in
// tenant_guard_test.go with what stops them from reaching a later tenant of
// the same name.
func (p Policy) recreateTenant(s state.State, c access.Catalog, change Change, id string, at int64) (map[string][]byte, state.Code) {
	remaining, err := p.tenantInventory(s, id, false)
	if err != nil {
		return nil, state.Invalid
	}
	if len(remaining) != 0 {
		return state.Refuse("the deleted tenant of this name still has " + remaining[0].Kind + " " + remaining[0].Key)
	}
	n, err := c.RecreateTenant(change.Principal, id, change.Expected, at)
	switch {
	case errors.Is(err, access.ErrDenied):
		return nil, state.Forbidden
	case err != nil:
		return nil, state.Invalid
	}
	writes, code := p.checkpoint(s, n, id)
	if code != state.Applied {
		return nil, code
	}
	// The books' own cleanups see a catalog without the name. Their writes
	// cover those of checkpoint, which saw it active again.
	gone, code := tenantGoneWrites(p, s, c.WithoutTenant(id), tenantGoneBooks)
	if code != state.Applied {
		return nil, code
	}
	if writes == nil {
		writes = map[string][]byte{}
	}
	for key, value := range gone {
		writes[key] = value
	}
	for _, clear := range []func(state.State, string) (map[string][]byte, state.Code){p.clearRootGrants, p.clearNodeStorageTenant, p.clearIngressManagementTenant, p.clearLifecyclePolicy, p.clearVaultRealm, p.clearTransitNetworks} {
		cleared, code := clear(s, id)
		if code != state.Applied {
			return nil, code
		}
		for key, value := range cleared {
			writes[key] = value
		}
	}
	return writes, state.Applied
}

func (p Policy) clearRootGrants(s state.State, tenant string) (map[string][]byte, state.Code) {
	book, _, err := p.rootGrants(s)
	if err != nil {
		return nil, state.Invalid
	}
	next := RootGrantBook{Revision: book.Revision + 1, Grants: []RootGrant{}}
	found := false
	for _, g := range book.Grants {
		kept := slices.DeleteFunc(slices.Clone(g.Tenants), func(t string) bool { return t == tenant })
		found = found || len(kept) != len(g.Tenants)
		if len(kept) != 0 {
			next.Grants = append(next.Grants, RootGrant{Node: g.Node, Tenants: kept})
		}
	}
	if !found {
		return nil, state.Applied
	}
	raw, err := json.Marshal(rootGrantCheckpoint{Schema: 1, Cluster: p.Cluster, Book: next, Last: RootGrantChange{From: book.Revision, To: next.Revision, TenantGone: true}})
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, RootGrantsKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

func (p Policy) clearNodeStorageTenant(s state.State, tenant string) (map[string][]byte, state.Code) {
	if !s.Object(NodeStorageKey).Present {
		return nil, state.Applied
	}
	roots, err := p.NodeStorage(s)
	if err != nil {
		return nil, state.Invalid
	}
	next, found, err := roots.WithoutTenant(tenant)
	if err != nil {
		return nil, state.Invalid
	}
	if !found {
		return nil, state.Applied
	}
	return p.nodeStorageCheckpoint(s, next)
}

// withoutTenant is the permits with no network of tenant; a permit left
// carrying nothing is dropped. The bool reports a change.
func (b TransitPermits) withoutTenant(tenant string) ([]TransitPermit, bool) {
	found := false
	permits := []TransitPermit{}
	for _, permit := range b.Permits {
		kept := slices.DeleteFunc(slices.Clone(permit.Networks), func(n string) bool { return strings.HasPrefix(n, tenant+"/") })
		if len(kept) != len(permit.Networks) {
			found = true
			if len(kept) == 0 {
				kept = nil
				if !permit.Control {
					continue
				}
			}
			permit.Networks = kept
		}
		permits = append(permits, permit)
	}
	return permits, found
}

// clearTransitNetworks takes the name's networks out of the transit permits;
// a permit left carrying nothing goes.
func (p Policy) clearTransitNetworks(s state.State, tenant string) (map[string][]byte, state.Code) {
	b, err := p.TransitPermits(s)
	if err != nil {
		return nil, state.Invalid
	}
	permits, found := b.withoutTenant(tenant)
	if !found {
		return nil, state.Applied
	}
	b.Revision, b.Permits = b.Revision+1, permits
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, TransitPermitsKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

// clearIngressManagementTenant drops the blocks and drains set on the name;
// the history stays.
func (p Policy) clearIngressManagementTenant(s state.State, tenant string) (map[string][]byte, state.Code) {
	book, err := p.IngressManagement(s)
	if err != nil {
		return nil, state.Invalid
	}
	blocks := len(book.Blocks)
	drains := len(book.Drains)
	book.Blocks = slices.DeleteFunc(slices.Clone(book.Blocks), func(r IngressBlockRecord) bool { return r.Block.Tenant == tenant })
	book.Drains = slices.DeleteFunc(slices.Clone(book.Drains), func(r IngressDrainRecord) bool { return r.Tenant == tenant })
	if len(book.Blocks) == blocks && len(book.Drains) == drains {
		return nil, state.Applied
	}
	book.Revision++
	raw, err := json.Marshal(book)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, IngressManagementKey, p.Cluster, p.TrustRoot, book.Revision, raw)
}

func (p Policy) clearLifecyclePolicy(s state.State, tenant string) (map[string][]byte, state.Code) {
	if !s.Object(LifecycleKey).Present {
		return nil, state.Applied
	}
	book, err := p.Lifecycles(s)
	if err != nil {
		return nil, state.Invalid
	}
	next, found, err := book.DisablePolicy(tenant)
	if errors.Is(err, checker.ErrPolicyHistoryFull) {
		return state.Refuse("the lifecycle policy history of " + tenant + " is full and every version is still in use")
	}
	if err != nil {
		return nil, state.Invalid
	}
	if !found {
		return nil, state.Applied
	}
	return p.lifecycleCheckpoint(s, next)
}

// clearVaultRealm drops the name's tree (grants, profiles, writes, builtin
// holdings and retired objects) and keeps only where the next one starts.
// Stored values are found by digest from the tree, so none of the old ones is
// ever read for the new tree. Approvals are history: they name generations the
// new tree never has.
func (p Policy) clearVaultRealm(s state.State, tenant string) (map[string][]byte, state.Code) {
	if !s.Object(VaultKey).Present {
		return nil, state.Applied
	}
	v, err := p.Vault(s)
	if err != nil {
		return nil, state.Invalid
	}
	tree, ok := v.Trees[tenant]
	if !ok {
		return nil, state.Applied
	}
	delete(v.Trees, tenant)
	v.Floors[tenant] = VaultFloor{Realm: tenant, Revision: tree.Revision(), WriteEpoch: tree.WriteEpoch()}
	return p.vaultCheckpoint(s, v)
}

// signedBeforeTenant is why command, a user's signed operation, may not act on
// a tenant its payload names: it was signed before the tenant was created
// under a used name. "" when it may. access.authorizeScope judges the same for
// every tenant scope; this gives the refusal its text and covers the cluster
// actions that name a tenant in their payload.
func (p Policy) signedBeforeTenant(s state.State, command state.Command) string {
	if command.Kind != state.Module || !strings.HasPrefix(command.Actor, "user/") {
		return ""
	}
	c, err := p.Catalog(s)
	if err != nil || !slices.ContainsFunc(c.Tenants(), func(t access.Tenant) bool { return t.Since != 0 }) {
		return ""
	}
	var op UserOperation
	if canonical([]byte(command.Value), &op) != nil {
		return ""
	}
	var payload any
	if json.Unmarshal(op.Change.Payload, &payload) != nil {
		return ""
	}
	for _, tenant := range payloadTenants(payload, "", nil) {
		if err := c.SignedBefore(tenant, op.At); err != nil {
			return err.Error()
		}
	}
	return ""
}

// payloadTenants are the strings under the keys that name tenants.
func payloadTenants(v any, key string, out []string) []string {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			out = payloadTenants(x, strings.ToLower(k), out)
		}
	case []any:
		for _, x := range v {
			out = payloadTenants(x, key, out)
		}
	case string:
		if key == "tenant" || key == "tenants" || key == "realm" || key == "sourcetenant" {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
