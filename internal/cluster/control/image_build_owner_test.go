// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

func imageBuildOwnerTestReport(t *testing.T, f *nodeStorageFixture, report ImageBuildOwnerReport, want state.Code) {
	t.Helper()
	b, err := f.p.ImageBuilds(f.s)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := b.Upload(report.Tenant, report.Upload)
	if !ok {
		t.Fatal("missing original upload")
	}
	report.Schema, report.Cluster, report.Owner = 1, f.p.Cluster, u.Scope.Root.Key
	report.Expected, report.RootRevision, report.Epoch = u.Revision, f.s.Object(ImageBuildKey).Revision, f.s.ModuleEpoch()
	report.Signature = ed25519.Sign(f.node, ImageBuildOwnerReportBytes(report))
	cmd, err := report.Command()
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		t.Fatal(report.Action, result, want, err)
	}
	f.s = next
}

func TestImageBuildRetainedVersionMustBeExplicitlyDeletedBeforeOwnerGC(t *testing.T) {
	f, _ := imageBuildFixture(t)
	data := []byte("original")
	publishTestVersion(t, f, "source", "retained", data, nil)
	b, _ := f.p.ImageBuilds(f.s)
	u, _ := b.Upload("tenant", "retained")
	fact := imagebuild.ReclaimReceipt{Schema: 1, Scope: u.Scope.Hash(), Version: u.Version, Native: sha256.Sum256([]byte("native")), At: 3}
	fact.Signature = ed25519.Sign(f.node, imagebuild.ReclaimReceiptBytes(fact))
	imageBuildOwnerTestReport(t, f, ImageBuildOwnerReport{Tenant: "tenant", Upload: "retained", Action: "reclaimed", Reclaimed: &fact}, state.Forbidden)
	f.apply("manager", "delete-build-version", 2, ImageBuildVersionSelection{Tenant: "tenant", ID: u.Version}, state.ConditionFailed)
	f.apply("manager", "delete-build-version", 1, ImageBuildVersionSelection{Tenant: "tenant", ID: u.Version}, state.Applied)
	b, _ = f.p.ImageBuilds(f.s)
	if b.ArtifactReferenced(u) {
		t.Fatal("deleted version remains an active consumer")
	}
	imageBuildOwnerTestReport(t, f, ImageBuildOwnerReport{Tenant: "tenant", Upload: "retained", Action: "reclaimed", Reclaimed: &fact}, state.Applied)
	f.apply("manager", "delete-build-context", 1, ImageBuildSelection{Tenant: "tenant", ID: "source"}, state.Applied)
	f.apply("manager", "delete-image-build-policy", 1, ImageBuildSelection{Tenant: "tenant"}, state.Applied)
	b, _ = f.p.ImageBuilds(f.s)
	if b.RootReferences(u.Scope.Root) != 0 {
		t.Fatal("retired/reclaimed metadata still holds live root refs")
	}
	if f.p.Validate(state.State{}, f.s, state.Command{}) != nil {
		t.Fatal("deleted version/retained original restore")
	}
}
