// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// EgressKey is the outbound-connection book: the cluster's allow and
// deny lists and each workspace's, one record each ("cluster",
// "tenant/<t>"). An app may reach what any of the cluster's, its
// workspace's and its own allow lists name, and nothing a deny list names.
const EgressKey = "control/egress"

// EgressAction changes one record: payload EgressChange, Change.Expected the
// record revision it was read at (0 for a record that is not there).
const EgressAction = "configure-egress"

// EgressChange is a delta to one record's lists. Scope.Tenant "" is the
// cluster record, and Scope{App: name} with no tenant a cluster app's own
// allow list (sfc-web; Jay 2026-11-29 00:12 KST: unset keeps every public
// address open). Egress has no network level, and a workspace app's list
// is its app.yaml.
type EgressChange struct {
	Scope netpolicy.Scope `json:"scope"`
	netpolicy.Change
}

func egressRecord(scope netpolicy.Scope) string {
	switch {
	case scope.Tenant == "" && scope.App != "":
		return "clusterapp/" + scope.App
	case scope.Tenant == "":
		return "cluster"
	}
	return "tenant/" + scope.Tenant
}

// clusterAppName reports whether name is a cluster app (sfc-web is "web").
func clusterAppName(name string) bool {
	_, ok := deployment.ClusterAppName(deployment.ClusterAppPrefix + name)
	return ok
}

// egressClusterApp reports whether scope is a cluster app's record.
func egressClusterApp(scope netpolicy.Scope) bool {
	return scope.Tenant == "" && scope.App != "" && scope.Network == ""
}

// egressLevel is the grammar level of a record: a cluster app's list is an
// app list (single public addresses and domains, no deny list).
func egressLevel(scope netpolicy.Scope) netpolicy.Level {
	switch {
	case egressClusterApp(scope):
		return netpolicy.App
	case scope.Tenant == "":
		return netpolicy.Cluster
	}
	return netpolicy.Tenant
}

// EgressLast is the last user change, kept for its event.
type EgressLast struct {
	Origin   UserOperation
	Record   string
	From, To uint64
}

type egressCheckpoint struct {
	Schema  uint8
	Cluster [32]byte
	// Revision is the book's: every change and every cleanup raises it, and
	// a changed record takes it as its own revision.
	Revision uint64
	Records  map[string]netpolicy.LevelRecord `json:",omitempty"`
	// Adopted is what an export's item made of a record, by record name; it
	// outlives an emptied record.
	Adopted map[string]PolicyAdopted `json:",omitempty"`
	Last    *EgressLast              `json:",omitempty"`
}

// EgressBook is the committed records; before the first change, revision 0
// and none.
type EgressBook struct {
	Revision    uint64
	Cluster     netpolicy.LevelRecord
	Tenants     map[string]netpolicy.LevelRecord
	ClusterApps map[string]netpolicy.LevelRecord
}

// ClusterAppLayers are the records that bind cluster app name: the
// cluster's deny list (a deny wins at any level; the cluster's allow list
// is for workspace apps) and the app's own allow list. set is false when
// the app's list is empty (never set, or every entry removed), which keeps
// every public address open.
func (b EgressBook) ClusterAppLayers(name string) (layers []netpolicy.Layer, set bool) {
	own := b.ClusterApps[name]
	set = len(own.Allow) != 0
	return []netpolicy.Layer{
		{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: netpolicy.LevelRecord{Revision: b.Cluster.Revision, Deny: b.Cluster.Deny}},
		{From: netpolicy.Origin{Level: netpolicy.App, App: name}, Record: own},
	}, set
}

// recordLayers are the layers of the record scope names, its own last.
func (b EgressBook) recordLayers(scope netpolicy.Scope) []netpolicy.Layer {
	if egressClusterApp(scope) {
		layers, _ := b.ClusterAppLayers(scope.App)
		return layers
	}
	return b.Layers(scope.Tenant)
}

// Layers are the records that bind an app of tenant (cluster first), for
// netpolicy.Combine; the app's own list is added by the caller.
func (b EgressBook) Layers(tenant string) []netpolicy.Layer {
	out := []netpolicy.Layer{{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: b.Cluster}}
	if tenant != "" {
		out = append(out, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: tenant}, Record: b.Tenants[tenant]})
	}
	return out
}

