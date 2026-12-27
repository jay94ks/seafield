// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportopen"
	"github.com/jay94ks/seafield/internal/exportseal"
)

type adoptFixture struct {
	t         *testing.T
	m         Material
	old       ID
	pub       [32]byte
	voter     [32]byte
	priv      *exportseal.PrivateKey
	a         exportbundle.Adoption
	now       int64
	masterKey []byte
}

func newAdoptFixture(t *testing.T, names ...string) *adoptFixture {
	t.Helper()
	now := time.Now().Unix()
	m := certificateMaterial(t, names, now-3600, now+86400)
	in, err := Inspect(m.Chain, now)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(AdoptData{Names: names, Source: "upload", Chain: string(m.Chain)})
	a := exportbundle.Adoption{Kind: AdoptKind, OldID: in.Metadata.ID.String(), OldRevision: 7, BundleID: "bundle-1", ImportCluster: [32]byte{9}, ImportEpoch: 2, Data: data}
	box, err := exportseal.Seal(pub, exportbundle.AAD(exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: data}, exportbundle.BoundID(a.BundleID, a.ImportCluster, a.ImportEpoch), pub), m.Key)
	if err != nil {
		t.Fatal(err)
	}
	voter := [32]byte{4}
	a.Boxes = []exportbundle.Box{{Voter: voter, Sealed: box}}
	a.Digest = exportbundle.AdoptionDigest(a)
	return &adoptFixture{t: t, m: m, old: in.Metadata.ID, pub: pub, voter: voter, priv: priv, a: a, now: now, masterKey: bytes.Repeat([]byte{5}, 32)}
}

// prepare is PrepareAdoption with the digest of the item as given, so a test
// of one refusal is not shadowed by the digest check.
func (f *adoptFixture) prepare(a exportbundle.Adoption, priv *exportseal.PrivateKey, voter [32]byte) (CertRecord, CertBody, error) {
	a.Digest = exportbundle.AdoptionDigest(a)
	return PrepareAdoption(a, openWith(priv, voter), 0x1122334455667788, [32]byte{1}, "admin", "adopt-1", f.now, func(Material) ([]byte, error) { return bytes.Clone(f.masterKey), nil }, testSigner)
}

// openWith is the voter's opener: its own seal key and its identity key.
func openWith(priv *exportseal.PrivateKey, voter [32]byte) func(exportbundle.Adoption) ([]byte, error) {
	return func(a exportbundle.Adoption) ([]byte, error) { return exportopen.Open(a, voter, priv) }
}

func reason(err error) string {
	var r *AdoptRefusal
	if errors.As(err, &r) {
		return r.Reason
	}
	return "other:" + err.Error()
}

