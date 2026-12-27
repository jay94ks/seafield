// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func adoptAppDocument(app string) string {
	return fmt.Sprintf("name: %s\nservices:\n  web:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.9, aliases: [kept]}}\n    x-sfc: {node: node-a}\nnetworks:\n  lan: {external: true, name: services}\n", app, strings.Repeat("a", 64))
}

// uploadAppItem uploads the item's data as the importer does and returns the
// adopt-app payload that goes with it.
func uploadAppItem(t *testing.T, f *backupCoreFixture, id string, d AppAdoptionData) AppAdopt {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	item := exportbundle.Adoption{Kind: "apps", OldID: d.Tenant + "/" + d.App, OldRevision: 7, BundleID: "bundle-1", Data: data}
	item.Digest = exportbundle.AdoptionDigest(item)
	f.apply(id+"-begin", "begin-app-upload", 0, AppUploadBegin{Tenant: d.Tenant, App: d.App, Deployment: cmp.Or(d.Deployment, d.App), ID: id, Length: len(data), Digest: sha256.Sum256(data)}, state.Applied)
	for index, start := 0, 0; start < len(data); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("%s-part-%d", id, index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: d.Tenant, ID: id, Index: index, Data: data[start:min(len(data), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	item.Data = nil
	return AppAdopt{Tenant: d.Tenant, App: d.App, Operation: "adopt-" + id, Upload: id, Adoption: item}
}

// adopt-app registers an app as a declaration only: down, with the exported
// document as its one version, and an ordinary deploy takes it up from there.
func TestAdoptApp(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"), DefaultNode: "node-a"}
	q := uploadAppItem(t, f, "item", d)
	f.apply("adopt", AdoptAppAction, 0, q, state.Applied)

	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := apps.lookup("tenant/kept")
	if !ok || entry.Adopted == nil || entry.Adopted.ExportDigest != q.Adoption.Digest || entry.Adopted.OldRevision != 7 || entry.Adopted.DefaultNode != "node-a" {
		t.Fatalf("adopted entry: %v %+v", ok, entry.Adopted)
	}
	if _, running := entry.Inventory.Execution(); running || len(entry.Inventory.Claims()) != 0 {
		t.Fatal("an adopted app has an execution or claims")
	}
	if len(apps.uploads) != 0 || len(entry.Versions) != 1 || string(entry.Versions[0].Body) != d.Document || entry.Versions[0].Status != "Retired" {
		t.Fatalf("versions %d uploads %d", len(entry.Versions), len(apps.uploads))
	}
	view := appView(entry, entry.Inventory.Scope())
	if view.Retirement == nil || view.Retirement.Status != "Retired" || view.Retirement.ID != q.Operation || view.Operation.ID != q.Operation {
		t.Fatalf("the adopted app does not read as down: %+v", view)
	}
	items, err := f.p.Adopted(f.s, "apps")
	if err != nil || len(items) != 1 || items["tenant/kept"] != (AdoptedItem{Digest: q.Adoption.Digest, NewID: "tenant/kept"}) {
		t.Fatalf("adopted apps: %v %v", items, err)
	}

	// The same export again writes nothing; other content under the name is
	// refused.
	revision := f.s.Object(AppsKey).Revision
	if _, r := f.try("admin", AdoptAppAction, 0, q); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
	other := q
	other.Adoption.Digest = strings.Repeat("0", 64)
	if _, r := f.try("admin", AdoptAppAction, 0, other); r.Code != state.NotMet || !strings.Contains(r.Reason, "already exists") {
		t.Fatalf("other content under the name: %v %q", r.Code, r.Reason)
	}
	if f.s.Object(AppsKey).Revision != revision {
		t.Fatal("a refused adoption wrote the app book")
	}

	// The book survives a snapshot.
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(raw); err != nil {
		t.Fatal(err)
	}
	if apps, err = f.p.Apps(f.s); err != nil {
		t.Fatal(err)
	}
	if again, ok := apps.lookup("tenant/kept"); !ok || again.Adopted == nil {
		t.Fatal("the snapshot lost the adoption")
	}

	// An ordinary deploy of the stored document takes it up.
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
	if apps, err = f.p.Apps(f.s); err != nil {
		t.Fatal(err)
	}
	entry, _ = apps.lookup("tenant/kept")
	if _, running := entry.Inventory.Execution(); !running || entry.Down != nil || entry.Adopted == nil || len(entry.Versions) != 2 {
		t.Fatalf("after the deploy: running=%v down=%v versions=%d", running, entry.Down, len(entry.Versions))
	}
}

// A reference the cluster does not have refuses the app and names every one.
func TestAdoptAppMissing(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	doc := adoptAppDocument("lost")
	doc = strings.Replace(doc, "name: services", "name: elsewhere", 1)
	doc = strings.Replace(doc, "x-sfc: {node: node-a}", "volumes: [{type: volume, source: data, target: /data}]\n    x-sfc: {node: node-z}", 1)
	doc += "volumes:\n  data: {x-sfc: {uid: 1, gid: 1, mode: '0750'}}\n"
	q := uploadAppItem(t, f, "item", AppAdoptionData{Tenant: "tenant", App: "lost", Document: doc})
	_, r := f.try("admin", AdoptAppAction, 0, q)
	for _, want := range []string{"node node-z", "network elsewhere", "volume data (not registered)"} {
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q lacks %q", r.Code, r.Reason, want)
		}
	}
	bad := q
	bad.Adoption.Digest = strings.Repeat("0", 64)
	if _, r := f.try("admin", AdoptAppAction, 0, bad); r.Code != state.NotMet || !strings.Contains(r.Reason, "digest") {
		t.Fatalf("a wrong digest: %v %q", r.Code, r.Reason)
	}
	if apps, err := f.p.Apps(f.s); err != nil || apps.count() != 0 {
		t.Fatal("a refused app was registered")
	}
}

// An app whose deployment ID is not its name keeps it.
func TestAdoptAppDeploymentID(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Deployment: "old-id", Document: adoptAppDocument("kept")}
	f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := apps.lookup("tenant/kept"); !ok || entry.Inventory.Scope().Deployment != "old-id" || entry.Versions[0].Deployment != "old-id" {
		t.Fatalf("adopted entry: %v", ok)
	}
}

// deployAdopted sends the begin of an ordinary deploy of doc for the adopted
// app and expects code.
func deployAdopted(t *testing.T, f *backupCoreFixture, app, doc, id string, code state.Code) appEntry {
	t.Helper()
	entry, _ := beginAdopted(t, f, app, doc, id, code, nil)
	return entry
}

// beginAdopted is deployAdopted that also returns the reply to the begin and
// lets a test change the request before it is signed.
func beginAdopted(t *testing.T, f *backupCoreFixture, app, doc, id string, code state.Code, edit func(*AppBegin)) (appEntry, state.Result) {
	t.Helper()
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := apps.lookup("tenant/" + app)
	if !ok {
		t.Fatal("no app")
	}
	plan, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: []byte(doc), Project: app, Deployment: app, Node: "node-a"}, AppPlanOptions{})
	if err != nil {
		t.Fatal("plan:", err)
	}
	decoded, err := deployment.DecodeBlueprint(plan)
	if err != nil {
		t.Fatal(err)
	}
	f.apply(id+"-begin", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: app, Deployment: app, ID: id, Length: len(plan), Digest: sha256.Sum256(plan)}, state.Applied)
	for index, start := 0, 0; start < len(plan); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("%s-part-%d", id, index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: id, Index: index, Data: plan[start:min(len(plan), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	begin := AppBegin{Tenant: "tenant", App: app, Deployment: app, Upload: id, Operation: "op-" + id, DefaultNode: decoded.CDDefaultNode()}
	if begin.Local, err = BeginLocal(decoded); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(&begin)
	}
	_, command := signedBeginCAS(t, f, id, entry.Inventory.Revision(), f.s.Object(AppsKey).Revision, begin)
	result := applyDownCAS(t, f, command, code)
	if apps, err = f.p.Apps(f.s); err != nil {
		t.Fatal(err)
	}
	entry, _ = apps.lookup("tenant/" + app)
	return entry, result
}

// The first deployment of an app with continuous delivery brings the policy,
// the pause and the approvers back; only the stored document may do it.
func TestAdoptAppContinuousDelivery(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"),
		CD: &AppAdoptedCD{Policy: cdTestPolicy("automatic"), Paused: true, Approvers: []string{"admin"}}}
	f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)

	other := strings.Replace(d.Document, "16m", "32m", 1)
	if entry := deployAdopted(t, f, "kept", other, "other", state.NotMet); entry.Delivery != nil {
		t.Fatal("another document restored the delivery")
	}
	if entry := deployAdopted(t, f, "kept", d.Document, "no-cd-permission", state.NotMet); entry.Delivery != nil {
		t.Fatal("restored without ManageCD")
	}
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageCD)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	entry := deployAdopted(t, f, "kept", d.Document, "up", state.Applied)
	if entry.Delivery == nil || !entry.Delivery.Paused() || !slices.Equal(entry.Delivery.Approvers(), d.CD.Approvers) || entry.Delivery.Policy().Source.Repository != d.CD.Policy.Source.Repository || entry.Delivery.Policy().Sync.Mode != "automatic" {
		t.Fatalf("delivery: %+v", entry.Delivery)
	}
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(raw); err != nil {
		t.Fatal(err)
	}
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if again, ok := apps.lookup("tenant/kept"); !ok || again.Delivery == nil || !again.Delivery.Paused() {
		t.Fatal("the snapshot lost the delivery")
	}
}