// Egress is the committed book.
func (p Policy) Egress(s state.State) (EgressBook, error) {
	disk, err := p.egress(s)
	if err != nil {
		return EgressBook{}, err
	}
	b := EgressBook{Revision: disk.Revision, Cluster: disk.Records["cluster"], Tenants: map[string]netpolicy.LevelRecord{}, ClusterApps: map[string]netpolicy.LevelRecord{}}
	for k, r := range disk.Records {
		if t, ok := strings.CutPrefix(k, "tenant/"); ok {
			b.Tenants[t] = r
		}
		if a, ok := strings.CutPrefix(k, "clusterapp/"); ok {
			b.ClusterApps[a] = r
		}
	}
	return b, nil
}

// EffectiveEgress is what an app may reach (contract section 5): the
// cluster's and its workspace's allow lists joined, minus every deny.
// scope.App's own list (app.yaml x-sfc.egress) joins in step 3.
func (p Policy) EffectiveEgress(s state.State, scope netpolicy.Scope) (netpolicy.Effective, error) {
	if scope.Tenant == "" && scope.App != "" || scope.Network != "" {
		return netpolicy.Effective{}, ErrCatalog
	}
	return p.effectiveEgress(s, scope)
}

// ClusterAppEgress is what cluster app name may reach when set: its own
// allow list minus the cluster's denies. Not set, it keeps the automatic
// list (every public address).
func (p Policy) ClusterAppEgress(s state.State, name string) (eff netpolicy.Effective, set bool, err error) {
	if !clusterAppName(name) {
		return netpolicy.Effective{}, false, ErrCatalog
	}
	b, err := p.Egress(s)
	if err != nil {
		return netpolicy.Effective{}, false, err
	}
	layers, set := b.ClusterAppLayers(name)
	return netpolicy.Combine(netpolicy.Union, layers...), set, nil
}

func (p Policy) effectiveEgress(s state.State, scope netpolicy.Scope) (netpolicy.Effective, error) {
	b, err := p.Egress(s)
	if err != nil {
		return netpolicy.Effective{}, err
	}
	layers := b.Layers(scope.Tenant)
	if scope.App != "" {
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return netpolicy.Effective{}, err
		}
		layers = append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.App, Tenant: scope.Tenant, App: scope.App}, Record: appEgress(apps, scope.Tenant, scope.App)})
	}
	return netpolicy.Combine(netpolicy.Union, layers...), nil
}

// appEgress is the app's x-sfc.egress from its current document, or nothing
// when it has none or no document.
func appEgress(apps Apps, tenant, app string) netpolicy.LevelRecord {
	e, ok := apps.lookup(appKey(tenant, app))
	if !ok {
		return netpolicy.LevelRecord{}
	}
	x, ok := e.Inventory.Execution()
	if !ok {
		return netpolicy.LevelRecord{}
	}
	doc := x.Blueprint().OriginalDocument()
	if doc == nil {
		return netpolicy.LevelRecord{}
	}
	parse := deployment.ParseCompose
	if e.Standalone != nil {
		parse = deployment.ParseStandalone
	}
	c, err := parse(doc.Body)
	if err != nil {
		return netpolicy.LevelRecord{}
	}
	return c.EgressAllow()
}

// EgressTask is one workspace Task address placed on a server, for its
// egress table.
type EgressTask struct {
	Tenant, App string
	Address     netip.Addr
}

// EgressTasks are the IPv4 addresses of every Task the server node runs,
// with their app (sorted by address). An address of a Task that has not
// started yet is harmless in the table: nothing sends from it.
func (p Policy) EgressTasks(s state.State, node string) []EgressTask {
	var out []EgressTask
	for key, o := range s.Objects("workload/task/") {
		if !o.Present {
			continue
		}
		g, err := deployment.DecodeGoalResources(p.Cluster, key, o)
		if err != nil || g.Goal.Kind != "task" || g.Goal.Node != node {
			continue
		}
		var service deployment.ComposeService
		if canonical(g.Goal.Config, &service) != nil {
			continue
		}
		for _, a := range service.Networks {
			if addr, err := netip.ParseAddr(a.IPv4); err == nil && addr.Is4() {
				out = append(out, EgressTask{Tenant: g.Goal.Tenant, App: g.Goal.App, Address: addr})
			}
		}
	}
	slices.SortFunc(out, func(a, b EgressTask) int { return a.Address.Compare(b.Address) })
	return slices.CompactFunc(out, func(a, b EgressTask) bool { return a.Address == b.Address })
}

