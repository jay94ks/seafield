// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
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
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/secrets"
)

// An app imported without continuous delivery runs the fields and services it
// kept over its document.
func TestAdoptAppLayers(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"),
		LocalDocument: "services:\n  extra:\n    image: docker.io/library/php@sha256:" + strings.Repeat("b", 64) + "\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.10}}\n    x-sfc: {node: node-a}\nnetworks:\n  lan: {external: true, name: services}\n",
		Overlays:      []deployment.AppFieldOverlay{{Path: []string{"services", "web", "environment", "A"}, Value: json.RawMessage(`"b"`), Revision: 1, Actor: "admin"}}}
	f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)

	check := func(plan deployment.Blueprint) {
		t.Helper()
		tasks := 0
		for _, step := range plan.Steps() {
			if step.Kind == "task" {
				tasks++
			}
		}
		input, err := plan.OriginalDocument().EffectiveInput(plan.Scope())
		if err != nil || tasks != 2 || input.Services["web"].Environment["A"] != "b" {
			t.Fatalf("the layers are not applied: %d tasks, %v", tasks, err)
		}
	}

	// Deploy and finish it, as the nodes would.
	run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
	var entry appEntry
	lookup := func() {
		t.Helper()
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		entry, _ = apps.lookup("tenant/kept")
	}
	up := func(id string, revision uint64) {
		t.Helper()
		deployAdopted(t, f, "kept", d.Document, id, state.Applied)
		_, execution := run.execution()
		check(execution.Blueprint())
		lookup()
		last := entry.Versions[len(entry.Versions)-1]
		if last.Revision != revision || string(last.LocalBody) != d.LocalDocument || last.LocalLength == 0 || len(last.Overlays) != 1 || !bytes.Equal(last.Body, []byte(d.Document)) {
			t.Fatalf("version: %+v", last.AppRevisionView)
		}
		if !run.drive() {
			t.Fatalf("the execution stopped: %v", run.stuck)
		}
		run.finish()
	}
	up("first", 2)

	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(raw); err != nil {
		t.Fatal(err)
	}
	lookup()

	// While the app is up, the stored document is an ordinary file: the plan
	// lists the added service as one the file no longer declares, and keeps
	// it running.
	request := AppPlanRequest{Document: []byte(d.Document), Project: "kept", Deployment: "kept", Diff: true}
	diff, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", request, AppPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(diff, []byte(`"Key":"workload/task/tenant/kept/extra","Action":"KeepOrphan"`)) {
		t.Fatalf("the plan does not list the added service: %s", diff)
	}

	// Down and brought up again, the newest version's layers come back.
	f.apply("down", "down-app", entry.Inventory.Revision(), AppDown{Tenant: "tenant", App: "kept", Operation: "stop"}, state.Applied)
	retireAdopted(t, f, "kept")
	up("second", 3)

	// Another document drops the layers, as a file deploy always did.
	other := strings.Replace(d.Document, "16m", "32m", 1)
	plan, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: []byte(other), Project: "kept", Deployment: "kept", Node: "node-a"}, AppPlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := deployment.DecodeBlueprint(plan)
	if err != nil || decoded.HasDocumentOverrides() {
		t.Fatalf("another document took the layers: %v", err)
	}
}

// With continuous delivery the kept fields have no owner objects yet: the
// delivery applies them as they are and anchors them once its first deploy
// succeeds. It does so for a delivery the import restores and for one the
// stored document declares.
func TestAdoptAppLayersContinuousDelivery(t *testing.T) {
	for name, restored := range map[string]bool{"restored": true, "declared": false} {
		t.Run(name, func(t *testing.T) {
			f := managedDNSTaskCoreFixture(t)
			d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"),
				Overlays: []deployment.AppFieldOverlay{{Path: []string{"services", "web", "environment", "A"}, Value: json.RawMessage(`"b"`), Revision: 3, Actor: "admin"}}}
			if restored {
				d.CD = &AppAdoptedCD{Policy: cdTestPolicy("automatic"), Paused: true}
			} else {
				d.Document += progressiveCDBlock
			}
			f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
			f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageCD)
			f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))

			entry := deployAdopted(t, f, "kept", d.Document, "up", state.Applied)
			if entry.Delivery == nil || len(entry.Delivery.Imported()) != 1 || len(entry.Delivery.Overrides()) != 0 {
				t.Fatal("the delivery does not hold the field")
			}
			version := entry.Versions[len(entry.Versions)-1]
			if len(version.Overlays) != 1 {
				t.Fatal("the version does not carry the field")
			}

			// The run driver has no owner for the delivery step a declaring
			// document adds, so only the restored delivery is run to its end.
			if !restored {
				return
			}
			run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
			if !run.drive() {
				t.Fatalf("the execution stopped: %v", run.stuck)
			}
			run.finish()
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
			entry, _ = apps.lookup("tenant/kept")
			if len(entry.Delivery.Imported()) != 0 || len(entry.Delivery.Overrides()) != 1 || len(entry.Delivery.Overrides()[0].Anchors) != 1 {
				t.Fatalf("not anchored: %v %v", entry.Delivery.Imported(), entry.Delivery.Overrides())
			}
		})
	}
}

