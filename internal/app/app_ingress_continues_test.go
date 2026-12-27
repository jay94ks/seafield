// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
)

// An ingress admitted before the mark carries on under its own native ID; one
// that starts with the mark, or whose list does not move, names nothing.
func TestContinuedNative(t *testing.T) {
	const key = "ingress/app/tenant/app/web"
	plain := ingress.Spec{Schema: 1, Owner: "o", DynamicBackends: true, BindingRevision: 1, Services: []ingress.Service{{ID: "web"}}}
	marked := plain
	marked.ServiceSet = true
	admitted := ingress.ManagedNativeID(key, 7, plain)
	own := ingress.ManagedNativeID(key, 7, marked)
	if admitted == own {
		t.Fatal("the marked identity equals the unmarked one")
	}
	if got := continuedNative(key, 7, marked, admitted); got != admitted {
		t.Fatalf("an ingress admitted before the mark continues %q, not %q", got, admitted)
	}
	if got := continuedNative(key, 7, marked, own); got != "" {
		t.Fatalf("an ingress that started marked continues %q", got)
	}
	if got := continuedNative(key, 7, plain, admitted); got != "" {
		t.Fatalf("an unmarked ingress continues %q", got)
	}
	// A new generation starts its own identity: nothing is continued.
	if got := continuedNative(key, 8, marked, ingress.ManagedNativeID(key, 8, marked)); got != "" {
		t.Fatalf("a replacement continues %q", got)
	}
}

// A listener whose service list moves is not Ready for its deploy until the
// move is done; any other listener reports Ready as the manager does.
func TestIngressReadyWaitsForAServiceSetMove(t *testing.T) {
	moving := ingress.Observation{Ready: true, Updating: true}
	if ingressReady(ingress.Spec{ServiceSet: true}, moving) {
		t.Fatal("a listener still moving its service list was reported ready")
	}
	if !ingressReady(ingress.Spec{ServiceSet: true}, ingress.Observation{Ready: true}) {
		t.Fatal("a settled service-set listener was held")
	}
	if !ingressReady(ingress.Spec{}, moving) {
		t.Fatal("a listener without the service set mark must keep its old Ready")
	}
	if ingressReady(ingress.Spec{ServiceSet: true}, ingress.Observation{Updating: false}) {
		t.Fatal("a listener that is not ready was reported ready")
	}
}

// A listener that waits for a wave still lists what the deploy removes: that
// service has no container and does not count, every other one does.
func TestWaitingListenerDoesNotWaitForARemovedService(t *testing.T) {
	declares := func(service string) bool { return service == "server" }
	removed := ingress.Observation{Serving: true, Unready: []string{"legacy:8080"}}
	if !waitingListenerReady(ingress.Spec{}, removed, declares) {
		t.Fatal("a removed service keeps the listener unready")
	}
	kept := ingress.Observation{Serving: true, Unready: []string{"legacy:8080", "server:8080"}}
	if waitingListenerReady(ingress.Spec{}, kept, declares) {
		t.Fatal("ready with no healthy backend of a service the plan keeps")
	}
	removed.Serving = false
	if waitingListenerReady(ingress.Spec{}, removed, declares) {
		t.Fatal("a listener that does not serve is ready")
	}
}
