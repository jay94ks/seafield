// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/registry"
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
	if !registryEntry(t, f, spec).Deleted {
		t.Fatal("not deleted")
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
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{"builtin/none"}}, state.ConditionFailed)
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

func TestClusterRegistryHasNoIngressMappingYet(t *testing.T) {
	f, spec := clusterRegistryFixture(t)
	f.apply("admin", "put-registry", 0, RegistryPut{spec}, state.Applied)
	ingress := DefaultRegistryIngress(spec, "node-a", "external")
	f.apply("admin", "set-registry-ingress", 0, RegistryIngressSet{ID: spec.ID, Ingress: &ingress}, state.Forbidden)
}
