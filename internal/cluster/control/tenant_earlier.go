// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// earlierTenantSince is the time (Unix seconds) before which session sees no
// record of tenant: when the tenant was created under a used name, records
// older than it are the earlier tenant's and only a system administrator
// reads them. 0 hides nothing.
//
// The condition to keep: a read of per-tenant records that outlive a tenant's
// deletion applies it.
func (p Policy) earlierTenantSince(c access.Catalog, session access.Session, at int64, tenant string) int64 {
	t, ok := c.Tenant(tenant)
	if !ok || t.Since == 0 || c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, "") == nil {
		return 0
	}
	return t.Since
}

// EarlierTenantSince is earlierTenantSince over the current state.
func (p Policy) EarlierTenantSince(s state.State, session access.Session, at int64, tenant string) (int64, error) {
	current, err := p.Current(s)
	if err != nil {
		return 0, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return 0, err
	}
	return current.earlierTenantSince(c, session, at, tenant), nil
}

// withoutEarlierHistory drops the versions and delivery rows of entry that
// are older than since.
func withoutEarlierHistory(entry appEntry, since int64) appEntry {
	if since <= 0 {
		return entry
	}
	before := uint64(since)
	entry.Versions = slices.DeleteFunc(slices.Clone(entry.Versions), func(v appVersion) bool { return v.AcceptedAt < before })
	entry.CDHistory = slices.DeleteFunc(slices.Clone(entry.CDHistory), func(r AppCDHistoryRecord) bool { return max(r.PlannedAt, r.CompletedAt) < before })
	return entry
}

// withoutEarlierBuilds drops tenant's build records last changed before since:
// every change of a later tenant's record is signed at or after it.
func withoutEarlierBuilds(b ImageBuildCatalog, tenant string, since int64) ImageBuildCatalog {
	if since <= 0 {
		return b
	}
	b.Policies = slices.DeleteFunc(slices.Clone(b.Policies), func(r ImageBuildPolicyRecord) bool { return r.Spec.Tenant == tenant && r.Origin.At < since })
	b.Contexts = slices.DeleteFunc(slices.Clone(b.Contexts), func(r ImageBuildContextRecord) bool { return r.Spec.Tenant == tenant && r.Origin.At < since })
	b.Uploads = slices.DeleteFunc(slices.Clone(b.Uploads), func(r ImageBuildUploadRecord) bool { return r.Scope.Tenant == tenant && r.Origin.At < since })
	b.Versions = slices.DeleteFunc(slices.Clone(b.Versions), func(r ImageBuildVersionRecord) bool { return r.Tenant == tenant && r.Origin.At < since })
	b.Jobs = slices.DeleteFunc(slices.Clone(b.Jobs), func(r ImageBuildJobRecord) bool { return r.Run.Spec.Tenant == tenant && r.Origin.At < since })
	b.CachePrunes = slices.DeleteFunc(slices.Clone(b.CachePrunes), func(r ImageBuildCachePruneRecord) bool {
		change, _ := r.Change()
		return change.Tenant == tenant && r.Origin.At < since
	})
	return b
}