// With continuous delivery the added services come back as local services
// that the signer of the first deploy grants: that signer needs what they
// use, a Secret included, and the request names exactly what the plan adds.
func TestAdoptAppLayersContinuousDeliveryServices(t *testing.T) {
	const local = "services:\n  extra:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.10}}\n    x-sfc: {node: node-a, secrets: {from: [db-login], env: [{source: db, name: DB_PASSWORD}]}}\nnetworks:\n  lan: {external: true, name: services}\nsecrets:\n  db:\n    x-sfc: {key: DB_PASSWORD}\n"
	setup := func(t *testing.T, secret bool) (*backupCoreFixture, AppAdoptionData) {
		f := managedDNSTaskCoreFixture(t)
		doc := fmt.Sprintf(local, strings.Repeat("b", 64))
		if secret {
			f.protectedSecret("db-login", "DB_PASSWORD")
		} else {
			doc = strings.Replace(doc, ", secrets: {from: [db-login], env: [{source: db, name: DB_PASSWORD}]}", "", 1)
			doc = doc[:strings.Index(doc, "secrets:\n  db:")]
		}
		d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept"),
			LocalDocument: doc,
			Overlays:      []deployment.AppFieldOverlay{{Path: []string{"services", "web", "environment", "A"}, Value: json.RawMessage(`"b"`), Revision: 3, Actor: "admin"}},
			CD:            &AppAdoptedCD{Policy: cdTestPolicy("automatic"), Paused: true}}
		f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
		f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageCD)
		f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
		return f, d
	}

	t.Run("request that does not name the services", func(t *testing.T) {
		f, d := setup(t, true)
		for id, edit := range map[string]func(*AppBegin){
			"none":   func(q *AppBegin) { q.Local = nil },
			"digest": func(q *AppBegin) { q.Local.Digest[0]++ },
			"names":  func(q *AppBegin) { q.Local.Services = []string{"other"} },
		} {
			entry, _ := beginAdopted(t, f, "kept", d.Document, id, state.NotMet, edit)
			if entry.Delivery != nil || entry.Local != nil {
				t.Fatal("accepted", id)
			}
		}
	})

	t.Run("signer without the secret", func(t *testing.T) {
		f, d := setup(t, true)
		v, err := f.p.Vault(f.s)
		if err != nil {
			t.Fatal(err)
		}
		c, err := f.p.Catalog(f.s)
		if err != nil {
			t.Fatal(err)
		}
		tree := v.Trees["tenant"]
		o, _ := tree.Object("db-login")
		if tree, err = tree.ChangeACL(c, "admin", "db-login", o.Revision, secrets.ACL{DenyUsers: []string{"admin"}}, secrets.ACL{}); err != nil {
			t.Fatal(err)
		}
		v.Trees["tenant"] = tree
		f.vaultCheckpoint(v)
		entry, result := beginAdopted(t, f, "kept", d.Document, "denied", state.NotMet, nil)
		if entry.Delivery != nil || entry.Local != nil || !strings.Contains(result.Reason, "may not use what the added services need") {
			t.Fatalf("accepted or wrong reason: %q", result.Reason)
		}
	})

	t.Run("signer with the secret", func(t *testing.T) {
		f, d := setup(t, true)
		entry, _ := beginAdopted(t, f, "kept", d.Document, "up", state.Applied, nil)
		if entry.Delivery == nil || entry.Local == nil || entry.Local.Revision != 1 {
			t.Fatal("no grant for the added services")
		}
		run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
		if !run.drive() {
			t.Fatalf("the execution stopped: %v", run.stuck)
		}
		_, execution := run.execution()
		b := execution.Blueprint()
		if input, err := b.OriginalDocument().EffectiveInput(b.Scope()); err != nil || input.Services["web"].Environment["A"] != "b" || input.Services["extra"].Image == "" {
			t.Fatal("the deploy does not run the kept content", err)
		}
		run.finish()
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
		entry, _ = apps.lookup("tenant/kept")
		version := entry.Versions[len(entry.Versions)-1]
		if entry.Delivery == nil || !entry.Delivery.Paused() || string(version.LocalBody) != d.LocalDocument {
			t.Fatal("the deployed app lost the added services or the delivery")
		}
		if grant := acceptedLocalGrant(entry); grant == nil || grant.Revision != 1 {
			t.Fatal("the grant does not survive")
		}

	})
	// A sync of a protected Secret asks for the owner's approval like any
	// delivery, so this case leaves the Secret out.
	t.Run("a later sync keeps the services", func(t *testing.T) {
		f, d := setup(t, false)
		entry, _ := beginAdopted(t, f, "kept", d.Document, "up", state.Applied, nil)
		run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
		if !run.drive() {
			t.Fatalf("the execution stopped: %v", run.stuck)
		}
		run.finish()
		entry, grant := syncAdopted(t, f, d.Document)
		if grant == nil || !slices.Equal(grant.Services, []string{"extra"}) {
			t.Fatal("the sync lost the grant")
		}
		b, ok := entry.Delivery.TransitionPlan()
		if !ok {
			execution, _ := entry.Inventory.Execution()
			b = execution.Blueprint()
		}
		if input, err := b.OriginalDocument().EffectiveInput(b.Scope()); err != nil || input.Services["extra"].Image == "" {
			t.Fatal("the sync dropped the added service", err)
		}
	})

	// The added services may be edited or cleared before the first sync. What
	// the first deployment runs stays allowed, and the sync takes the newer
	// revision.
	for _, edit := range []string{"put", "clear"} {
		t.Run(edit+" before the first sync", func(t *testing.T) {
			f, d := setup(t, false)
			beginAdopted(t, f, "kept", d.Document, "up", state.Applied, nil)
			lookup := func() appEntry {
				t.Helper()
				apps, err := f.p.Apps(f.s)
				if err != nil {
					t.Fatal(err)
				}
				return apps.entry(appKey("tenant", "kept"))
			}
			entry := lookup()
			q := AppLocalChange{Tenant: "tenant", App: "kept", Registration: appRegistrationDigest(entry.Origin), Revision: 1}
			var want []string
			if edit == "put" {
				body := []byte(strings.Replace(d.LocalDocument, "16m", "32m", 1))
				q.Upload, q.Digest, q.Services, want = "newer", sha256.Sum256(body), []string{"extra"}, []string{"extra"}
				f.apply("newer-begin", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: "kept", Deployment: "kept", ID: "newer", Length: len(body), Digest: q.Digest}, state.Applied)
				f.apply("newer-part", "put-app-part", 1, AppUploadPart{Tenant: "tenant", ID: "newer", Data: body}, state.Applied)
			}
			// An edit waits for the deployment to finish, and the restored
			// delivery takes none while paused.
			run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
			if !run.drive() {
				t.Fatalf("the execution stopped: %v", run.stuck)
			}
			run.finish()
			f.apply("resume-before", "resume-app-cd", lookup().Delivery.Revision(), AppCDChange{Tenant: "tenant", App: "kept"}, state.Applied)
			// Signed after the begin, as a real edit is.
			raw, err := ChangeBytes(edit+"-app-local-services", "admin", lookup().Delivery.Revision(), q)
			if err != nil {
				t.Fatal(err)
			}
			op := UserOperation{Schema: 1, Session: f.session, At: 11, Epoch: f.s.ModuleEpoch(), RequestID: "edit", RootRevision: f.s.Object(AppsKey).Revision}
			if err = json.Unmarshal(raw, &op.Change); err != nil {
				t.Fatal(err)
			}
			op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
			command, err := op.SignedCommand()
			if err != nil {
				t.Fatal(err)
			}
			applyDownCAS(t, f, command, state.Applied)

			// Every step of the accepted deployment stays allowed.
			allowed := func() {
				t.Helper()
				entry = lookup()
				c, err := f.p.Catalog(f.s)
				if err != nil {
					t.Fatal(err)
				}
				execution, ok := entry.Inventory.Execution()
				if !ok {
					t.Fatal("no execution")
				}
				for _, step := range execution.Blueprint().Steps() {
					if err := f.p.authorizeLocalStep(f.s, c, entry, execution, step.Key); err != nil {
						t.Fatal("refused", step.Key, err)
					}
				}
			}
			allowed()

			_, grant := syncAdopted(t, f, d.Document)
			if want == nil && grant != nil || want != nil && (grant == nil || grant.Revision != 2 || !slices.Equal(grant.Services, want)) {
				t.Fatalf("the sync took %+v", grant)
			}
		})
	}
}

