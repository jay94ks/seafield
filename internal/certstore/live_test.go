// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/storage"
)

func liveFixture(t *testing.T, hosts ...string) (LiveStore, CertRecord, Certificate) {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c, _, m := signedCertificate(t, 10, 300, 20, hosts...)
	m.Clear()
	r := CertRecord{ID: 0x1122334455667788, Names: hosts, Source: SourceUpload, Creator: "admin", Request: "req", CreatedRevision: 5}
	return LiveStore{DB: db, Cluster: c.Cluster}, r, c
}

// trustSigner trusts the keys it is given, as the committed view would trust
// its voters and its leader.
func trustSigner(keys ...ed25519.PrivateKey) func([32]byte) bool {
	return func(signer [32]byte) bool {
		for _, k := range keys {
			if [32]byte(k.Public().(ed25519.PublicKey)) == signer {
				return true
			}
		}
		return false
	}
}

func refusedWith(t *testing.T, err error, reason string) {
	t.Helper()
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Reason != reason {
		t.Fatalf("want refusal %q, got %v", reason, err)
	}
}

func TestCertIDTextRoundTrip(t *testing.T) {
	id := CertID(0x1122334455667788)
	if id.String() != "1122334455667788" {
		t.Fatal(id.String())
	}
	if back, ok := ParseCertID(id.String()); !ok || back != id {
		t.Fatal("round trip")
	}
	for _, bad := range []string{"", "0000000000000000", "112233445566778", "zz22334455667788"} {
		if _, ok := ParseCertID(bad); ok {
			t.Fatalf("%q parsed", bad)
		}
	}
}

// A renewal is a higher version of the same id; an equal or older body
// changes nothing, so a holder that is told twice, or late, stays right.
func TestLiveStoreKeepsOnlyTheNewestVersion(t *testing.T) {
	s, r, c := liveFixture(t, "shop.example")
	trust := trustSigner(testSigner)
	one, err := SignBody(r.ID, 1, c, testSigner)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := s.Put(r, one, trust); err != nil || !applied {
		t.Fatal(applied, err)
	}
	if applied, err := s.Put(r, one, trust); applied {
		t.Fatal("the same version applied again")
	} else {
		refusedWith(t, err, RefuseStale)
	}
	two, _ := SignBody(r.ID, 2, c, testSigner)
	if applied, err := s.Put(r, two, trust); err != nil || !applied {
		t.Fatal(applied, err)
	}
	if applied, _ := s.Put(r, one, trust); applied {
		t.Fatal("an older body replaced a newer one")
	}
	if s.Version(r.ID) != 2 {
		t.Fatal("version", s.Version(r.ID))
	}
	got, err := s.Get(r.ID)
	if err != nil || got.Certificate.Metadata.ID != c.Metadata.ID {
		t.Fatal(err)
	}
}

func TestLiveStoreRefusesWhatTheRecordDoesNotName(t *testing.T) {
	s, r, c := liveFixture(t, "shop.example")
	trust := trustSigner(testSigner)
	good, _ := SignBody(r.ID, 1, c, testSigner)
	other := good
	other.ID = r.ID + 1 // another record's id with this body's signature
	wrongNames := r
	wrongNames.Names = []string{"other.example"}
	moved := good
	moved.Version = 7 // the signature does not cover this version
	cases := map[string]struct {
		r      CertRecord
		b      CertBody
		trust  func([32]byte) bool
		reason string
	}{
		"another id":       {r, other, trust, RefuseID},
		"names not named":  {wrongNames, good, trust, RefuseNames},
		"signer not known": {r, good, trustSigner(), RefuseSigner},
		"no trust given":   {r, good, nil, RefuseSigner},
		"version changed":  {r, moved, trust, RefuseSig},
		"no signature":     {r, CertBody{ID: r.ID, Version: 1, Certificate: c}, trust, RefuseSig},
		"bad record":       {CertRecord{}, good, trust, RefuseRecord},
	}
	for name, tc := range cases {
		applied, err := s.Put(tc.r, tc.b, tc.trust)
		if applied {
			t.Fatalf("%s: accepted", name)
		}
		refusedWith(t, err, tc.reason)
		if !errors.Is(err, ErrCertificate) {
			t.Fatalf("%s: a refusal is not ErrCertificate", name)
		}
	}
	if _, err := s.Get(r.ID); !errors.Is(err, storage.ErrMissing) {
		t.Fatal("a refused body was stored", err)
	}
	// A body of another cluster is refused even when its record accepts it.
	s.Cluster = [32]byte{2}
	_, err := s.Put(r, good, trust)
	refusedWith(t, err, RefuseCluster)
}

