// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// BoundNeeds reads the needs of the live binding of an app's Task, once, and
// knows nothing of another app's or a Task without a binding.
func TestBoundNeedsReadsTheLiveBindingOfTheTask(t *testing.T) {
	f := deliveryControlFixture(t)
	const app = "source-app"
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	task := deployment.ResourceKey("task", "tenant", app, "web")
	managedDNSTaskCoreSubmit(t, f, app, task, true, state.Applied)
	managedDNSTaskCoreProgress(t, f, app, "bind-inputs", task, nil)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	b := a.bindings.Live()[0]
	read := a.BoundNeeds("tenant", app)
	got, ok := read(task)
	if !ok || !deployment.SameRenewedNeeds(got, b.Needs()) {
		t.Fatal("the bound needs of the Task were not read", ok)
	}
	if _, ok := read(deployment.ResourceKey("task", "tenant", app, "other")); ok {
		t.Fatal("a Task without a binding has needs")
	}
	if _, ok := a.BoundNeeds("tenant", "other-app")(task); ok {
		t.Fatal("another app's reader saw this app's binding")
	}
}
