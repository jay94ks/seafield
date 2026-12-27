// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"gopkg.in/yaml.v3"
)

// The server that services naming none are placed on is part of what a new
// cluster needs to deploy the document again.
func TestDeclarationsCarryTheDefaultServerOfTheDeployedDocument(t *testing.T) {
	f, app := beginImageReplacement(t)
	newAppScenario(t, f, app).run()
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if d := apps.Declarations(); len(d) != 1 || d[0].DefaultNode != "" {
		t.Fatalf("a plan without a document names a default server: %+v", d)
	}
	e, _ := apps.Execution("tenant", app)
	raw, _ := e.Blueprint().Encode()
	var record struct{ Input deployment.Compose }
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	web := record.Input.Services["web"]
	web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode, web.Sfc.Instance = "", nil, 0, nil
	record.Input.Services["web"] = web
	document, err := yaml.Marshal(record.Input)
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := f.p.Catalog(f.s)
	planning, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	planning.Project, planning.Deployment, planning.DefaultNode = app, "deploy", "node-a"
	plan, err := deployment.CompileAppDocument(document, catalog, planning)
	if err != nil {
		t.Fatal(err, "\n", string(document))
	}
	artifact, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	f.apply("default-upload", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: app, Deployment: "deploy", ID: "default", Length: len(artifact), Digest: sha256.Sum256(artifact)}, state.Applied)
	for start, index := 0, 0; start < len(artifact); start, index = start+deployment.ArtifactPartBytes, index+1 {
		f.apply("default-part-"+string(rune('a'+index)), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: "default", Index: index, Data: artifact[start:min(len(artifact), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	apps, _ = f.p.Apps(f.s)
	entry := apps.entries[appKey("tenant", app)]
	target := entry.beginTarget()
	f.apply("accept-default", "begin-app", entry.Inventory.Revision(), AppBegin{Target: &target, Tenant: "tenant", App: app, Deployment: "deploy", Upload: "default", Operation: "defaulted"}, state.Applied)
	apps, err = f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	d := apps.Declarations()
	if len(d) != 1 || d[0].DefaultNode != "node-a" || string(d[0].Body) != string(document) {
		t.Fatalf("declaration = %+v", d)
	}
}

// The continuous delivery of an app, its pause and its approvers are part of
// the declaration.
func TestDeclarationsCarryContinuousDelivery(t *testing.T) {
	f, _ := fieldCASFixture(t)
	f.session.Scopes = append(f.session.Scopes, access.Scope{Tenant: "tenant", Actions: []access.Action{access.Read, access.ManageCD}})
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	delivery := func() deployment.Delivery {
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		d, ok := apps.Delivery("tenant", "source-app")
		if !ok {
			t.Fatal("no delivery")
		}
		return d
	}
	applyRestartCore(t, f, signedAs(t, f, f.session, "grant", "grant-cd-approver", delivery().Revision(), AppCDApproverChange{Tenant: "tenant", App: "source-app", User: "admin"}), state.Applied)
	applyRestartCore(t, f, signedAs(t, f, f.session, "pause", "pause-app-cd", delivery().Revision(), AppCDChange{Tenant: "tenant", App: "source-app"}), state.Applied)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range apps.Declarations() {
		if d.App != "source-app" {
			continue
		}
		if d.Deployment == "" || d.CD == nil || !d.CD.Paused || !slices.Equal(d.CD.Approvers, []string{"admin"}) || d.CD.Policy.Source.Repository != delivery().Policy().Source.Repository || d.CDOff {
			t.Fatalf("declaration = %+v cd = %+v", d.Deployment, d.CD)
		}
		return
	}
	t.Fatal("no declaration")
}
