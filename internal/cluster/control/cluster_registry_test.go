// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/registryroute"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// clusterRegistryFixture is a cluster built-in registry (cluster images 1d):
// no tenant, its data on a cluster-owned Volume, made by the cluster admin.
func clusterRegistryFixture(t *testing.T) (*nodeStorageFixture, registry.Specification) {
	t.Helper()
	f, spec := registryFixture(t)
	scope := volumes.Scope{Cluster: f.p.Cluster, ID: "data", Generation: 1, Registry: "shared"}
	f.apply("manager", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Forbidden)
	f.apply("admin", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Applied)
	spec.Tenant, spec.ID, spec.Volume, spec.Authority = "", "shared", scope, "images.example.test:5443"
	return f, spec
}

func TestClusterRegistryLivesWithoutATenant(t *testing.T) {
	f, spec := clusterRegistryFixture(t)
	f.apply("manager", "put-registry", 0, RegistryPut{spec}, state.Forbidden)
	f.apply("admin", "put-registry", 0, RegistryPut{spec}, state.Applied)
	entry := registryEntry(t, f, spec)
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "reserve", SpecRevision: entry.Revision, Generation: 1}, state.Applied)
	entry = registryEntry(t, f, spec)
	if entry.Active == nil || entry.Generation != 1 {
		t.Fatal("cluster registry did not start")
	}
	resources, _ := f.p.Resources(f.s)
	if r, ok := resources.Quotas.Reservation(spec.BudgetKey()); !ok || r.Tenant != "" || r.Need != spec.Budget {
		t.Fatal("cluster registry not charged to the node", r, ok)
	}
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "serving", SpecRevision: entry.Revision, Generation: 1, Observation: &RegistryObservation{Boot: [32]byte{1}, Certificate: [32]byte{2}}}, state.Applied)
	if _, _, err := f.p.RegistryPage(f.s, f.sessions["manager"], 3, "", ""); err == nil {
		t.Fatal("a workspace manager read the cluster registries")
	}
	if rows, _, err := f.p.RegistryPage(f.s, f.sessions["admin"], 3, "", ""); err != nil || len(rows) != 1 || rows[0].Spec.Tenant != "" {
		t.Fatal("cluster page", rows, err)
	}
	f.apply("manager", "stop-registry", entry.Revision, RegistrySelection{"", spec.ID}, state.Forbidden)
	f.apply("admin", "stop-registry", entry.Revision, RegistrySelection{"", spec.ID}, state.Applied)
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "drain", SpecRevision: entry.Revision, Generation: 1}, state.Applied)
	run := *registryEntry(t, f, spec).Active
	gone, budget := registryClosureFixture(f, run.Reference())
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "closed", SpecRevision: run.SpecRevision, Generation: run.Generation, Gone: gone, Budget: budget}, state.Applied)
	entry = registryEntry(t, f, spec)
	f.apply("admin", "delete-registry", entry.Revision, RegistrySelection{"", spec.ID}, state.Applied)
	deleted := registryEntry(t, f, spec)
	if !deleted.Deleted {
		t.Fatal("not deleted")
	}

	// The name is taken again only when every server can read such a row;
	// the revision and the run generation go on from the deleted one.
	f.apply("admin", "put-registry", deleted.Revision, RegistryPut{spec}, state.NotMet)
	f.features = buildinfo.MustFeatures(append(f.features.List(), buildinfo.AppDeletedNameReuseV1)...)
	f.apply("admin", "put-registry", 0, RegistryPut{spec}, state.ConditionFailed)
	f.apply("admin", "put-registry", deleted.Revision, RegistryPut{spec}, state.Applied)
	entry = registryEntry(t, f, spec)
	if entry.Deleted || entry.Revision != deleted.Revision+1 || entry.Generation != 1 || entry.Closed != nil || entry.Active != nil {
		t.Fatal("taken again", entry.Revision, entry.Generation, entry.Deleted)
	}
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "reserve", SpecRevision: entry.Revision, Generation: 2}, state.Applied)
	if entry = registryEntry(t, f, spec); entry.Active == nil || entry.Generation != 2 {
		t.Fatal("the new registry did not start")
	}
}