func (p Policy) egress(s state.State) (egressCheckpoint, error) {
	raw, revision, err := readCheckpoint(s, EgressKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return egressCheckpoint{}, err
	}
	if raw == nil {
		return egressCheckpoint{Schema: 1, Cluster: p.Cluster}, nil
	}
	var disk egressCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision {
		return egressCheckpoint{}, ErrCatalog
	}
	for k, r := range disk.Records {
		scope, ok := egressRecordScope(k)
		if !ok || r.Revision == 0 || r.Revision > revision || len(r.Allow)+len(r.Deny) == 0 {
			return egressCheckpoint{}, ErrCatalog
		}
		if !canonicalRecord(egressLevel(scope), r) {
			return egressCheckpoint{}, ErrCatalog
		}
	}
	for k := range disk.Adopted {
		if _, ok := egressRecordScope(k); !ok {
			return egressCheckpoint{}, ErrCatalog
		}
	}
	if last := disk.Last; last != nil {
		c, ok := egressLastChange(last)
		adopt := last.Origin.Change.Action == AdoptEgressAction
		if last.To == 0 || last.To > revision || last.From >= last.To || last.Origin.VerifyOriginal(p.Cluster) != nil || !ok || egressRecord(c.Scope) != last.Record {
			return egressCheckpoint{}, ErrCatalog
		}
		if adopt {
			if !egressAdoptOrigin(last, disk.Adopted) {
				return egressCheckpoint{}, ErrCatalog
			}
		} else if last.Origin.Change.Action != EgressAction || last.Origin.Change.Expected != last.From {
			return egressCheckpoint{}, ErrCatalog
		}
	}
	return disk, nil
}

// canonicalRecord checks a stored record's form only (kind and canonical
// text, sorted, no repeats), not the address classes: a later change to the
// reserved or private tables never makes a stored book unreadable.
func canonicalRecord(level netpolicy.Level, r netpolicy.LevelRecord) bool {
	for _, x := range []struct {
		list    netpolicy.List
		entries []string
	}{{netpolicy.Allow, r.Allow}, {netpolicy.Deny, r.Deny}} {
		for i, e := range x.entries {
			if !netpolicy.Egress.Canonical(level, x.list, e) || i > 0 && x.entries[i-1] >= e {
				return false
			}
		}
	}
	return true
}

func egressRecordScope(k string) (netpolicy.Scope, bool) {
	if k == "cluster" {
		return netpolicy.Scope{}, true
	}
	if a, ok := strings.CutPrefix(k, "clusterapp/"); ok {
		return netpolicy.Scope{App: a}, a != "" && !strings.Contains(a, "/")
	}
	t, ok := strings.CutPrefix(k, "tenant/")
	return netpolicy.Scope{Tenant: t}, ok && t != "" && !strings.Contains(t, "/")
}

// CodeConflict is a change read at another revision (contract section 6).
const CodeConflict = "CONFLICT"

// tenantPrefixes are every workspace network's address pools.
func (p Policy) tenantPrefixes(s state.State) ([]netip.Prefix, error) {
	if !s.Object(ResourcesKey).Present {
		return nil, nil
	}
	r, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	return r.Networks.TenantPrefixes(), nil
}