func TestAdoptAppMissingApprover(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"),
		CD: &AppAdoptedCD{Policy: cdTestPolicy("manual"), Approvers: []string{"nobody"}}}
	_, r := f.try("admin", AdoptAppAction, 0, uploadAppItem(t, f, "item", d))
	if r.Code != state.NotMet || !strings.Contains(r.Reason, "approver user nobody") {
		t.Fatalf("%v %q", r.Code, r.Reason)
	}
}

// A disabled account stays an approver, disabled before the adoption or after
// it, and cannot approve.
func TestAdoptAppDisabledApprover(t *testing.T) {
	for _, after := range []bool{false, true} {
		f := managedDNSTaskCoreFixture(t)
		f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageCD)
		f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
		reviewer := access.User{ID: "reviewer", Username: "reviewer", Enabled: after, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte(f.admin.Public().(ed25519.PublicKey)), Enabled: true}}}
		f.apply("user", "put-user", 0, reviewer, state.Applied)
		d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"),
			CD: &AppAdoptedCD{Policy: cdTestPolicy("manual"), Approvers: []string{"reviewer"}}}
		f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
		if after {
			f.changeAccount("disable", "reviewer", func(u *access.User) { u.Enabled = false })
		}
		entry := deployAdopted(t, f, "kept", d.Document, "up", state.Applied)
		catalog, err := f.p.Catalog(f.s)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Delivery == nil || !slices.Equal(entry.Delivery.Approvers(), []string{"reviewer"}) || entry.Delivery.MayDecide(catalog, "reviewer") {
			t.Fatalf("after=%v: %+v", after, entry.Delivery)
		}
	}
}

// The image digests of an item are kept for the first deployment, and one
// that does not read refuses the item.
func TestAdoptAppImages(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	image := deployment.AdoptedImage{Task: "web", Ref: "docker.io/library/nginx:1", Digest: "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)}
	bad := image
	bad.Digest = "docker.io/library/other@sha256:" + strings.Repeat("a", 64)
	q := uploadAppItem(t, f, "bad", AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"), DefaultNode: "node-a", Images: []deployment.AdoptedImage{bad}})
	if _, r := f.try("admin", AdoptAppAction, 0, q); r.Code != state.NotMet || !strings.Contains(r.Reason, "image digests") {
		t.Fatalf("code %v reason %q", r.Code, r.Reason)
	}
	q = uploadAppItem(t, f, "good", AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"), DefaultNode: "node-a", Images: []deployment.AdoptedImage{image}})
	f.apply("adopt", AdoptAppAction, 0, q, state.Applied)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	_, images, err := f.p.oldContainers(f.s, apps, "tenant")
	if err != nil || len(images["kept"]) != 1 || images["kept"][0] != image {
		t.Fatal(images, err)
	}
}
