// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/images"
)

// A registry source added after a deploy (a tenant trust change) changes the
// inputs goal and the binding needs of every service whose image it covers,
// with the image unchanged. The plan must replace the inputs and the task
// (a new generation binds the new needs), never keep or update in place.
func TestRegistrySourceChangeReplacesInputsAndTask(t *testing.T) {
	f := makeFixture(t)
	withSource := false
	login := addRegistryInputFixture(t, f)
	ctxFor := func() PlanningContext {
		ctx := contextFor(t, f)
		if withSource {
			source := images.Source{Tenant: "tenant", ID: "docker", Authority: "docker.io", Repository: "**", Enabled: true, Auth: "password", Credential: &images.SourceCredential{Realm: login.Realm, ID: login.Object, UsernameKey: "username", PasswordKey: "password"}}
			ctx.ExternalRegistries = []images.SourceDefinition{{Spec: images.OwnSource(source)}}
		}
		return ctx
	}
	ctx := ctxFor()
	b, err := Compile(smallCompose(t), f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewExecution(b, f.c, ctx, "operation", "submitter", 1)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := state.New("submitter")
	if err != nil {
		t.Fatal(err)
	}
	x := inventoryFor(t, &executionFixture{f, b, e, shared, 100}, ctx)
	x.all()
	withSource = true
	ctx = ctxFor()
	ctx.Current = x.shared.Objects("")
	next, err := Compile(smallCompose(t), f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := x.a.Changes(next, false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range changes {
		got[c.Key] = c.Action
	}
	for _, kind := range []string{"inputs", "task"} {
		for _, id := range []string{"db", "web"} {
			if k := ResourceKey(kind, "tenant", "php-mysql", id); got[k] != "Replace" {
				t.Fatalf("%s after a registry source was added: %s", k, got[k])
			}
		}
	}
}

// A Task kept by the plan whose live binding holds other needs than the
// plan's (the trust change reached the binding but not the goal) is planned
// as Replace with the reason, only for the Task and what depends on it; equal
// needs and no reader of the book stay Keep.
func TestKeptTaskWithOtherBindingNeedsIsReplaced(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	b, err := Compile(smallCompose(t), f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewExecution(b, f.c, ctx, "operation", "submitter", 1)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := state.New("submitter")
	if err != nil {
		t.Fatal(err)
	}
	x := inventoryFor(t, &executionFixture{f, b, e, shared, 100}, ctx)
	x.all()
	ctx.Current = x.shared.Objects("")
	next, err := Compile(smallCompose(t), f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	key := func(kind, id string) string { return ResourceKey(kind, "tenant", "php-mysql", id) }
	held := func(task string, mutate func(*Needs)) func(string) (Needs, bool) {
		return func(k string) (Needs, bool) {
			service, _ := ResourceIDFromKey("task", "tenant", "php-mysql", k)
			n, err := next.inputMetadata(service, [32]byte{1})
			if err != nil {
				t.Fatal(err)
			}
			n.Consumer, n.Generation = "consumer/"+k, 7
			if k == task {
				mutate(&n)
			}
			return n, true
		}
	}
	actions := func(a Inventory) map[string]Change {
		changes, err := a.Changes(next, false)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]Change{}
		for _, c := range changes {
			out[c.Key] = c
		}
		return out
	}
	for k, c := range actions(x.a) {
		if c.Action != "Keep" {
			t.Fatalf("no reader of the book: %s is %s", k, c.Action)
		}
	}
	for k, c := range actions(x.a.WithBoundNeeds(held("", func(*Needs) {}))) {
		if c.Action != "Keep" {
			t.Fatalf("equal needs: %s is %s", k, c.Action)
		}
	}
	other := held(key("task", "db"), func(n *Needs) {
		n.RegistrySources = append(n.RegistrySources, Source{Realm: "tenant", Object: "registry-login"})
	})
	got := actions(x.a.WithBoundNeeds(other))
	if c := got[key("task", "db")]; c.Action != "Replace" || c.Reason == "" {
		t.Fatalf("db with other binding needs: %+v", c)
	}
	if got[key("task", "web")].Action != "Replace" {
		t.Fatal("web depends on db and follows its replacement")
	}
	// A CD sync reads them too.
	planning := PlanningContext{Features: map[string]bool{}}
	DeliveryVerdicts(&planning, other)
	cd := Delivery{deliveryRecord{Inventory: x.a.d}}.planningInventory(planning)
	if c := actions(cd)[key("task", "db")]; c.Action != "Replace" {
		t.Fatalf("a CD sync keeps db with other binding needs: %+v", c)
	}
}