// A workspace sees and resolves through a cluster built-in registry until it
// turns the registry off (builtin/<id>).
func TestClusterRegistryServesWorkspacesUntilTurnedOff(t *testing.T) {
	f, spec := clusterRegistryFixture(t)
	f.apply("admin", "put-registry", 0, RegistryPut{spec}, state.Applied)
	entry := registryEntry(t, f, spec)
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "reserve", SpecRevision: entry.Revision, Generation: 1}, state.Applied)
	registryReportFixture(t, f, RegistryReport{ID: spec.ID, Action: "serving", SpecRevision: entry.Revision, Generation: 1, Observation: &RegistryObservation{Boot: [32]byte{1}, Certificate: [32]byte{2}}}, state.Applied)
	resolveTrust(t, f, []access.TrustRule{{Registry: spec.Authority, Repository: "**"}})
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	q := ImageResolveQuery{Ref: spec.Authority + "/team/app:release"}
	read, err := f.p.PlanImageResolve(f.s, f.sessions["manager"], 3, "tenant", q, owner)
	if err != nil || read.Target.Kind != "managed" || read.Target.Source != spec.ID || read.Target.Code != "" || read.Target.Managed == nil {
		t.Fatal("workspace did not resolve through the cluster registry", read.Target, err)
	}
	rows, _, err := f.p.RegistryPage(f.s, f.sessions["manager"], 3, "tenant", "")
	if err != nil || !slices.ContainsFunc(rows, func(v RegistryView) bool { return v.Spec.Tenant == "" && v.Spec.ID == spec.ID && !v.Disabled }) {
		t.Fatal("workspace page lacks the cluster registry", rows, err)
	}
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{"builtin/none"}}, state.NotMet)
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{ClusterSourceBuiltin + spec.ID}}, state.Applied)
	read, err = f.p.PlanImageResolve(f.s, f.sessions["manager"], 3, "tenant", q, owner)
	if err != nil || read.Target.Kind != "managed" || read.Target.Code != "SOURCE_DISABLED" || read.Target.Managed != nil {
		t.Fatal("turned-off cluster registry still served", read.Target, err)
	}
	if !read.Target.Result("SOURCE_DISABLED", nil).ValidQuery(q) {
		t.Fatal("SOURCE_DISABLED on a managed source is not a valid reply")
	}
	rows, _, _ = f.p.RegistryPage(f.s, f.sessions["manager"], 3, "tenant", "")
	if !slices.ContainsFunc(rows, func(v RegistryView) bool { return v.Spec.ID == spec.ID && v.Disabled }) {
		t.Fatal("page does not show the registry as off", rows)
	}
	rows, _, _ = f.p.RegistryPage(f.s, f.sessions["admin"], 3, "", "")
	if !slices.ContainsFunc(rows, func(v RegistryView) bool { return v.Spec.ID == spec.ID && v.TenantsOff == 1 && !v.Disabled }) {
		t.Fatal("cluster page does not count the workspace that turned it off", rows)
	}
	if f.p.ClusterRegistryAllowed(mustCatalog(t, f), f.sessions["manager"], "push", 3) == nil {
		t.Fatal("a workspace manager may push to the cluster registry")
	}
}

func mustCatalog(t *testing.T, f *nodeStorageFixture) access.Catalog {
	t.Helper()
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The cluster's registry goes into the ingress tree as a registry/forward
// node at its authority: host and port of the authority, the port secured,
// under the cluster scope.
func TestClusterRegistryPlaceInIngressTree(t *testing.T) {
	f, spec := clusterRegistryFixture(t)
	f.apply("admin", "put-registry", 0, RegistryPut{spec}, state.Applied)
	op := func(name, address string, v any) tree.Op {
		raw, _ := json.Marshal(v)
		return tree.Op{Op: name, Address: address, Value: raw}
	}
	place := func(id string) *tree.RoutableRef {
		raw, _ := json.Marshal(registryroute.Config{Registry: id})
		return &tree.RoutableRef{Kind: registryroute.Kind.String(), Resolved: registryroute.Kind.String(), Config: raw}
	}
	change := func(expected uint64, want state.Code, ops ...tree.Op) {
		t.Helper()
		f.apply("admin", IngressTreeChangeAction, expected, IngressTreeChange{Scope: IngressClusterScope, Ops: ops}, want)
	}
	change(0, state.Applied, op(tree.OpDomainAdd, "example.test", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}}))
	// Not the authority's port, an unsecured port, another host, a path, an
	// unknown registry: refused.
	change(1, state.ConditionFailed, op(tree.OpRoutableSet, "images.example.test", tree.RoutableValue{Kind: tree.PointHost, Routable: place(spec.ID)}))
	change(1, state.ConditionFailed, op(tree.OpRoutableSet, "images.example.test:5443", tree.RoutableValue{Kind: tree.PointPort, Routable: place(spec.ID)}))
	secured := op(tree.OpPortAdd, "images.example.test:5443", tree.PortValue{Ports: []tree.Port{{Number: 5443, Secured: true}}})
	change(1, state.ConditionFailed, secured, op(tree.OpRoutableSet, "other.example.test:5443", tree.RoutableValue{Kind: tree.PointPort, Routable: place(spec.ID)}))
	change(1, state.ConditionFailed, secured, op(tree.OpRoutableSet, "images.example.test:5443/v2", tree.RoutableValue{Kind: tree.PointPath, Routable: place(spec.ID)}))
	change(1, state.ConditionFailed, secured, op(tree.OpRoutableSet, "images.example.test:5443", tree.RoutableValue{Kind: tree.PointPort, Routable: place("missing")}))
	change(1, state.Applied, secured, op(tree.OpRoutableSet, "images.example.test:5443", tree.RoutableValue{Kind: tree.PointPort, Routable: place(spec.ID)}))
	if reason, err := f.p.registryStillNamed(f.s, "", spec.ID); err != nil || !strings.Contains(reason, "images.example.test") {
		t.Fatal("the place does not hold the name", reason, err)
	}
	if reason, err := f.p.registryStillNamed(f.s, "", "other"); err != nil || reason != "" {
		t.Fatal("another name is held", reason, err)
	}
	b, _ := f.p.IngressTree(f.s)
	pt, ok := b.Tree.Points[tree.PointID(tree.PointPort, tree.Address{Host: "images.example.test", Ports: []uint16{5443}, Path: "/"})]
	if !ok || pt.Routable == nil || pt.Routable.Resolved != registryroute.Kind.String() {
		t.Fatal("place", pt)
	}
}