// CheckEgressChange is the record a change leaves, or why it is refused (a
// *netpolicy.Error with the shared code): the level's grammar and address
// classes, an allow entry that names only a workspace network
// (RESERVED_ENTRY), the record revision (CONFLICT), and an allow entry a
// deny at its level or above already covers (ENTRY_DENIED).
func (p Policy) CheckEgressChange(s state.State, book EgressBook, expected uint64, c EgressChange) (netpolicy.LevelRecord, error) {
	if c.Scope.Network != "" || c.Scope.App != "" && c.Scope.Tenant != "" {
		return netpolicy.LevelRecord{}, &netpolicy.Error{Code: netpolicy.CodeInvalid, Reason: "egress has cluster, tenant and cluster app records; a workspace app's list is its app.yaml"}
	}
	if egressClusterApp(c.Scope) && !clusterAppName(c.Scope.App) {
		return netpolicy.LevelRecord{}, &netpolicy.Error{Code: netpolicy.CodeInvalid, Reason: "not a cluster app"}
	}
	level := egressLevel(c.Scope)
	layers := book.recordLayers(c.Scope)
	current := layers[len(layers)-1].Record
	if expected != current.Revision {
		return netpolicy.LevelRecord{}, &netpolicy.Error{Code: CodeConflict, Reason: "the record changed"}
	}
	if c.Allow != nil {
		pools, err := p.tenantPrefixes(s)
		if err != nil {
			return netpolicy.LevelRecord{}, err
		}
		for _, raw := range c.Allow.Add {
			e, err := netpolicy.Egress.Parse(level, netpolicy.Allow, raw)
			if err != nil {
				return netpolicy.LevelRecord{}, err
			}
			for _, pool := range pools {
				if e.Kind&(netpolicy.Addr|netpolicy.Prefix) != 0 && pool.Bits() <= e.Prefix.Bits() && pool.Contains(e.Prefix.Addr()) {
					return netpolicy.LevelRecord{}, &netpolicy.Error{Code: netpolicy.CodeReserved, Entry: raw, Reason: "a workspace network range"}
				}
			}
		}
	}
	next, err := netpolicy.Egress.Apply(level, current, c.Change, netpolicy.Denies(layers[:len(layers)-1]...))
	if err != nil {
		return netpolicy.LevelRecord{}, err
	}
	next.Revision = book.Revision + 1
	return next, nil
}

