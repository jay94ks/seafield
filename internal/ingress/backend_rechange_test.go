// SPDX-License-Identifier: Apache-2.0

package ingress

import "testing"

// A backend listed again under a changed source at the same address is
// checked again: the earlier verdict belongs to the entry it replaced.
func TestBackendWithAChangedSourceIsCheckedAgain(t *testing.T) {
	f := grantGateway(t)
	f.reconcile(101, false, func(b *BackendSpec) { b.Weight++ })
	f.eventually(200, "changed weight")
}
