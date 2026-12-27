// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestAdoptDomainRecordMoveAfterAutoSync(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	cluster := tree.Owner{Kind: tree.OwnerCluster}
	first := domainAdoption(t, "example.com", cluster, 7)
	f.apply("ad-1", AdoptDomainAction, 0, first, state.Applied)
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	// The last change is an Auto sync, as after any app deploy with a route.
	book.Last = &IngressTreeLast{Auto: &IngressTreeAuto{Tenant: "tenant", App: "shop", AppRevision: 1}, From: book.Last.From, To: book.Last.To}
	var res state.Result
	f.s, res, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "auto", Key: IngressTreeKey, Expected: f.s.Object(IngressTreeKey).Revision, Value: "fixture"}, func(_, _ state.State, _ state.Command) error { return nil }, func(s state.State, c state.Command) (map[string][]byte, state.Code) {
		return f.p.writeIngressTree(s, book)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	if _, err = f.p.IngressTree(f.s); err != nil {
		t.Fatal("setup", err)
	}
	moved := domainAdoption(t, "example.com", cluster, 9)
	moved.Replaces = first.Digest
	moved.Digest = exportbundle.AdoptionDigest(moved)
	before, _ := f.p.IngressTree(f.s)
	f.apply("ad-2", AdoptDomainAction, 0, moved, state.Applied)
	after, err := f.p.IngressTree(f.s)
	if err != nil || after.Revision != before.Revision+1 || after.Last == nil || after.Last.Auto != nil || after.Last.Origin.Change.Action != AdoptDomainAction {
		t.Fatalf("after the record move: rev %d (was %d) last %+v err %v", after.Revision, before.Revision, after.Last, err)
	}
	if _, err = f.p.IngressTree(f.s); err != nil {
		t.Fatal("the ingress tree is unreadable after the record move: ", err)
	}
}
