// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// A trial picks a running Task of the service for a ManageServices session,
// and the running node's permit holds only for that exact Task, owner and
// epoch.
func TestLifecycleTrialTargetAndPermit(t *testing.T) {
	f, _, _, consumer, provider := checkerProbePermitFixture(t)
	session := f.session
	session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.ManageServices}}}
	session.Signature = ed25519.Sign(f.node, access.SessionBytes(session))
	target, policy, err := f.p.LifecycleTrialTarget(f.s, session, 10, "tenant", "first", "beta", "", consumer)
	if err != nil || target.Owner != provider || target.Service != "beta" || target.NativeID == "" || !policy.Enabled || policy.Tenant != "tenant" {
		t.Fatal(target, policy, err)
	}
	betaKey := deployment.ResourceKey("task", "tenant", "first", "beta")
	if target.Instance != betaKey {
		t.Fatal("instance", target.Instance)
	}
	if got, _, err := f.p.LifecycleTrialTarget(f.s, session, 10, "tenant", "first", "beta", betaKey, consumer); err != nil || got != target {
		t.Fatal("named instance", got, err)
	}
	if _, _, err := f.p.LifecycleTrialTarget(f.s, session, 10, "tenant", "first", "beta", "task/other", consumer); !errors.Is(err, ErrLifecycleTrialNoTask) {
		t.Fatal("unknown instance", err)
	}
	if _, _, err := f.p.LifecycleTrialTarget(f.s, session, 10, "tenant", "first", "absent", "", consumer); !errors.Is(err, ErrLifecycleTrialNoTask) {
		t.Fatal("absent service", err)
	}
	read := LifecycleTrialRead{Session: session, Tenant: "tenant", Phase: contract.Readiness, Target: target, Epoch: f.s.ModuleEpoch()}
	if _, err := f.p.LifecycleTrialPermit(f.s, provider, read, 10); err != nil {
		t.Fatal("exact owner", err)
	}
	if _, err := f.p.LifecycleTrialPermit(f.s, consumer, read, 10); err == nil {
		t.Fatal("another member ran the trial")
	}
	for _, mutate := range []func(*LifecycleTrialRead){
		func(r *LifecycleTrialRead) { r.Tenant = "other" },
		func(r *LifecycleTrialRead) { r.Target.Generation++ },
		func(r *LifecycleTrialRead) { r.Target.NativeID = "foreign" },
		func(r *LifecycleTrialRead) { r.Epoch++ },
		func(r *LifecycleTrialRead) { r.Phase = "later" },
	} {
		bad := read
		mutate(&bad)
		if _, err := f.p.LifecycleTrialPermit(f.s, provider, bad, 10); err == nil {
			t.Fatal("altered trial admitted", bad)
		}
	}
	deploy := session
	deploy.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Deploy, access.CallService}}}
	deploy.Signature = ed25519.Sign(f.node, access.SessionBytes(deploy))
	if _, _, err := f.p.LifecycleTrialTarget(f.s, deploy, 10, "tenant", "first", "beta", "", consumer); !errors.Is(err, access.ErrDenied) {
		t.Fatal("Deploy widened to ManageServices", err)
	}
	read.Session = deploy
	if _, err := f.p.LifecycleTrialPermit(f.s, provider, read, 10); err == nil {
		t.Fatal("a session without ManageServices kept its permit")
	}
	if _, _, err := f.p.LifecycleTrialTarget(f.s, session, 10, "other", "first", "beta", "", consumer); err == nil {
		t.Fatal("cross tenant trial")
	}
}
