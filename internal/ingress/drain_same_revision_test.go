// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A draining dynamic instance keeps the backends it had and takes only the
// source's lifecycle and binding revision. Reading the same committed
// revision again, with the binding's current backends, is not a changed
// source: refusing it left the drain unfinished forever (hsim-compute,
// 2026-12-13).
func TestDrainingDynamicSameRevisionIsNotAChangedSource(t *testing.T) {
	ctx := context.Background()
	deps := &backendTestDependencies{held: map[string]BackendSpec{}}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	kept := backendUpdateSpec()
	kept.Lifecycle.Drain, kept.Lifecycle.Nonce = true, [16]byte{1}
	r, err := newRecord(8, 7, kept)
	if err != nil {
		t.Fatal(err)
	}
	i := newInstance(m, "listener", r)
	m.instances[i.key] = i
	if err := i.save(r); err != nil {
		t.Fatal(err)
	}
	again := backendUpdateSpec()
	again.Lifecycle.Drain, again.Lifecycle.Nonce = true, [16]byte{1}
	again.BindingRevision = 20
	again.Services[0].Backends = again.Services[0].Backends[:1]
	err = m.Reconcile(ctx, "listener", 8, 7, &again)
	if err != nil && strings.Contains(err.Error(), "changed its source") {
		t.Fatal(err)
	}
	// A serving (not draining) instance still refuses a changed source at
	// the same revision when it is not a dynamic backend update.
	if reason := sourceRefusal("k", instanceRecord{Revision: 8, Generation: 7, Spec: backendUpdateSpec()}, 8, 7, again, false, false); reason == "" {
		t.Fatal("a changed source was accepted")
	}
}
