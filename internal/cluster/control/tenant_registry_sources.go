// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/registry"
)

// TenantRegistrySourcesKey is the book of the cluster registries each
// workspace turned off (devel/design/cluster-images.md, step 1c). A cluster
// registry is on in every workspace until that workspace's registry manager
// turns it off; an off one is never chosen for the workspace's image
// resolution, deploys or pulls (SOURCE_DISABLED), and running containers
// keep running.
const TenantRegistrySourcesKey = "control/tenant-registry-sources"

// TenantRegistrySourcesAction changes one workspace's list by delta:
// payload TenantRegistrySourcesChange, Change.Expected the workspace
// record's revision (0 before its first change).
const TenantRegistrySourcesAction = "set-tenant-registry-sources"

// ClusterSourceExternal and ClusterSourceBuiltin prefix a cluster external
// registry's and a cluster built-in registry's ID in the list
// ("external/<id>", "builtin/<id>").
const (
	ClusterSourceExternal = "external/"
	ClusterSourceBuiltin  = "builtin/"
)

const maxTenantRegistrySources = 256

// TenantRegistrySourcesChange turns cluster registries off (Disable) or back
// on (Enable) for Tenant. Each names a cluster registry once.
type TenantRegistrySourcesChange struct {
	Tenant          string
	Disable, Enable []string `json:",omitempty"`
}

// TenantRegistrySources is one workspace's record: the cluster registries it
// turned off, sorted, and the book revision of its last change.
type TenantRegistrySources struct {
	Revision uint64
	Disabled []string
}

// Off reports whether the workspace turned the cluster registry id off.
func (r TenantRegistrySources) Off(id string) bool {
	_, found := slices.BinarySearch(r.Disabled, id)
	return found
}

// TenantRegistrySourcesLast is the last user change, kept for its event.
type TenantRegistrySourcesLast struct {
	Origin   UserOperation
	Tenant   string
	From, To uint64
}

type tenantRegistrySourcesCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Records  map[string]TenantRegistrySources `json:",omitempty"`
	Last     *TenantRegistrySourcesLast       `json:",omitempty"`
	Adopted  []settingProvenance              `json:",omitempty"`
}

func validClusterSourceRef(ref string) bool {
	id, ok := strings.CutPrefix(ref, ClusterSourceExternal)
	if !ok {
		id, ok = strings.CutPrefix(ref, ClusterSourceBuiltin)
	}
	return ok && validID(id)
}

func (p Policy) tenantRegistrySources(s state.State) (tenantRegistrySourcesCheckpoint, error) {
	raw, revision, err := readCheckpoint(s, TenantRegistrySourcesKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return tenantRegistrySourcesCheckpoint{}, err
	}
	if raw == nil {
		return tenantRegistrySourcesCheckpoint{Schema: 1, Cluster: p.Cluster}, nil
	}
	var disk tenantRegistrySourcesCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || revision == 0 {
		return tenantRegistrySourcesCheckpoint{}, ErrCatalog
	}
	for tenant, r := range disk.Records {
		if !validID(tenant) || r.Revision == 0 || r.Revision > revision || len(r.Disabled) == 0 || len(r.Disabled) > maxTenantRegistrySources {
			return tenantRegistrySourcesCheckpoint{}, ErrCatalog
		}
		for i, ref := range r.Disabled {
			if !validClusterSourceRef(ref) || i > 0 && r.Disabled[i-1] >= ref {
				return tenantRegistrySourcesCheckpoint{}, ErrCatalog
			}
		}
	}
	if last := disk.Last; last != nil && !validTenantRegistrySourcesLast(*last, p.Cluster, revision) {
		return tenantRegistrySourcesCheckpoint{}, ErrCatalog
	}
	return disk, nil
}

func validTenantRegistrySourcesLast(last TenantRegistrySourcesLast, cluster [32]byte, revision uint64) bool {
	if last.To == 0 || last.To > revision || last.Origin.VerifyOriginal(cluster) != nil {
		return false
	}
	switch last.Origin.Change.Action {
	case TenantRegistrySourcesAction:
		var c TenantRegistrySourcesChange
		return last.Origin.Change.Expected == last.From && canonical(last.Origin.Change.Payload, &c) == nil && c.Tenant == last.Tenant
	case AdoptTenantRegistrySourcesAction:
		var a exportbundle.Adoption
		return canonical(last.Origin.Change.Payload, &a) == nil && a.OldID == TenantRegistrySourcesPrefix+last.Tenant
	}
	return false
}

