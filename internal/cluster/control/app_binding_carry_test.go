// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A same-generation Task update keeps its binding only for the exact same
// needs and inputs; anything else reserves a binding of its own.
func TestSameGenerationTaskUpdateCarriesItsBinding(t *testing.T) {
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
	original, _ := a.BindingSource(b.Digest())
	next := original
	next.Task.Revision++
	if at := carriedBinding(a, next, b.Needs(), false); at < 0 || a.sources[at].Digest != b.Digest() {
		t.Fatal("same-generation update lost its binding")
	}
	for label, change := range map[string]func(*AppBindingSource, *deployment.Needs){
		"same position":  func(s *AppBindingSource, _ *deployment.Needs) { s.Task.Revision = original.Task.Revision },
		"new generation": func(s *AppBindingSource, _ *deployment.Needs) { s.Task.Generation++ },
		"other inputs":   func(s *AppBindingSource, _ *deployment.Needs) { s.Inputs.Revision++ },
		"other needs":    func(_ *AppBindingSource, n *deployment.Needs) { n.Consumer += "-other" },
	} {
		source, needs := next, b.Needs()
		change(&source, &needs)
		if carriedBinding(a, source, needs, false) >= 0 {
			t.Fatal("binding carried across a real change:", label)
		}
	}
	// With buildinfo.AppInputsCarryV1 the inputs stage may have moved in
	// place to a newer revision; an older one, another stage or other needs
	// still never carry.
	moved := next
	moved.Inputs.Revision++
	if at := carriedBinding(a, moved, b.Needs(), true); at < 0 || a.sources[at].Digest != b.Digest() {
		t.Fatal("inputs updated in place lost the binding under the feature")
	}
	older, other := next, next
	older.Inputs.Revision = original.Inputs.Revision - 1
	other.Inputs.Key += "-other"
	other.Inputs.Revision = original.Inputs.Revision + 1
	needs := b.Needs()
	needs.Consumer += "-other"
	if carriedBinding(a, older, b.Needs(), true) >= 0 && original.Inputs.Revision > 0 || carriedBinding(a, other, b.Needs(), true) >= 0 || carriedBinding(a, moved, needs, true) >= 0 {
		t.Fatal("binding carried across an older or other inputs, or other needs")
	}
}

// settle-socket carries only the node's socket UseGone proofs, and is
// refused for a binding with no renewal to settle.
func TestSettleSocketReportShapeAndNothingToSettle(t *testing.T) {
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
	report := func(release *AppBindingRelease, observation *deployment.Observation) (state.Command, error) {
		r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: e.ActiveOperation(), Key: task, Action: "settle-socket", Release: release, Observation: observation, Expected: i.Revision(), At: 10, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: "settle"}
		r.Stage = f.p.StageDigest(f.s, r.Tenant, r.App, r.Key)
		r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.p.appProgress(f.s, cmd)
		return cmd, err
	}
	proof := deployment.Closure{Secrets: []secrets.UseGone{{Consumer: "x"}}}
	for label, bad := range map[string]*AppBindingRelease{
		"no release":    nil,
		"no proofs":     {Digest: b.Digest()},
		"volume proofs": {Digest: b.Digest(), Proof: deployment.Closure{Secrets: proof.Secrets, Volumes: []volumes.Gone{{}}}},
	} {
		if _, err := report(bad, nil); err == nil {
			t.Fatal("settle-socket accepted:", label)
		}
	}
	if _, err := report(&AppBindingRelease{Digest: b.Digest(), Proof: proof}, &deployment.Observation{Key: task}); err == nil {
		t.Fatal("settle-socket accepted an observation")
	}
	cmd, err := report(&AppBindingRelease{Digest: b.Digest(), Proof: proof}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err == nil && result.Code == state.Applied {
		t.Fatal("settle-socket applied to a binding with nothing retiring")
	}
}