// syncAdopted reads doc from the source of the adopted app and syncs it,
// returning the entry and the local grant that sync took.
func syncAdopted(t *testing.T, f *backupCoreFixture, doc string) (appEntry, *AppLocalGrant) {
	t.Helper()
	lookup := func() appEntry {
		t.Helper()
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return apps.entry(appKey("tenant", "kept"))
	}
	cd := AppCDChange{Tenant: "tenant", App: "kept"}
	if lookup().Delivery.Paused() {
		f.apply("resume", "resume-app-cd", lookup().Delivery.Revision(), cd, state.Applied)
	}
	f.apply("replan", "replan-app", lookup().Delivery.Revision(), cd, state.Applied)
	publishDeliverySource(t, f, "kept", "read", []byte(doc))
	view := appCDView(lookup())
	if view == nil || view.Candidate == nil || view.Target == ([32]byte{}) {
		t.Fatal("no candidate")
	}
	cd.Target, cd.Choice = &view.Target, &AppDeliveryChoice{Operation: "later-sync", Candidate: view.Candidate.Candidate, Registration: view.Registration}
	_, command := signedSyncCAS(t, f, "sync", "sync-app", f.s.Object(AppsKey).Revision, view.Revision, cd)
	applyDownCAS(t, f, command, state.Applied)
	entry := lookup()
	if entry.PendingSync != nil {
		return entry, entry.PendingSync.Local
	}
	return entry, acceptedLocalGrant(entry)
}