func (p Policy) reduceEgress(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != EgressKey {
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
	if err != nil || op.Change.Action != EgressAction && op.Change.Action != AdoptEgressAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptEgressAction {
		return p.adoptEgress(s, users, op)
	}
	var c EgressChange
	if canonical(op.Change.Payload, &c) != nil {
		return nil, state.Invalid
	}
	if c.Scope.Tenant != "" {
		if t, ok := users.Tenant(c.Scope.Tenant); !ok || t.Phase != access.TenantActive {
			return state.Refuse("the tenant is not active")
		}
	}
	disk, err := p.egress(s)
	if err != nil {
		return nil, state.Invalid
	}
	book, _ := p.Egress(s)
	next, err := p.CheckEgressChange(s, book, op.Change.Expected, c)
	var refused *netpolicy.Error
	switch {
	case errors.As(err, &refused) && refused.Code == CodeConflict:
		return nil, state.ConditionFailed
	case err != nil:
		return nil, state.Invalid
	}
	records := maps.Clone(disk.Records)
	if records == nil {
		records = map[string]netpolicy.LevelRecord{}
	}
	if len(next.Allow)+len(next.Deny) == 0 {
		delete(records, egressRecord(c.Scope)) // back to "never set", revision 0
	} else {
		records[egressRecord(c.Scope)] = next
	}
	disk.Records, disk.Revision = records, disk.Revision+1
	disk.Last = &EgressLast{Origin: op, Record: egressRecord(c.Scope), From: op.Change.Expected, To: disk.Revision}
	return p.writeEgress(s, disk)
}

func (p Policy) writeEgress(s state.State, out egressCheckpoint) (map[string][]byte, state.Code) {
	if len(out.Records) == 0 {
		out.Records = nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, state.ConditionFailed
	}
	return writeCheckpoint(s, EgressKey, p.Cluster, p.TrustRoot, out.Revision, raw)
}

// egressTenantGone drops the records of workspaces c no longer holds or has
// deleted, inside the catalog command that does it (Book.TenantGone).
func egressTenantGone(p Policy, s state.State, c access.Catalog) (map[string][]byte, state.Code) {
	if s.Object(EgressKey).Revision == 0 {
		return nil, state.Applied
	}
	disk, err := p.egress(s)
	if err != nil {
		return nil, state.Invalid
	}
	records, adopted := maps.Clone(disk.Records), maps.Clone(disk.Adopted)
	gone := func(k string) bool {
		t, ok := strings.CutPrefix(k, "tenant/")
		if !ok {
			return false
		}
		row, exists := c.Tenant(t)
		return !exists || row.Phase == access.TenantDeleted
	}
	for k := range disk.Records {
		if gone(k) {
			delete(records, k)
		}
	}
	for k := range disk.Adopted {
		if gone(k) {
			delete(adopted, k)
		}
	}
	if len(records) == len(disk.Records) && len(adopted) == len(disk.Adopted) {
		return nil, state.Applied
	}
	disk.Adopted = adopted
	// Last stays the last user change: a cleanup is no user's change, so
	// egressEvents emits nothing for it (Last.To no longer matches).
	disk.Records, disk.Revision = records, disk.Revision+1
	return p.writeEgress(s, disk)
}

// authorizeEgress: the cluster record takes a cluster manager, a workspace
// record that workspace's network permission (Jay 2026-11-28 23:24 KST).
func authorizeEgress(p Policy, _ state.State, c access.Catalog, op UserOperation) error {
	var v EgressChange
	if op.Change.Action == AdoptEgressAction {
		var a exportbundle.Adoption
		scope, ok := egressRecordScope("")
		if canonical(op.Change.Payload, &a) == nil {
			scope, ok = egressRecordScope(a.OldID)
		}
		if !ok {
			return access.ErrInvalid
		}
		v.Scope = scope
	} else if canonical(op.Change.Payload, &v) != nil {
		return access.ErrInvalid
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, v.Scope.Tenant, egressEditAction(v.Scope), "")
}

func egressEditAction(scope netpolicy.Scope) access.Action {
	if scope.Tenant == "" {
		return access.ManageCluster
	}
	return access.ManageNetwork
}

// egressBook is the EgressKey Raft book (see book.go).
var egressBook = Book{
	Key:        EgressKey,
	Actions:    []string{EgressAction, AdoptEgressAction},
	Reduce:     Policy.reduceEgress,
	Authorize:  authorizeEgress,
	Events:     rootEvents(egressEvents),
	TenantGone: egressTenantGone,
}

// EgressSummary is a change in one line for events and logs.
func EgressSummary(c netpolicy.Change) string {
	var parts []string
	for _, x := range []struct {
		what string
		d    *netpolicy.ListDelta
	}{{"allow", c.Allow}, {"deny", c.Deny}} {
		if x.d == nil {
			continue
		}
		if len(x.d.Add) != 0 {
			parts = append(parts, x.what+" +"+strings.Join(x.d.Add, ","))
		}
		if len(x.d.Remove) != 0 {
			parts = append(parts, x.what+" -"+strings.Join(x.d.Remove, ","))
		}
	}
	return strings.Join(parts, "; ")
}

func egressEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, err := p.egress(before)
	if err != nil {
		return err
	}
	next, err := p.egress(after)
	if err != nil || next.Revision == old.Revision || next.Last == nil || next.Last.To != next.Revision {
		return err
	}
	last := next.Last
	c, _ := egressLastChange(last)
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, last.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, EgressSummary(c.Change)
	if egressClusterApp(c.Scope) {
		detail.Reason = "cluster app " + c.Scope.App + ": " + detail.Reason
	}
	if c.Scope.Tenant == "" {
		emit("cluster-egress-changed", "cluster", eventlog.Target{}, detail)
	} else {
		emit("tenant-egress-changed", "tenant", eventlog.Target{Tenant: c.Scope.Tenant}, detail)
	}
	return nil
}

// EgressQuery names the record to read: Tenant "" is the cluster's.
type EgressQuery struct {
	Scope netpolicy.Scope `json:"scope"`
}

// EgressInherited is what the levels above the read one set.
type EgressInherited struct {
	Allow []netpolicy.Sourced `json:"allow,omitempty"`
	Deny  []netpolicy.Sourced `json:"deny,omitempty"`
}

// EgressView is one record as the shared read reply (contract section 5):
// its own lists, what it inherits, the joined result and what a deny took
// out of it, and whether the reader may change it (sfcd decides).
type EgressView struct {
	Schema    uint8                 `json:"schema"`
	Scope     netpolicy.Scope       `json:"scope"`
	Revision  uint64                `json:"revision"`
	Own       netpolicy.LevelRecord `json:"own"`
	Inherited EgressInherited       `json:"inherited"`
	Effective []netpolicy.Sourced   `json:"effective,omitempty"`
	Removed   []netpolicy.Removed   `json:"removed,omitempty"`
	Editable  bool                  `json:"editable"`
	// Automatic: a cluster app with no list of its own, so every public
	// address stays open (private and cluster ranges never).
	Automatic bool `json:"automatic,omitempty"`
}

