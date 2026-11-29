// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// This extends the existing accepted-app/FSM fixture. Source staging and the
// never-dispatched closure are signed model inputs, not compiler/native proof.
// The product Binding, Catalog, reports and public read path are reused.
func TestPublicLifecycleUsesJoinOriginalAppParent(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	policy := checkerPolicy()
	f.apply("public-checker-policy", "set-lifecycle-policy", 0, policy, state.Applied)
	source := []byte("export default async function check() { return { status: \"pass\" }; }\n")
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	fact := checker.SourceFact{Schema: 1, Cluster: f.p.Cluster, Owner: owner, Tenant: "tenant", SDK: 1, Digest: sha256.Sum256(source), Length: uint64(len(source))}
	fact.Signature = ed25519.Sign(f.node, checker.SourceFactBytes(fact))
	f.apply("public-checker-source", "put-lifecycle-script", 0, LifecycleScriptPut{Tenant: "tenant", Name: "ready", Source: fact}, state.Applied)
	ref := checker.NamedReference{Name: "ready", Revision: 1}
	task := managedDNSTaskCoreBegin(t, f, "checker-app", "10.80.1.41", "checker-app", func(input *deployment.Compose, _ *deployment.PlanningContext) {
		input.Sfc.Lifecycle = &deployment.LifecycleDeclaration{Scripts: map[string]checker.Script{"ready": {Ref: &ref}}}
		service := input.Services["web"]
		service.Sfc.Lifecycle = &deployment.ServiceLifecycle{Checks: []deployment.LifecycleCheck{{ID: "ready", Phase: contract.Readiness, Interval: "1s", Timeout: "3s", LifecycleTemplate: deployment.LifecycleTemplate{Script: "ready"}}}}
		input.Services["web"] = service
	})
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	execution, _ := apps.Execution("tenant", "checker-app")
	for _, step := range execution.Steps() {
		managedDNSTaskCoreSubmit(t, f, "checker-app", step.Key, step.Kind != "task", state.Applied)
		if step.Kind == "task" {
			managedDNSTaskCoreProgress(t, f, "checker-app", "collect", step.Key, nil)
		}
	}
	managedDNSTaskCoreProgress(t, f, "checker-app", "bind-inputs", task, nil)
	apps, err = f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	object := f.s.Object(task)
	binding, ok := apps.Binding(deployment.ObjectRef{Key: task, Generation: object.Generation, Revision: object.Revision})
	parent, bound := CheckerBindingUse(binding)
	book, err := f.p.Lifecycles(f.s)
	if !ok || !bound || err != nil {
		t.Fatal("missing original accepted checker Binding", ok, bound, err)
	}
	accepted, ok := book.Use("tenant", parent.ID)
	if !ok || accepted.Digest() != parent.Digest() || parent.Parent != binding.Digest() {
		t.Fatal("catalog pin is not the actual accepted app parent")
	}
	readUses := func() {
		t.Helper()
		before, _ := state.Encode(f.s)
		page, err := f.p.PublicRead(f.s, f.session, 10, "lifecycle-uses", "tenant", PublicReadQuery{Name: ref.Name}, "")
		if err != nil || page.Total != 1 || len(page.Rows) != 1 || page.Next != "" {
			t.Fatal("public original script users", page, err)
		}
		current, err := f.p.Lifecycles(f.s)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Rows {
			use := row.Lifecycle
			if use == nil || use.Revision != ref.Revision || use.App != "checker-app" || use.Service != "web" || use.Node != "node-a" || use.Standalone != "" {
				t.Fatal("public use lost actual original app/Task join", row)
			}
			original, ok := current.Use("tenant", use.ID)
			if !ok || original.Kind != use.Kind || original.Node != use.Node || !original.Selection().Equal(parent.Selection()) {
				t.Fatal("public row is not the deletion fence's exact Catalog.Uses entry", row)
			}
			if use.Kind != "app-binding" || use.ID != parent.ID {
				t.Fatal("public row replaced original parent ID", row)
			}
		}
		after, _ := state.Encode(f.s)
		if !bytes.Equal(before, after) {
			t.Fatal("public use read mutated original Catalog/operation")
		}
	}
	readUses()
	book, _ = f.p.Lifecycles(f.s)
	selection := LifecycleScriptSelection{Tenant: "tenant", Name: ref.Name, Revision: ref.Revision}
	f.apply("public-ready-retire", "retire-lifecycle-script", 1, selection, state.Applied)
	f.apply("public-ready-delete-live", "delete-lifecycle-script", 2, selection, state.ConditionFailed)
	readUses()
	f.apply("public-ready-delete-parent-live", "delete-lifecycle-script", 2, selection, state.ConditionFailed)
	readOnly := f.session
	readOnly.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	readOnly.Signature = ed25519.Sign(f.node, access.SessionBytes(readOnly))
	if _, err = f.p.PublicRead(f.s, readOnly, 10, "lifecycle-uses", "tenant", PublicReadQuery{Name: ref.Name}, ""); !errors.Is(err, access.ErrDenied) {
		t.Fatal("read-only session received script-use management metadata", err)
	}
}