// The node that made a certificate may leave or rekey. Another voter renews
// it, the holders accept the renewal without a Raft write, and the old
// signer's body stays until a newer version replaces it.
func TestAnotherVoterMayRenewAfterTheFirstSignerLeaves(t *testing.T) {
	s, r, c := liveFixture(t, "shop.example")
	first, _ := SignBody(r.ID, 1, c, testSigner)
	if _, err := s.Put(r, first, trustSigner(testSigner)); err != nil {
		t.Fatal(err)
	}
	// The first signer is no longer a voter or the leader: its body is still
	// held (it is not dropped on removal) but it cannot make a newer one.
	second := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{4}, 32))
	m := certificateMaterial(t, []string{"shop.example"}, 10, 1000)
	defer m.Clear()
	renewed, err := Seal(c.Cluster, "acme", "renewal", 30, m, bytes.Repeat([]byte{9}, 32), second)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := SignBody(r.ID, 2, renewed, second)
	if _, err = s.Put(r, body, trustSigner(testSigner)); err == nil {
		t.Fatal("a signer the view does not know renewed")
	} else {
		refusedWith(t, err, RefuseSigner)
	}
	if applied, err := s.Put(r, body, trustSigner(second)); err != nil || !applied {
		t.Fatal("the new voter's renewal was refused:", applied, err)
	}
	if got, _ := s.Get(r.ID); got.Version != 2 || got.Certificate.Sealer != renewed.Sealer {
		t.Fatal("the renewal is not the held body")
	}
	if first.Verify(r, trustSigner(second)) == nil {
		t.Fatal("a removed signer's body verified against a view that no longer knows it")
	}
}

func TestCertRecordValidate(t *testing.T) {
	ok := CertRecord{ID: 1, Names: []string{"a.example", "*.b.example"}, Source: SourceACME, Creator: "acme", Request: "req"}
	if ok.Validate() != nil {
		t.Fatal("a good record refused")
	}
	adopted := ok
	adopted.Source, adopted.Adopted = SourceAdopted, &CertAdopted{OldID: ID{3}}
	if adopted.Validate() != nil {
		t.Fatal("an adopted record refused")
	}
	for name, mutate := range map[string]func(*CertRecord){
		"no id":              func(r *CertRecord) { r.ID = 0 },
		"no names":           func(r *CertRecord) { r.Names = nil },
		"duplicate name":     func(r *CertRecord) { r.Names = []string{"a.example", "a.example"} },
		"bad name":           func(r *CertRecord) { r.Names = []string{"A_.example"} },
		"too many names":     func(r *CertRecord) { r.Names = make([]string, MaxNames+1) },
		"unknown source":     func(r *CertRecord) { r.Source = "other" },
		"adopted no origin":  func(r *CertRecord) { r.Source = SourceAdopted },
		"origin not adopted": func(r *CertRecord) { r.Adopted = &CertAdopted{} },
	} {
		r := ok
		mutate(&r)
		if r.Validate() == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestLiveStoreIsBoundedAndSweptByRecords(t *testing.T) {
	s, r, c := liveFixture(t, "shop.example")
	for i := 0; i < MaxEntries; i++ {
		ri := r
		ri.ID = CertID(100 + i)
		b, _ := SignBody(ri.ID, 1, c, testSigner)
		if _, err := s.Put(ri, b, trustSigner(testSigner)); err != nil {
			t.Fatal(i, err)
		}
	}
	extra := r
	extra.ID = 99999
	b, _ := SignBody(extra.ID, 1, c, testSigner)
	_, err := s.Put(extra, b, trustSigner(testSigner))
	refusedWith(t, err, RefuseFull)
	if !errors.Is(err, ErrBodyLimit) {
		t.Fatal("a full store is not ErrBodyLimit")
	}
	// A renewal of a held id is not a new entry, so it still fits when full.
	again := r
	again.ID = 100
	b2, _ := SignBody(again.ID, 2, c, testSigner)
	if applied, err := s.Put(again, b2, trustSigner(testSigner)); err != nil || !applied {
		t.Fatal(applied, err)
	}
	keep := []CertRecord{{ID: 100}, {ID: 101}}
	dropped, err := s.Sweep(keep, nil)
	if err != nil || len(dropped) != MaxEntries-2 {
		t.Fatal(len(dropped), err)
	}
	// A failed or partial read of the records keeps every copy.
	if dropped, err = s.Sweep(nil, errors.New("view unreadable")); !errors.Is(err, ErrIncompleteView) || len(dropped) != 0 {
		t.Fatal("a failed read dropped copies:", dropped, err)
	}
	ids, _ := s.IDs()
	if len(ids) != 2 || ids[0] != 100 || ids[1] != 101 {
		t.Fatal(ids)
	}
	if err = s.Delete(100); err != nil || s.Version(100) != 0 {
		t.Fatal("delete", err)
	}
	if err = s.Delete(100); err != nil {
		t.Fatal("deleting a missing copy failed", err)
	}
}
