// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// takeBack is the removal the importer sends for an item a later export does
// not have.
func takeBack(kind, oldID, replaces string) exportbundle.Adoption {
	a := exportbundle.Adoption{Kind: kind, OldID: oldID, BundleID: "bundle-2", Replaces: replaces}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func refusedWith(t *testing.T, f *backupCoreFixture, action string, payload any, want string) {
	t.Helper()
	before := f.s
	_, r := f.try("admin", action, 0, payload)
	if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
		t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
	}
	f.s = before
}

// A later export replaces an adopted app that nothing has touched, or takes it
// back.
func TestAdoptAppAgain(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"), DefaultNode: "node-a"}
	first := uploadAppItem(t, f, "one", d)
	f.apply("adopt", AdoptAppAction, 0, first, state.Applied)

	d.Document += "\n# changed\n"
	second := uploadAppItem(t, f, "two", d)
	refusedWith(t, f, AdoptAppAction, second, "already exists")
	wrong := second
	wrong.Adoption.Replaces = strings.Repeat("0", 64)
	refusedWith(t, f, AdoptAppAction, wrong, "does not replace")
	second.Adoption.Replaces = first.Adoption.Digest
	f.apply("replace", AdoptAppAction, 0, second, state.Applied)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := apps.lookup("tenant/kept")
	if !ok || entry.Adopted.ExportDigest != second.Adoption.Digest || len(entry.Versions) != 1 || string(entry.Versions[0].Body) != d.Document || len(apps.uploads) != 0 {
		t.Fatalf("replaced entry: %v %+v", ok, entry.Adopted)
	}

	removal := AppAdopt{Tenant: "tenant", App: "kept", Operation: "gone", Adoption: takeBack("apps", "tenant/kept", first.Adoption.Digest)}
	refusedWith(t, f, AdoptAppAction, removal, "does not replace")
	removal.Adoption = takeBack("apps", "tenant/kept", second.Adoption.Digest)
	f.apply("remove", AdoptAppAction, 0, removal, state.Applied)
	if apps, err = f.p.Apps(f.s); err != nil {
		t.Fatal(err)
	}
	if _, ok := apps.lookup("tenant/kept"); ok {
		t.Fatal("the app is still recorded")
	}
	if items, err := f.p.Adopted(f.s, "apps"); err != nil || len(items) != 0 {
		t.Fatalf("adopted apps: %v %v", items, err)
	}
	refusedWith(t, f, AdoptAppAction, removal, "nothing to take back")
}

// An app that was deployed here is not replaced or removed.
func TestAdoptAppAgainAfterADeploy(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"), DefaultNode: "node-a"}
	first := uploadAppItem(t, f, "one", d)
	f.apply("adopt", AdoptAppAction, 0, first, state.Applied)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := apps.lookup("tenant/kept")
	plan, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: []byte(d.Document), Project: "kept", Deployment: "kept", Node: "node-a"}, AppPlanOptions{})
	if err != nil {
		t.Fatal("plan:", err)
	}
	f.apply("up-begin", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: "kept", Deployment: "kept", ID: "up", Length: len(plan), Digest: sha256.Sum256(plan)}, state.Applied)
	for index, start := 0, 0; start < len(plan); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("up-part-%d", index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: "up", Index: index, Data: plan[start:min(len(plan), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	_, command := signedBeginCAS(t, f, "up", entry.Inventory.Revision(), f.s.Object(AppsKey).Revision, AppBegin{Tenant: "tenant", App: "kept", Deployment: "kept", Upload: "up", Operation: "up-kept"})
	applyDownCAS(t, f, command, state.Applied)

	removal := AppAdopt{Tenant: "tenant", App: "kept", Operation: "gone", Adoption: takeBack("apps", "tenant/kept", first.Adoption.Digest)}
	refusedWith(t, f, AdoptAppAction, removal, "changed in this cluster")
}
