// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// A tenant that used builds is held back by their records: the status read
// names each, the start is refused meanwhile, and deleting them (the policy
// last, after its registry is already gone) lets the deletion start.
func TestTenantStatusNamesBuildRecordsThatHoldIt(t *testing.T) {
	f, plan := buildJobFixture(t)
	f.apply("manager", "begin-image-build", 0, plan.Change, state.Applied)
	f.apply("manager", "cancel-image-build", 1, ImageBuildJobSelection{Tenant: "tenant", ID: plan.Spec.ID}, state.Applied)
	closure := buildJobClosure(f, plan.Spec, "CANCELLED")
	buildJobReportFixture(t, f, ImageBuildJobReport{Job: plan.Spec.ID, Action: "complete", Closure: &closure}, state.Applied)

	held := func() string {
		t.Helper()
		status, err := f.p.TenantRetirementStatus(f.s, "tenant", "")
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, r := range status.Remaining {
			if strings.HasPrefix(r.Kind, "build") {
				kinds = append(kinds, r.Kind)
			}
		}
		slices.Sort(kinds)
		return strings.Join(kinds, " ")
	}
	row := func() uint64 {
		catalog, _ := f.p.Catalog(f.s)
		tenant, _ := catalog.Tenant("tenant")
		return tenant.Revision
	}
	want := "build build-context build-policy build-upload"
	if got := held(); got != want {
		t.Fatalf("held by %q, want %q", got, want)
	}
	f.apply("admin", "begin-tenant-retirement", row(), TenantRetirementSelection{Tenant: "tenant", Operation: "too-early"}, state.Invalid)

	book, _ := f.p.ImageBuilds(f.s)
	job, _ := book.Job("tenant", plan.Spec.ID)
	f.apply("manager", "delete-image-build-job", job.Run.Revision, ImageBuildJobSelection{Tenant: "tenant", ID: plan.Spec.ID}, state.Applied)
	f.apply("manager", "delete-build-version", plan.Spec.Number, ImageBuildVersionSelection{Tenant: "tenant", ID: plan.Spec.Version}, state.Applied)
	book, _ = f.p.ImageBuilds(f.s)
	upload, _ := book.Upload("tenant", "retained")
	reclaimed := imagebuild.ReclaimReceipt{Schema: 1, Scope: upload.Scope.Hash(), Version: upload.Version, Native: sha256.Sum256([]byte("injected original artifact closure")), At: 5}
	reclaimed.Signature = ed25519.Sign(f.node, imagebuild.ReclaimReceiptBytes(reclaimed))
	imageBuildOwnerTestReport(t, f, ImageBuildOwnerReport{Tenant: "tenant", Upload: "retained", Action: "reclaimed", Reclaimed: &reclaimed}, state.Applied)
	f.apply("manager", "delete-build-context", 1, ImageBuildSelection{Tenant: "tenant", ID: "source"}, state.Applied)

	registries, _ := f.p.Registries(f.s)
	registry, _ := registries.Entry("tenant", plan.Spec.Policy.Registry)
	f.apply("manager", "stop-registry", registry.Revision, RegistrySelection{Tenant: "tenant", ID: registry.Spec.ID}, state.Applied)
	registry = registryEntry(t, f, registry.Spec)
	run := *registry.Active
	registryReportFixture(t, f, RegistryReport{Tenant: "tenant", ID: registry.Spec.ID, Action: "drain", SpecRevision: run.SpecRevision, Generation: run.Generation}, state.Applied)
	run = *registryEntry(t, f, registry.Spec).Active
	gone, budget := registryClosureFixture(f, run.Reference())
	registryReportFixture(t, f, RegistryReport{Tenant: "tenant", ID: registry.Spec.ID, Action: "closed", SpecRevision: run.SpecRevision, Generation: run.Generation, Gone: gone, Budget: budget}, state.Applied)
	registry = registryEntry(t, f, registry.Spec)
	f.apply("manager", "delete-registry", registry.Revision, RegistrySelection{Tenant: "tenant", ID: registry.Spec.ID}, state.Applied)

	// What is left on the lab cluster: a policy naming a deleted registry.
	if got := held(); got != "build-policy" {
		t.Fatalf("held by %q, want the policy alone", got)
	}
	f.apply("manager", "delete-image-build-policy", 1, ImageBuildSelection{Tenant: "tenant"}, state.Applied)
	if got := held(); got != "" {
		t.Fatalf("still held by %q", got)
	}
	f.apply("admin", "begin-tenant-retirement", row(), TenantRetirementSelection{Tenant: "tenant", Operation: "retire"}, state.Applied)
}