// TenantRegistrySources is tenant's record; revision 0 and nothing off
// before its first change.
func (p Policy) TenantRegistrySources(s state.State, tenant string) (TenantRegistrySources, error) {
	disk, err := p.tenantRegistrySources(s)
	if err != nil {
		return TenantRegistrySources{}, err
	}
	return disk.Records[tenant], nil
}

// TenantsOff counts, per cluster registry ref (ClusterSourceBuiltin or
// ClusterSourceExternal + ID), the workspaces that turned it off: the
// cluster page's "M of N workspaces on". Names are not given.
func (p Policy) TenantsOff(s state.State) (map[string]int, error) {
	disk, err := p.tenantRegistrySources(s)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, r := range disk.Records {
		for _, ref := range r.Disabled {
			out[ref]++
		}
	}
	return out, nil
}

// clusterSourceExists is a cluster external or built-in registry that is
// not deleted.
func clusterSourceExists(entries []ExternalRegistryEntry, builtin Registries, ref string) bool {
	if id, ok := strings.CutPrefix(ref, ClusterSourceBuiltin); ok {
		e, found := builtin.entries["/"+id]
		return found && !e.Deleted
	}
	id, _ := strings.CutPrefix(ref, ClusterSourceExternal)
	return slices.ContainsFunc(entries, func(e ExternalRegistryEntry) bool {
		return e.Spec.Cluster() && e.Spec.ID == id && !e.Deleted
	})
}

// applyTenantRegistrySources is the record after c. Turning off needs a
// cluster registry that exists; turning on needs one the record has off
// (it may since have been deleted). A change that ends with nothing off
// returns an empty list: the record goes away.
func applyTenantRegistrySources(old TenantRegistrySources, c TenantRegistrySourcesChange, entries []ExternalRegistryEntry, builtin Registries) ([]string, state.Code) {
	if len(c.Disable)+len(c.Enable) == 0 || len(c.Disable)+len(c.Enable) > maxTenantRegistrySources {
		return nil, state.Invalid
	}
	seen := map[string]bool{}
	for _, ref := range append(slices.Clone(c.Disable), c.Enable...) {
		if !validClusterSourceRef(ref) || seen[ref] {
			return nil, state.Invalid
		}
		seen[ref] = true
	}
	next := slices.Clone(old.Disabled)
	for _, ref := range c.Enable {
		i, found := slices.BinarySearch(next, ref)
		if !found {
			return nil, state.ConditionFailed
		}
		next = slices.Delete(next, i, i+1)
	}
	for _, ref := range c.Disable {
		i, found := slices.BinarySearch(next, ref)
		if found || !clusterSourceExists(entries, builtin, ref) {
			return nil, state.ConditionFailed
		}
		next = slices.Insert(next, i, ref)
	}
	if len(next) > maxTenantRegistrySources {
		return nil, state.Invalid
	}
	return next, state.Applied
}

