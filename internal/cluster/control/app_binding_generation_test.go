// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A retiring owner finds the Task's binding by key and generation: the
// source may sit at another revision after a runtime update.
func TestGenerationBindingIgnoresRevision(t *testing.T) {
	f := deliveryControlFixture(t)
	const app = "source-app"
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	task := deployment.ResourceKey("task", "tenant", app, "web")
	managedDNSTaskCoreSubmit(t, f, app, task, true, state.Applied)
	managedDNSTaskCoreProgress(t, f, app, "bind-inputs", task, nil)
	a, err := f.p.Apps(f.s)
	if err != nil || len(a.bindings.Live()) != 1 {
		t.Fatal("original live binding", err)
	}
	b := a.bindings.Live()[0]
	source, _ := a.BindingSource(b.Digest())
	ref, got, ok := a.GenerationBinding(task, source.Task.Generation)
	if !ok || ref != source.Task || got.Digest() != b.Digest() {
		t.Fatal("binding not found by generation", ok)
	}
	// The lookup does not depend on the revision the caller holds.
	if _, _, ok := a.GenerationBinding(task, source.Task.Generation+1); ok {
		t.Fatal("binding found for another generation")
	}
	if _, _, ok := a.GenerationBinding(deployment.ResourceKey("task", "tenant", app, "other"), source.Task.Generation); ok {
		t.Fatal("binding found for another task")
	}
}

// A carried release is a verdict change: a command without
// app-carried-release-v1 is Invalid, and the report names the feature.
func TestCarriedReleaseNeedsItsFeature(t *testing.T) {
	f := deliveryControlFixture(t)
	const app = "source-app"
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	task := deployment.ResourceKey("task", "tenant", app, "web")
	managedDNSTaskCoreSubmit(t, f, app, task, true, state.Applied)
	managedDNSTaskCoreProgress(t, f, app, "bind-inputs", task, nil)
	a, _ := f.p.Apps(f.s)
	b := a.bindings.Live()[0]
	i, _ := a.Inventory("tenant", app)
	e, _ := a.Execution("tenant", app)
	r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: e.ActiveOperation(), Key: task, Action: "release-inputs", Release: &AppBindingRelease{Digest: b.Digest(), Carried: true}, Expected: i.Revision(), At: 10, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: "carried"}
	r.Stage = f.p.StageDigest(f.s, r.Tenant, r.App, r.Key)
	r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	if !cmd.Uses(buildinfo.From(buildinfo.AppCarriedReleaseV1)) {
		t.Fatal("a carried release must name app-carried-release-v1")
	}
	// Without the feature the same report is Invalid.
	cmd.Features = buildinfo.Features{}
	_, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != state.Invalid {
		t.Fatal("a carried release without its feature must be Invalid, got", result.Code, err)
	}
	// An ordinary release names no feature.
	r.Release.Carried = false
	plain, err := r.Command()
	if err != nil || !plain.Features.Empty() {
		t.Fatalf("an ordinary release names features=%s err=%v", plain.Features, err)
	}
}