// An exported certificate is adopted: the record names the old fingerprint,
// the body is sealed under the new key and serves, the old id resolves to the
// new one, and the key is the one that was exported.
func TestPrepareAdoptionKeepsChainAndKey(t *testing.T) {
	f := newAdoptFixture(t, "shop.example", "www.shop.example")
	rec, body, err := f.prepare(f.a, f.priv, f.voter)
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID == CertID(0) || rec.Source != SourceAdopted || rec.Adopted.OldID != f.old || rec.Adopted.OldRevision != 7 {
		t.Fatalf("%+v", rec)
	}
	if strings.EqualFold(rec.ID.String(), hex.EncodeToString(f.old[:])) {
		t.Fatal("the new id is the old fingerprint")
	}
	book, err := NewRecordBook([32]byte{1}).Put(rec)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := book.ByOldID(f.old)
	if !ok || got.ID != rec.ID {
		t.Fatal("the old id does not resolve to the new one")
	}
	if err := body.Verify(rec, func(s [32]byte) bool { return s == body.Certificate.Sealer }); err != nil {
		t.Fatal(err)
	}
	m, err := OpenMaterial(body.Certificate, f.masterKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(m.Key, f.m.Key) || !bytes.Equal(m.Chain, f.m.Chain) {
		t.Fatal("the chain or the key changed")
	}
	if body.Certificate.Metadata.ID != f.old {
		t.Fatal("the fingerprint changed")
	}
	if _, st := book.AdoptStatus(f.old, rec.Adopted.ExportDigest); st != "same" {
		t.Fatal(st)
	}
	if _, st := book.AdoptStatus(f.old, [32]byte{9}); st != "other" {
		t.Fatal(st)
	}
	if _, st := book.AdoptStatus(ID{1}, [32]byte{}); st != "none" {
		t.Fatal(st)
	}
}

// Every way the item can be wrong is refused with its own reason, and no
// error carries any part of the key.
func TestPrepareAdoptionRefusals(t *testing.T) {
	f := newAdoptFixture(t, "shop.example")
	_, otherPriv, _ := exportseal.GenerateKey()
	other := certificateMaterial(t, []string{"shop.example"}, f.now-3600, f.now+86400)
	expired := certificateMaterial(t, []string{"shop.example"}, f.now-7200, f.now-3600)
	with := func(mut func(*exportbundle.Adoption)) exportbundle.Adoption {
		a := f.a
		a.Data = append([]byte{}, a.Data...)
		a.Boxes = append([]exportbundle.Box(nil), a.Boxes...)
		a.Boxes[0].Sealed = append([]byte{}, a.Boxes[0].Sealed...)
		mut(&a)
		return a
	}
	chainOf := func(m Material, names ...string) []byte {
		d, _ := json.Marshal(AdoptData{Names: names, Source: "upload", Chain: string(m.Chain)})
		return d
	}
	oldOf := func(m Material) string { in, _ := Inspect(m.Chain, f.now); return in.Metadata.ID.String() }
	cases := []struct {
		name string
		a    exportbundle.Adoption
		priv *exportseal.PrivateKey
		pub  [32]byte
		want string
	}{
		{"kind", with(func(a *exportbundle.Adoption) { a.Kind = "volumes" }), f.priv, f.voter, AdoptKindMismatch},
		{"old id", with(func(a *exportbundle.Adoption) { a.OldID = "xyz" }), f.priv, f.voter, AdoptOldID},
		{"data", with(func(a *exportbundle.Adoption) { a.Data = []byte(`{}`) }), f.priv, f.voter, AdoptBadData},
		{"chain is another certificate", with(func(a *exportbundle.Adoption) { a.Data = chainOf(other, "shop.example") }), f.priv, f.voter, AdoptChain},
		{"no box", with(func(a *exportbundle.Adoption) { a.Boxes = nil }), f.priv, f.voter, AdoptNoBox},
		{"another voter key", f.a, otherPriv, f.voter, AdoptOpen},
		{"tampered data", with(func(a *exportbundle.Adoption) { a.Data = chainOf(f.m, "shop.example", "shop.example") }), f.priv, f.voter, AdoptOpen},
		{"another bundle", with(func(a *exportbundle.Adoption) { a.BundleID = "bundle-2" }), f.priv, f.voter, AdoptOpen},
		{"another item", with(func(a *exportbundle.Adoption) { a.OldID = oldOf(other) }), f.priv, f.voter, AdoptChain},
		{"tampered box", with(func(a *exportbundle.Adoption) { a.Boxes[0].Sealed[len(a.Boxes[0].Sealed)-1] ^= 1 }), f.priv, f.voter, AdoptOpen},
		{"name not covered", with(func(a *exportbundle.Adoption) { a.Data = chainOf(f.m, "other.example") }), f.priv, f.voter, AdoptNames},
		{"expired", with(func(a *exportbundle.Adoption) { a.Data = chainOf(expired, "shop.example"); a.OldID = oldOf(expired) }), f.priv, f.voter, AdoptInvalid},
	}
	for _, c := range cases {
		_, _, err := f.prepare(c.a, c.priv, c.pub)
		if reason(err) != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), string(f.m.Key[:40])) || strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%s: the error carries key material", c.name)
		}
	}
}