func (p Policy) reduceTenantRegistrySources(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != TenantRegistrySourcesKey {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || op.Change.Action != TenantRegistrySourcesAction && op.Change.Action != AdoptTenantRegistrySourcesAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptTenantRegistrySourcesAction {
		return p.adoptTenantRegistrySources(s, users, op)
	}
	var c TenantRegistrySourcesChange
	if canonical(op.Change.Payload, &c) != nil {
		return nil, state.Invalid
	}
	if t, ok := users.Tenant(c.Tenant); !ok || t.Phase != access.TenantActive {
		return state.Refuse("the tenant is not active")
	}
	disk, err := p.tenantRegistrySources(s)
	if err != nil {
		return nil, state.Invalid
	}
	old := disk.Records[c.Tenant]
	if op.Change.Expected != old.Revision {
		return nil, state.ConditionFailed
	}
	entries, err := p.ExternalRegistries(s)
	if err != nil {
		return nil, state.Invalid
	}
	builtin, err := p.Registries(s)
	if err != nil {
		return nil, state.Invalid
	}
	next, code := applyTenantRegistrySources(old, c, entries, builtin)
	if code == state.ConditionFailed {
		return state.Refuse("a source to enable is not disabled, or a source to disable is already disabled or unknown")
	}
	if code != state.Applied {
		return nil, code
	}
	records := maps.Clone(disk.Records)
	if records == nil {
		records = map[string]TenantRegistrySources{}
	}
	disk.Revision++
	if len(next) == 0 {
		delete(records, c.Tenant)
	} else {
		records[c.Tenant] = TenantRegistrySources{Revision: disk.Revision, Disabled: next}
	}
	disk.Records = records
	disk.Last = &TenantRegistrySourcesLast{Origin: op, Tenant: c.Tenant, From: op.Change.Expected, To: disk.Revision}
	return p.writeTenantRegistrySources(s, disk)
}

func (p Policy) writeTenantRegistrySources(s state.State, out tenantRegistrySourcesCheckpoint) (map[string][]byte, state.Code) {
	if len(out.Records) == 0 {
		out.Records = nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, TenantRegistrySourcesKey, p.Cluster, p.TrustRoot, out.Revision, raw)
}

// tenantRegistrySourcesGone drops the records of workspaces c no longer
// holds or has deleted (Book.TenantGone).
func tenantRegistrySourcesGone(p Policy, s state.State, c access.Catalog) (map[string][]byte, state.Code) {
	if s.Object(TenantRegistrySourcesKey).Revision == 0 {
		return nil, state.Applied
	}
	disk, err := p.tenantRegistrySources(s)
	if err != nil {
		return nil, state.Invalid
	}
	gone := func(t string) bool {
		row, exists := c.Tenant(t)
		return !exists || row.Phase == access.TenantDeleted
	}
	records := maps.Clone(disk.Records)
	maps.DeleteFunc(records, func(t string, _ TenantRegistrySources) bool { return gone(t) })
	adopted := slices.DeleteFunc(slices.Clone(disk.Adopted), func(r settingProvenance) bool { return gone(r.Target) })
	if len(records) == len(disk.Records) && len(adopted) == len(disk.Adopted) {
		return nil, state.Applied
	}
	disk.Records, disk.Adopted, disk.Revision = records, adopted, disk.Revision+1
	return p.writeTenantRegistrySources(s, disk)
}

// authorizeTenantRegistrySources: the workspace's registry manager.
func authorizeTenantRegistrySources(p Policy, s state.State, c access.Catalog, op UserOperation) error {
	if op.Change.Action == AdoptTenantRegistrySourcesAction {
		return authorizeSystemCluster(p, s, c, op)
	}
	var v TenantRegistrySourcesChange
	if canonical(op.Change.Payload, &v) != nil || !validID(v.Tenant) {
		return access.ErrInvalid
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Tenant, access.ManageRegistry, "")
}

func tenantRegistrySourcesEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, err := p.tenantRegistrySources(before)
	if err != nil {
		return err
	}
	next, err := p.tenantRegistrySources(after)
	if err != nil || next.Revision == old.Revision || next.Last == nil || next.Last.To != next.Revision {
		return err
	}
	last := next.Last
	var c TenantRegistrySourcesChange
	if last.Origin.Change.Action == AdoptTenantRegistrySourcesAction {
		// The imported list replaces what was off before.
		was, now := old.Records[last.Tenant].Disabled, next.Records[last.Tenant].Disabled
		c.Tenant = last.Tenant
		c.Disable = slices.DeleteFunc(slices.Clone(now), func(r string) bool { return slices.Contains(was, r) })
		c.Enable = slices.DeleteFunc(slices.Clone(was), func(r string) bool { return slices.Contains(now, r) })
	} else {
		_ = canonical(last.Origin.Change.Payload, &c)
	}
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, last.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, TenantRegistrySourcesSummary(c)
	emit("tenant-registry-sources-changed", "tenant", eventlog.Target{Tenant: c.Tenant}, detail)
	return nil
}

// TenantRegistrySourcesSummary is a change in one line for events and logs.
func TenantRegistrySourcesSummary(c TenantRegistrySourcesChange) string {
	var parts []string
	if len(c.Disable) > 0 {
		parts = append(parts, "off "+strings.Join(c.Disable, ", "))
	}
	if len(c.Enable) > 0 {
		parts = append(parts, "on "+strings.Join(c.Enable, ", "))
	}
	return strings.Join(parts, "; ")
}

// tenantRegistrySourcesBook is the TenantRegistrySourcesKey book (books.go).
var tenantRegistrySourcesBook = Book{
	Key:        TenantRegistrySourcesKey,
	Actions:    []string{TenantRegistrySourcesAction, AdoptTenantRegistrySourcesAction},
	Reduce:     Policy.reduceTenantRegistrySources,
	Authorize:  authorizeTenantRegistrySources,
	Events:     rootEvents(tenantRegistrySourcesEvents),
	TenantGone: tenantRegistrySourcesGone,
}

// clusterRegistryOff reports whether tenant turned the cluster built-in
// registry spec off; false for a workspace's own registry.
func (p Policy) clusterRegistryOff(s state.State, tenant string, spec registry.Specification) (bool, error) {
	if spec.Tenant != "" || tenant == "" {
		return false, nil
	}
	record, err := p.TenantRegistrySources(s, tenant)
	if err != nil {
		return false, err
	}
	return record.Off(ClusterSourceBuiltin + spec.ID), nil
}