func (v EgressView) Valid() bool {
	if v.Schema != 1 || v.Scope.Network != "" || v.Revision != v.Own.Revision {
		return false
	}
	if egressClusterApp(v.Scope) {
		// A cluster app's own list: a record of its own, allow only.
		return len(v.Own.Deny) == 0 && v.Automatic == (len(v.Own.Allow) == 0) && canonicalRecord(netpolicy.App, v.Own)
	}
	if v.Automatic {
		return false
	}
	if v.Scope.App != "" {
		// An app's own list is its app.yaml x-sfc.egress: no deny list, no
		// revision of its own, changed only by a deploy.
		return v.Scope.Tenant != "" && v.Revision == 0 && len(v.Own.Deny) == 0 && !v.Editable && canonicalRecord(netpolicy.App, v.Own)
	}
	return canonicalRecord(egressLevel(v.Scope), v.Own)
}

// ErrNoSuchTenant refuses a read that names a tenant the catalog does not
// have. Only a system administrator who manages the cluster (and so may
// list every tenant) is told; anyone else gets access.ErrDenied, and
// ErrNoSuchTenant is that too for code that checks only ErrDenied.
var ErrNoSuchTenant = fmt.Errorf("no such tenant: %w", access.ErrDenied)

// ReadEgress is one record: the cluster's for anyone signed in, a
// workspace's for anyone who may read that workspace (its apps are bound by
// both). With an App it is that app's view for the same readers: its own
// list from its current app.yaml (read only, revision 0), the cluster and
// workspace lists inherited, and what the three join to.
func (p Policy) ReadEgress(s state.State, session access.Session, at int64, q EgressQuery) (EgressView, error) {
	current, err := p.Current(s)
	if err != nil {
		return EgressView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return EgressView{}, err
	}
	issuer, tenant := current.Issuer(session.Issuer), q.Scope.Tenant
	if _, ok := c.Tenant(tenant); tenant != "" && !ok && c.SystemAllowed(session.User) && c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") == nil {
		return EgressView{}, ErrNoSuchTenant
	}
	if q.Scope.Network != "" || egressClusterApp(q.Scope) && !clusterAppName(q.Scope.App) || tenant == "" && c.VerifySession(session, p.Cluster, issuer, at) != nil || tenant != "" && c.AuthorizeSession(session, p.Cluster, issuer, at, tenant, access.Read, "") != nil {
		return EgressView{}, access.ErrDenied
	}
	if _, ok := c.Tenant(tenant); tenant != "" && !ok {
		return EgressView{}, ErrNoSuchTenant
	}
	book, err := current.Egress(s)
	if err != nil {
		return EgressView{}, err
	}
	layers := book.recordLayers(q.Scope)
	if q.Scope.App != "" && tenant != "" {
		apps, err := current.readOnlyApps(s)
		if err != nil {
			return EgressView{}, err
		}
		if _, ok := apps.lookup(appKey(tenant, q.Scope.App)); !ok {
			return EgressView{}, access.ErrDenied
		}
		layers = append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.App, Tenant: tenant, App: q.Scope.App}, Record: appEgress(apps, tenant, q.Scope.App)})
	}
	own := layers[len(layers)-1]
	eff := netpolicy.Combine(netpolicy.Union, layers...)
	v := EgressView{Schema: 1, Scope: q.Scope, Revision: own.Record.Revision, Own: own.Record, Effective: eff.Entries, Removed: eff.Removed}
	for _, l := range layers[:len(layers)-1] {
		v.Inherited.Allow = append(v.Inherited.Allow, netpolicy.Combine(netpolicy.Union, l).Entries...)
		for _, d := range netpolicy.Denies(l) {
			v.Inherited.Deny = append(v.Inherited.Deny, netpolicy.Sourced{Entry: d.Entry, From: d.From})
		}
	}
	v.Automatic = egressClusterApp(q.Scope) && len(own.Record.Allow) == 0
	v.Editable = (q.Scope.App == "" || tenant == "") && c.AuthorizeSession(session, p.Cluster, issuer, at, tenant, egressEditAction(q.Scope), "") == nil
	return v, nil
}