// retireAdopted closes every Task of a down app the way its node does, then
// finishes the retirement.
func retireAdopted(t *testing.T, f *backupCoreFixture, app string) {
	t.Helper()
	view := func() deployment.Inventory {
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		i, _ := apps.Inventory("tenant", app)
		return i
	}
	retirement, ok := view().Retirement()
	if !ok {
		t.Fatal("no retirement")
	}
	report := func(action, key string, detail *AppRetirementProgress) {
		t.Helper()
		r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: retirement.ID, Action: action, Key: key, Expected: view().Revision(), RootRevision: f.s.Object(AppsKey).Revision, Epoch: f.s.ModuleEpoch(), At: 1 << 40, RequestID: fmt.Sprintf("retire-%d", f.s.Index()), Retire: detail}
		if StageReport(action) {
			r.Stage = f.p.StageDigest(f.s, r.Tenant, r.App, r.Key)
		}
		r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		var result state.Result
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != state.Applied {
			t.Fatal(action, key, result, err)
		}
	}
	// Tasks close before the network references they hold.
	targets := slices.Clone(retirement.Targets)
	slices.SortStableFunc(targets, func(a, b deployment.RetirementTarget) int {
		return cmp.Compare(b.Original.Step.Kind, a.Original.Step.Kind)
	})
	for _, target := range targets {
		key := target.Original.Step.Key
		kind := target.Original.Step.Kind
		apply := func(phase string) {
			t.Helper()
			report("retire-send", key, &AppRetirementProgress{Phase: phase})
			m, ok := view().Removal(key, phase)
			if !ok {
				t.Fatal("no removal command", kind, phase)
			}
			var result state.Result
			var err error
			f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, m.Command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
			if err != nil || result.Code != state.Applied {
				t.Fatal("removal", kind, phase, result, err)
			}
			report("retire-collect", key, &AppRetirementProgress{Phase: phase})
		}
		apply("drain")
		drain, _ := view().Removal(key, "drain")
		report("retire-gone", key, &AppRetirementProgress{Gone: ed25519.Sign(f.node, schema.GoneBytes(f.p.Cluster, key, target.Original.Result.Generation, []byte(drain.Command.Value)))})
		apply("proof")
		apply("delete")
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		allocations, err := apps.NetworkRetirementAllocations("tenant", app, key)
		if err != nil {
			t.Fatal(err)
		}
		if len(allocations) == 0 {
			continue
		}
		report("retire-addresses", key, &AppRetirementProgress{Phase: "fence"})
		if apps, err = f.p.Apps(f.s); err != nil {
			t.Fatal(err)
		}
		var proofs []services.AddressOwnerClose
		for _, allocation := range allocations {
			fence, ok := apps.network.Authority.AddressRetirement(allocation)
			if !ok {
				t.Fatal("no address fence")
			}
			proof := services.AddressOwnerClose{Cluster: f.p.Cluster, Target: fence.ID, Epoch: fence.Epoch, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Boot: [32]byte{1}, At: 1 << 40, Native: target.Original.Native, Fenced: true, Stopped: true}
			proof.Signature = ed25519.Sign(f.node, services.AddressOwnerCloseBytes(proof))
			proofs = append(proofs, proof)
		}
		report("retire-addresses", key, &AppRetirementProgress{Phase: "release", Addresses: proofs})
	}
	report("retire-finish", "", &AppRetirementProgress{})
}