// A key that belongs to another certificate is refused even when the box
// opens: the chain and the key must match.
func TestPrepareAdoptionRefusesAKeyOfAnotherCertificate(t *testing.T) {
	f := newAdoptFixture(t, "shop.example")
	other := certificateMaterial(t, []string{"shop.example"}, f.now-3600, f.now+86400)
	box, err := exportseal.Seal(f.pub, exportbundle.AAD(exportbundle.Item{Kind: f.a.Kind, OldID: f.a.OldID, Data: f.a.Data}, exportbundle.BoundID(f.a.BundleID, f.a.ImportCluster, f.a.ImportEpoch), f.pub), other.Key)
	if err != nil {
		t.Fatal(err)
	}
	a := f.a
	a.Boxes = []exportbundle.Box{{Voter: f.voter, Sealed: box}}
	if _, _, err := f.prepare(a, f.priv, f.voter); reason(err) != AdoptKeyMismatch {
		t.Fatal(err)
	}
}

// A certificate the old cluster had disabled is adopted disabled: kept, not
// serving.
func TestPrepareAdoptionKeepsADisabledCertificateDisabled(t *testing.T) {
	f := newAdoptFixture(t, "shop.example")
	data, _ := json.Marshal(AdoptData{Names: []string{"shop.example"}, Source: "upload", Chain: string(f.m.Chain), Disabled: true, DisabledBy: "ops"})
	a := f.a
	a.Data = data
	box, err := exportseal.Seal(f.pub, exportbundle.AAD(exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: data}, exportbundle.BoundID(a.BundleID, a.ImportCluster, a.ImportEpoch), f.pub), f.m.Key)
	if err != nil {
		t.Fatal(err)
	}
	a.Boxes = []exportbundle.Box{{Voter: f.voter, Sealed: box}}
	rec, _, err := f.prepare(a, f.priv, f.voter)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Disabled() || rec.DisabledBy != "ops" {
		t.Fatalf("%+v", rec)
	}
	// The book takes it as it is, disabled, and it serves nothing.
	book, err := NewRecordBook([32]byte{1}).Put(rec)
	if err != nil {
		t.Fatal("the book refuses a disabled adopted record:", err)
	}
	if got, _ := book.Record(rec.ID); !got.Disabled() {
		t.Fatal("the book enabled it")
	}
	// Any other record still starts enabled.
	plain := CertRecord{ID: 5, Names: []string{"a.example"}, Source: SourceUpload, Creator: "admin", Request: "r", DisabledBy: "x", DisabledAt: 1}
	if _, err := NewRecordBook([32]byte{1}).Put(plain); err == nil {
		t.Fatal("an uploaded record arrived disabled")
	}
	// A name of the old cluster longer than the bound is refused, not cut.
	long, _ := json.Marshal(AdoptData{Names: []string{"shop.example"}, Chain: string(f.m.Chain), Disabled: true, DisabledBy: strings.Repeat("u", 129)})
	b := f.a
	b.Data = long
	box2, _ := exportseal.Seal(f.pub, exportbundle.AAD(exportbundle.Item{Kind: b.Kind, OldID: b.OldID, Data: long}, exportbundle.BoundID(b.BundleID, b.ImportCluster, b.ImportEpoch), f.pub), f.m.Key)
	b.Boxes = []exportbundle.Box{{Voter: f.voter, Sealed: box2}}
	if _, _, err := f.prepare(b, f.priv, f.voter); reason(err) != AdoptBadData {
		t.Fatal(err)
	}
	if _, _, err := f.prepare(f.a, f.priv, f.voter); err != nil {
		t.Fatal(err)
	}
}

// The digest is the one recomputed from the item: a digest the client made up
// is refused, whether it is malformed or a valid-looking hash of something else.
func TestPrepareAdoptionRecomputesTheDigest(t *testing.T) {
	f := newAdoptFixture(t, "shop.example")
	for _, d := range []string{"12", strings.Repeat("0", 64), ""} {
		a := f.a
		a.Digest = d
		_, _, err := PrepareAdoption(a, openWith(f.priv, f.voter), 1, [32]byte{1}, "admin", "r", f.now, func(Material) ([]byte, error) { return bytes.Clone(f.masterKey), nil }, testSigner)
		if reason(err) != AdoptDigest {
			t.Fatalf("%q: %v", d, err)
		}
	}
	if _, _, err := PrepareAdoption(f.a, openWith(f.priv, f.voter), 1, [32]byte{1}, "admin", "r", f.now, func(Material) ([]byte, error) { return bytes.Clone(f.masterKey), nil }, testSigner); err != nil {
		t.Fatal(err)
	}
}
