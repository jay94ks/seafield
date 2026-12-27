// SPDX-License-Identifier: Apache-2.0

package ingress

import "testing"

// Action names the order that minted the generation, so a backend that only
// gains it is the same backend and keeps serving.
func TestBackendGainingItsActionKeepsServing(t *testing.T) {
	f := grantGateway(t)
	f.reconcile(101, false, func(b *BackendSpec) { b.Action = &ActionRef{1} })
	if status := f.get(); status != 200 {
		t.Fatalf("after the action was named: %d", status)
	}
	if o, _ := f.m.Observe(f.key); !o.Ready {
		t.Fatal("not ready", o)
	}
}

// A backend listed again under a changed source at the same address is
// checked again: the earlier verdict belongs to the entry it replaced.
func TestBackendWithAChangedSourceIsCheckedAgain(t *testing.T) {
	f := grantGateway(t)
	f.reconcile(101, false, func(b *BackendSpec) { b.Weight++ })
	f.eventually(200, "changed weight")
}
