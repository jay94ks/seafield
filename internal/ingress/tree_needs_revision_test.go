// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A new revision of the same spec while a service is held keeps it held, and
// once it leaves the listener is ready.
func TestHeldServiceStaysOverANewRevision(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bReady := moveServers(t)
	f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
	if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
		t.Fatal(err)
	}
	f.ready()
	bReady.Store(true)
	f.join(2, true)
	f.waitUp("b")
	f.setTree(f.autoSlot("a"))
	f.join(3, false)
	if got := f.services(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal("a left while the tree names it", got)
	}
	f.join(4, false)
	if got := f.services(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal("a new revision dropped the held service", got)
	}
	f.setTree(f.autoSlot("b"))
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		f.join(5, false)
		o, err := f.m.Observe("app")
		if err != nil {
			t.Fatal(err)
		}
		if slices.Equal(f.services(), []string{"b"}) && o.Ready && !o.Updating {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("not ready after a left", f.services(), o.Ready, o.Updating)
		}
	}
}
