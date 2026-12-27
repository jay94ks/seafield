// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func (f *moveFixture) services() []string {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	return serviceIDs(recordOf(f.m.instances["app"]).Spec)
}

// autoSlot is slot's tree for path as the app's own record.
func (f *moveFixture) autoSlot(service string) tree.Tree {
	tr := treeApply(f.t, tree.Tree{}, treeOp(f.t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", service))
	for id, s := range tr.Slots {
		s.Auto = &tree.Auto{By: "app/app"}
		tr.Slots[id] = s
	}
	return tr
}

// A service the list drops stays while the applied tree still sends requests
// to it, or to a service that cannot answer yet, and leaves once the tree
// needs it no more.
func TestDroppedServiceStaysWhileTheTreeNeedsIt(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(map[bool]string{false: "tree still names it", true: "new target not up"}[moved], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, b, bReady := moveServers(t)
			f := newMoveFixture(t, ctx, filepath.Join(t.TempDir(), "ingress.db"), a, b, bReady)
			if err := f.m.Reconcile(ctx, "app", 1, 1, &f.spec); err != nil {
				t.Fatal(err)
			}
			f.ready()
			bReady.Store(!moved)
			f.join(2, true)
			f.setTree(f.autoSlot("a"))
			target := "a"
			if moved {
				target = "b"
				if code, body := f.get("/p"); code != 200 || body != "A" {
					t.Fatal("the path did not answer from A first", code, body)
				}
				f.setTree(f.autoSlot("b"))
			} else {
				f.waitUp("b")
			}
			f.join(3, false)
			if got := f.services(); !slices.Equal(got, []string{"a", "b"}) {
				t.Fatal("a left while the tree needs it", got)
			}
			if code, body := f.get("/p"); code != 200 || body != "A" {
				t.Fatal("the path stopped answering from A", code, body)
			}
			if o, _ := f.m.Observe("app"); !o.Updating {
				t.Fatal("a held service reports no move")
			}
			if target == "a" {
				f.setTree(f.autoSlot("b"))
			} else {
				bReady.Store(true)
			}
			for wait := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				f.join(3, false)
				if slices.Equal(f.services(), []string{"b"}) {
					break
				}
				if time.Now().After(wait) {
					t.Fatal("a never left", f.services())
				}
			}
			f.waitB("/p")
		})
	}
}

// A record a person wrote holds nothing, and an Auto record holds for the
// limit only.
func TestTreeHoldHasALimit(t *testing.T) {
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
	f.m.mu.Lock()
	i := f.m.instances["app"]
	f.m.mu.Unlock()
	i.mu.Lock()
	i.treeSince["a"] = time.Now().Add(-treeHoldLimit)
	i.mu.Unlock()
	f.join(3, false)
	if got := f.services(); !slices.Equal(got, []string{"b"}) {
		t.Fatal("a stayed past the limit", got)
	}

	f.join(4, true)
	f.setTree(treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}), f.slot("/p", "a")))
	f.join(5, false)
	if got := f.services(); !slices.Equal(got, []string{"b"}) {
		t.Fatal("a record a person wrote held a", got)
	}
}

func (f *moveFixture) waitUp(service string) {
	f.t.Helper()
	f.m.mu.Lock()
	i := f.m.instances["app"]
	f.m.mu.Unlock()
	for wait := time.Now().Add(3 * time.Second); !i.serviceUp(service, uint64(time.Now().UnixMilli())); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(wait) {
			f.t.Fatal(service, "never became healthy")
		}
	}
}
