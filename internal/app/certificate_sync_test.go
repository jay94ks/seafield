// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/storage"
)

// fakeCertPeer is another node: its own store, answering as the real server
// does.
type fakeCertPeer struct {
	id    string
	store certstore.LiveStore
	book  certstore.RecordBook
	trust func([32]byte) bool
	h     *certHolder
	down  bool
	pulls int
}

func (p *fakeCertPeer) ID() string { return p.id }

func (p *fakeCertPeer) Pull(_ context.Context, have []certHave) (certBodyReply, error) {
	p.pulls++
	if p.down {
		return certBodyReply{}, errors.New("unreachable")
	}
	return answerPull(p.store, p.book, certBodyRequest{Schema: 1, Cluster: p.store.Cluster, Have: have}), nil
}

func (p *fakeCertPeer) Push(_ context.Context, b certstore.CertBody) (bool, error) {
	if p.down {
		return false, errors.New("unreachable")
	}
	rec, ok := p.book.Record(b.ID)
	if !ok {
		return false, errors.New("no such record")
	}
	return p.h.Put(p.store, rec, b, p.trust)
}

func (p *fakeCertPeer) Prepared(context.Context, certstore.Certificate) (bool, error) {
	return false, errors.New("not a voter")
}

func (f *holderFixture) peer(id string) *fakeCertPeer {
	f.t.Helper()
	db, err := storage.Open(filepath.Join(f.t.TempDir(), id+".db"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { db.Close() })
	return &fakeCertPeer{id: id, store: certstore.LiveStore{DB: db, Cluster: f.store.Cluster}, book: f.book, trust: f.trust, h: &certHolder{}}
}

// A node that lacks a body pulls it from the next peer when the first is
// down, says so once, and settles on asking one peer afterwards.
func TestCertPullFindsAHolderAndSettles(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	down, holder := f.peer("a-down"), f.peer("b-holder")
	down.down = true
	down.book, holder.book = f.book, f.book
	if _, err := holder.h.Put(holder.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	peers := []certPeer{down, holder}
	for i := 0; i < 3; i++ {
		kept, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, peers)
		if err != nil || (i == 0) != (kept == 1) {
			t.Fatal(i, kept, err)
		}
	}
	if f.store.Version(7) != 1 {
		t.Fatal("the body did not arrive")
	}
	log.Once("cannot pull certificate bodies from a-down")
	// Once the node holds every body it asks one peer, not all of them.
	down.down, down.pulls, holder.pulls = false, 0, 0
	if _, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, peers); err != nil {
		t.Fatal(err)
	}
	if down.pulls+holder.pulls != 1 {
		t.Fatalf("a settled node asked %d peers", down.pulls+holder.pulls)
	}
	log.Once("pulling certificate bodies from a-down works again")
}

// A renewal is a newer version of a body the node already holds.
func TestCertPullBringsARenewal(t *testing.T) {
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	holder := f.peer("holder")
	one := f.body(r, 1)
	for _, h := range []*certHolder{f.h, holder.h} {
		st := f.store
		if h == holder.h {
			st = holder.store
		}
		if _, err := h.Put(st, r, one, f.trust); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := holder.h.Put(holder.store, r, f.body(r, 2), f.trust); err != nil {
		t.Fatal(err)
	}
	kept, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, []certPeer{holder})
	if err != nil || kept != 1 || f.store.Version(7) != 2 {
		t.Fatal(kept, err, f.store.Version(7))
	}
}

// What a peer hands over is checked here: a body of a record that does not
// exist or is disabled, or signed by a key the view does not trust, is not
// kept, and the refusal is logged with its reason.
func TestCertPullKeepsOnlyWhatTheRecordsAndTheViewAccept(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	other := f.record(8, "other.example")
	holder := f.peer("holder")
	holder.book = f.book
	if _, err := holder.h.Put(holder.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.h.Put(holder.store, other, f.body(other, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	// This node's view trusts nobody who signed these.
	distrust := func([32]byte) bool { return false }
	kept, err := f.h.Pull(context.Background(), f.store, f.book, distrust, []certPeer{holder})
	if err != nil || kept != 0 {
		t.Fatal(kept, err)
	}
	log.Once("certificate 0000000000000007 version 1 refused: signer")
	// A record the node has disabled is not asked for and its body not kept.
	disabled, _ := f.book.Disable(8, "admin", 5)
	f.book = disabled
	if kept, err = f.h.Pull(context.Background(), f.store, f.book, f.trust, []certPeer{holder}); err != nil || kept != 1 || f.store.Version(8) != 0 {
		t.Fatal("kept", kept, err, f.store.Version(8))
	}
}

// A reply is cut at its size bound and the node asks again until it has them
// all.
func TestCertPullContinuesPastTheReplyBound(t *testing.T) {
	f := newHolderFixture(t)
	holder := f.peer("holder")
	var recs []certstore.CertRecord
	for i := 1; i <= 40; i++ {
		recs = append(recs, f.record(certstore.CertID(i), fmt.Sprintf("h%d.example", i)))
	}
	holder.book = f.book
	for _, r := range recs {
		if _, err := holder.h.Put(holder.store, r, f.body(r, 1), f.trust); err != nil {
			t.Fatal(err)
		}
	}
	first := answerPull(holder.store, f.book, certBodyRequest{Schema: 1})
	if !first.More || len(first.Bodies) == 0 || len(first.Bodies) >= 40 {
		t.Fatalf("a reply of %d bodies was not cut (more=%v)", len(first.Bodies), first.More)
	}
	kept, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, []certPeer{holder})
	if err != nil || kept != 40 {
		t.Fatal(kept, err)
	}
}

// Nobody has the body: the node says which certificate has no reachable
// holder once, and clears it when one appears. No peer answering at all is an
// error the module retries.
func TestCertPullSaysWhenNobodyHasABody(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	empty, holder := f.peer("empty"), f.peer("holder")
	empty.book, holder.book = f.book, f.book
	for i := 0; i < 3; i++ {
		if _, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, []certPeer{empty}); err != nil {
			t.Fatal(err)
		}
	}
	log.Once("no reachable node has the body of certificate 0000000000000007")
	if _, err := holder.h.Put(holder.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, []certPeer{empty, holder}); err != nil {
		t.Fatal(err)
	}
	log.Once("every certificate has a body again")
	empty.down = true
	f.record(9, "later.example")
	if _, err := f.h.Pull(context.Background(), f.store, f.book, f.trust, []certPeer{empty}); !errors.Is(err, errCertNoPeer) {
		t.Fatal("no answer was not an error", err)
	}
}

// The maker of a body offers it to the voters; one that is down is noted once
// and the others still keep it.
func TestCertOfferReachesThePeersThatAnswer(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	a, b := f.peer("a-down"), f.peer("b-up")
	a.book, b.book = f.book, f.book
	a.down = true
	body := f.body(r, 1)
	for i := 0; i < 2; i++ {
		if n := f.h.Offer(context.Background(), body, []certPeer{a, b}); (i == 0) != (n == 1) {
			t.Fatal(i, n)
		}
	}
	if b.store.Version(7) != 1 || a.store.Version(7) != 0 {
		t.Fatal("pushed bodies")
	}
	log.Once("cannot push certificate 0000000000000007 to a-down")
}
