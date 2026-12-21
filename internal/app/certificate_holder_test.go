// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/storage"
)

type holderFixture struct {
	t      *testing.T
	store  certstore.LiveStore
	h      *certHolder
	book   certstore.RecordBook
	signer ed25519.PrivateKey
	trust  func([32]byte) bool
	now    int64
}

func newHolderFixture(t *testing.T) *holderFixture {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "node.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cluster := [32]byte{1}
	f := &holderFixture{t: t, store: certstore.LiveStore{DB: db, Cluster: cluster}, h: &certHolder{}, book: certstore.NewRecordBook(cluster), signer: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{3}, 32)), now: time.Now().Unix()}
	f.trust = func(k [32]byte) bool { return k == [32]byte(f.signer.Public().(ed25519.PublicKey)) }
	return f
}

// record adds a record to the book (its creation order is the order added).
func (f *holderFixture) record(id certstore.CertID, names ...string) certstore.CertRecord {
	f.t.Helper()
	r := certstore.CertRecord{ID: id, Names: names, Source: certstore.SourceUpload, Creator: "admin", Request: "req"}
	b, err := f.book.Put(r)
	if err != nil {
		f.t.Fatal(err)
	}
	f.book = b
	got, _ := f.book.Record(id)
	return got
}

func (f *holderFixture) body(r certstore.CertRecord, version uint64) certstore.CertBody {
	f.t.Helper()
	m, _ := rq7Certificate(f.t, r.Names...)
	defer m.Clear()
	c, err := certstore.Seal(f.store.Cluster, "admin", "req", f.now, m, bytes.Repeat([]byte{9}, 32), f.signer)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := certstore.SignBody(r.ID, version, c, f.signer)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// bodyBy is body signed by another node's key.
func (f *holderFixture) bodyBy(r certstore.CertRecord, version uint64, signer ed25519.PrivateKey) certstore.CertBody {
	f.t.Helper()
	m, _ := rq7Certificate(f.t, r.Names...)
	defer m.Clear()
	c, err := certstore.Seal(f.store.Cluster, "admin", "req", f.now, m, bytes.Repeat([]byte{9}, 32), signer)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := certstore.SignBody(r.ID, version, c, signer)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *holderFixture) plan(host string, epoch uint64) certstore.Plan {
	return f.h.Plan(f.store, f.book, f.trust, epoch, host, f.now)
}

func picked(p certstore.Plan) []certstore.CertID {
	var out []certstore.CertID
	for _, pick := range p.Picks {
		out = append(out, pick.Record.ID)
	}
	return out
}

// The verdict on a body is kept per record: any number of host names that
// match a wildcard record do signature work once, and the host name never
// becomes a key of anything the node keeps or logs.
func TestCertHolderVerifiesOncePerRecordWhateverTheHostNames(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	wild := f.record(1, "*.example.com")
	fresh := f.record(2, "*.example.com") // newest, its body never arrives
	_ = fresh
	if _, err := f.h.Put(f.store, wild, f.body(wild, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	calls := 0
	counting := func(k [32]byte) bool { calls++; return f.trust(k) }
	for i := 0; i < 10000; i++ {
		host := fmt.Sprintf("r%d.example.com", i)
		p := f.h.Plan(f.store, f.book, counting, 1, host, f.now)
		if got := picked(p); len(got) != 1 || got[0] != 1 {
			t.Fatal(host, "picks", got)
		}
	}
	if calls != 1 {
		t.Fatalf("a body was verified %d times for 10000 random names, want once per record that holds a body", calls)
	}
	// One line for the certificate passed over, whatever the hosts were.
	if n := log.Count("is passed over"); n != 1 {
		t.Fatalf("%d lines for one passed-over certificate", n)
	}
	if len(f.h.verified) > 2 || len(f.h.noted) > 2 {
		t.Fatalf("the holder keeps %d verdicts and %d notes for 2 records", len(f.h.verified), len(f.h.noted))
	}
}

// A new membership epoch (who may sign) or a body that was kept again makes
// the verdicts be judged again; nothing else does.
func TestCertHolderJudgesAgainOnlyOnANewEpochOrBody(t *testing.T) {
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	if _, err := f.h.Put(f.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	calls := 0
	counting := func(k [32]byte) bool { calls++; return f.trust(k) }
	plan := func(epoch uint64) certstore.Plan {
		return f.h.Plan(f.store, f.book, counting, epoch, "shop.example", f.now)
	}
	plan(1)
	plan(1)
	// The body vanishes behind the holder's back: the verdict stands.
	if err := f.store.Delete(7); err != nil {
		t.Fatal(err)
	}
	if got := picked(plan(1)); len(got) != 1 || calls != 1 {
		t.Fatal("the verdict was judged again without a reason", got, calls)
	}
	if got := picked(plan(2)); len(got) != 0 || calls != 1 {
		t.Fatal("a new epoch did not judge again", got, calls)
	}
	// A newer body kept through the holder is judged on its own.
	if _, err := f.h.Put(f.store, r, f.body(r, 2), f.trust); err != nil {
		t.Fatal(err)
	}
	if got := picked(plan(2)); len(got) != 1 {
		t.Fatal("the new body does not serve", got)
	}
	// Time passing a NotAfter changes the plan without a new verdict.
	p := plan(2)
	f.now = p.Until + 1
	if got := picked(plan(2)); len(got) != 0 {
		t.Fatal("an expired pick still served")
	}
}

// The newest record's body is not here yet: the older one serves, the
// fallback is logged once when it starts and once when it ends.
func TestCertHolderLogsAFallbackOnceOnEntryAndOnExit(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	old := f.record(1, "shop.example")
	newest := f.record(2, "shop.example")
	if _, err := f.h.Put(f.store, old, f.body(old, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		f.h.mu.Lock()
		f.h.gen++ // force a rebuild each time
		f.h.mu.Unlock()
		if got := picked(f.plan("shop.example", 1)); len(got) != 1 || got[0] != 1 {
			t.Fatal("picks", got)
		}
	}
	log.Once("certificate 0000000000000002 is passed over (not-loaded)")
	if _, err := f.h.Put(f.store, newest, f.body(newest, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	if got := picked(f.plan("shop.example", 1)); len(got) != 1 || got[0] != 2 {
		t.Fatal("picks after load", got)
	}
	log.Once("certificate 0000000000000002 can serve again")
}

// A refused body is logged with its reason once; a stale one is no event; the
// log clears when a body is kept.
func TestCertHolderLogsABodyRefusalOnceAndItsEnd(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(5, "shop.example")
	b := f.body(r, 1)
	untrusted := func([32]byte) bool { return false }
	for i := 0; i < 3; i++ {
		if _, err := f.h.Put(f.store, r, b, untrusted); err == nil {
			t.Fatal("an untrusted signer was kept")
		}
	}
	log.Once("version 1 refused: signer")
	if _, err := f.h.Put(f.store, r, b, f.trust); err != nil {
		t.Fatal(err)
	}
	log.Once("version 1 is kept")
	if _, err := f.h.Put(f.store, r, b, f.trust); err == nil {
		t.Fatal("the same version was kept twice")
	}
	log.Never("refused: stale-version")
}

// A sweep that was not given a complete read keeps every body and says so
// once; a complete read drops the bodies of destroyed records.
func TestCertHolderSweepNeedsACompleteRead(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(5, "shop.example")
	if _, err := f.h.Put(f.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	empty := certstore.NewRecordBook(f.store.Cluster)
	for i := 0; i < 2; i++ {
		f.h.Sweep(f.store, empty, errors.New("view unreadable"))
	}
	if f.store.Version(5) != 1 {
		t.Fatal("a failed read dropped a body")
	}
	log.Once("the sweep did not run")
	f.h.Sweep(f.store, empty, nil)
	if f.store.Version(5) != 0 {
		t.Fatal("a destroyed record's body was kept")
	}
	log.Once("certificate sweep runs again")
}

// The node that signed a body leaves the voters: the cert keeps serving from
// the body already loaded (no gap), the log says why once, and a body
// re-signed by a current voter then replaces it. A node that restarts in
// that state has nothing loaded and does not serve it.
func TestCertHolderKeepsServingWhenTheSignerLeavesUntilAResign(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	if _, err := f.h.Put(f.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	if got := picked(f.plan("shop.example", 1)); len(got) != 1 {
		t.Fatal("not serving", got)
	}
	// Epoch 2: the first signer is no longer a voter; another voter is.
	second := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{4}, 32))
	f.trust = func(k [32]byte) bool { return k == [32]byte(second.Public().(ed25519.PublicKey)) }
	for i := 0; i < 3; i++ {
		if got := picked(f.plan("shop.example", 2)); len(got) != 1 {
			t.Fatal("a gap: the loaded body stopped serving", got)
		}
	}
	log.Once("keeps serving a body whose signer is no longer a voter")
	// An unrelated certificate is renewed meanwhile: that must not end A's grace.
	other := f.record(8, "other.example")
	if _, err := f.h.Put(f.store, other, f.bodyBy(other, 1, second), f.trust); err != nil {
		t.Fatal(err)
	}
	if got := picked(f.plan("shop.example", 2)); len(got) != 1 {
		t.Fatal("another certificate's renewal ended the grace", got)
	}
	// A restart (a holder with no memory of serving it) does not serve it.
	if got := picked((&certHolder{}).Plan(f.store, f.book, f.trust, 2, "shop.example", f.now)); len(got) != 0 {
		t.Fatal("an unverifiable body served after a restart")
	}
	// The re-signed body arrives from a current voter and replaces it.
	m, _ := rq7Certificate(t, "shop.example")
	defer m.Clear()
	c, err := certstore.Seal(f.store.Cluster, "admin", "req", f.now, m, bytes.Repeat([]byte{9}, 32), second)
	if err != nil {
		t.Fatal(err)
	}
	b, err := certstore.SignBody(7, 2, c, second)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := f.h.Put(f.store, r, b, f.trust); err != nil || !applied {
		t.Fatal("the re-signed body was refused", applied, err)
	}
	if got := picked(f.plan("shop.example", 2)); len(got) != 1 || f.store.Version(7) != 2 {
		t.Fatal("the re-signed body does not serve", got)
	}
	log.Once("serves a body signed by a current voter again")
}

// When the signer of a body leaves the voters, the body keeps serving, the
// leader signs it again as the next version, and the new body is accepted:
// no gap, one log line when it is done.
func TestCertResignAfterTheSignerLeaves(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	if _, err := f.h.Put(f.store, r, f.body(r, 1), f.trust); err != nil {
		t.Fatal(err)
	}
	if got := picked(f.plan("shop.example", 1)); len(got) != 1 {
		t.Fatal("not serving before", got)
	}
	leader := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{4}, 32))
	leaderPub := [32]byte(leader.Public().(ed25519.PublicKey))
	f.trust = func(k [32]byte) bool { return k == leaderPub } // old signer left
	if got := picked(f.plan("shop.example", 2)); len(got) != 1 {
		t.Fatal("a gap: the body stopped serving when its signer left", got)
	}
	calls := 0
	reseal := func(rec certstore.CertRecord, b certstore.CertBody) (certstore.CertBody, error) {
		calls++
		return f.bodyBy(rec, b.Version+1, leader), nil
	}
	for i := 0; i < 3; i++ {
		out := f.h.Resign(f.store, f.book, f.trust, reseal)
		if (i == 0) != (len(out) == 1) {
			t.Fatal(i, "re-signed", len(out))
		}
	}
	if calls != 1 || f.store.Version(7) != 2 {
		t.Fatalf("%d re-signs, version %d", calls, f.store.Version(7))
	}
	if got := picked(f.plan("shop.example", 2)); len(got) != 1 {
		t.Fatal("not serving after", got)
	}
	if n := log.Count("is signed again as version 2"); n != 1 {
		t.Fatal(n, "lines")
	}
}

// A failed re-sign is said once and tried again; a body whose signature is not
// its signer's is never signed again and never kept serving.
func TestCertResignFailureIsLoggedOnce(t *testing.T) {
	log := logtest.Start(t)
	f := newHolderFixture(t)
	r := f.record(7, "shop.example")
	b := f.body(r, 1)
	if _, err := f.h.Put(f.store, r, b, f.trust); err != nil {
		t.Fatal(err)
	}
	f.trust = func([32]byte) bool { return false }
	fail := func(certstore.CertRecord, certstore.CertBody) (certstore.CertBody, error) {
		return certstore.CertBody{}, errors.New("no key")
	}
	for i := 0; i < 3; i++ {
		if out := f.h.Resign(f.store, f.book, f.trust, fail); len(out) != 0 {
			t.Fatal("re-signed")
		}
	}
	if n := log.Count("cannot be signed again"); n != 1 {
		t.Fatal(n, "lines")
	}
	b.Signature = append([]byte{}, b.Signature...)
	b.Signature[0] ^= 1
	if b.Authentic() {
		t.Fatal("a tampered signature is authentic")
	}
}
