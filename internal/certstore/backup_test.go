// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/storage"
)

// A backup section holds the bodies as stored (the key sealed), reads back
// strictly, and puts bodies back only for records the state names and for
// signers it trusts.
func TestBackupBodiesRoundTripIntoAnEmptyStore(t *testing.T) {
	s, r, c := liveFixture(t, "shop.example")
	trust := trustSigner(testSigner)
	body, err := SignBody(r.ID, 3, c, testSigner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(r, body, trust); err != nil {
		t.Fatal(err)
	}
	gone := CertRecord{ID: 0x0102030405060708, Names: []string{"gone.example"}, Source: SourceUpload, Creator: "admin", Request: "req2", CreatedRevision: 6}
	got, missing, err := s.Backup([]CertRecord{r, gone})
	if err != nil || missing != 1 || len(got) != 1 || got[0].Version != 3 {
		t.Fatalf("backup %+v missing %d %v", got, missing, err)
	}
	section, err := EncodeBackupBodies(s.Cluster, got)
	if err != nil || len(section) == 0 {
		t.Fatal(err)
	}
	if !bytes.Contains(section, []byte("SealedKey")) {
		t.Fatal("the section does not carry the sealed key")
	}
	back, err := DecodeBackupBodies(s.Cluster, section)
	if err != nil || len(back) != 1 || back[0].ID != r.ID || back[0].Version != 3 {
		t.Fatalf("decode %+v %v", back, err)
	}
	if empty, err := EncodeBackupBodies(s.Cluster, nil); err != nil || empty != nil {
		t.Fatal("an empty list is an empty section", err)
	}
	if none, err := DecodeBackupBodies(s.Cluster, nil); err != nil || none != nil {
		t.Fatal("an empty section has no bodies", err)
	}

	db, err := storage.Open(filepath.Join(t.TempDir(), "restored.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	target := LiveStore{DB: db, Cluster: s.Cluster}
	// The state the backup was taken from knows the record: kept. Doing it
	// again is not a refusal (the body is already there).
	for range 2 {
		if kept, refused := target.Restore([]CertRecord{r}, back, trust); kept != 1 || len(refused) != 0 {
			t.Fatalf("restore kept %d refused %v", kept, refused)
		}
	}
	if target.Version(r.ID) != 3 {
		t.Fatal("version", target.Version(r.ID))
	}
	// A record the state no longer has, and a signer that is not trusted.
	db2, _ := storage.Open(filepath.Join(t.TempDir(), "other.db"))
	defer db2.Close()
	other := LiveStore{DB: db2, Cluster: s.Cluster}
	if kept, refused := other.Restore(nil, back, trust); kept != 0 || len(refused) != 1 || refused[0].ID != r.ID || !strings.Contains(refused[0].Reason, "no such record") {
		t.Fatalf("a body of no record: kept %d refused %v", kept, refused)
	}
	if kept, refused := other.Restore([]CertRecord{r}, back, func([32]byte) bool { return false }); kept != 0 || len(refused) != 1 || refused[0].ID != r.ID || refused[0].Reason != RefuseSigner {
		t.Fatalf("an untrusted signer: kept %d refused %v", kept, refused)
	}
	// A record whose names the body's certificate does not cover.
	wrongNames := r
	wrongNames.Names = []string{"other.example"}
	if kept, refused := other.Restore([]CertRecord{wrongNames}, back, trust); kept != 0 || len(refused) != 1 || refused[0].Reason != RefuseNames {
		t.Fatalf("names the certificate does not cover: kept %d refused %v", kept, refused)
	}
}

func TestBackupBodiesDecodeIsStrict(t *testing.T) {
	s, r, c := liveFixture(t, "shop.example")
	body, _ := SignBody(r.ID, 1, c, testSigner)
	section, err := EncodeBackupBodies(s.Cluster, []CertBody{body})
	if err != nil {
		t.Fatal(err)
	}
	other := [32]byte{9}
	for name, raw := range map[string][]byte{
		"truncated":       section[:len(section)-3],
		"trailing":        append(bytes.Clone(section), []byte(`{}`)...),
		"unknown field":   bytes.Replace(section, []byte(`"Schema":1`), []byte(`"Schema":1,"Extra":1`), 1),
		"schema":          bytes.Replace(section, []byte(`"Schema":1`), []byte(`"Schema":2`), 1),
		"not a section":   []byte("hello"),
		"no bodies":       []byte(`{"Schema":1,"Cluster":"` + "AAAA" + `","Bodies":[]}`),
		"another cluster": nil,
	} {
		cluster := s.Cluster
		if name == "another cluster" {
			raw, cluster = section, other
		}
		if _, err := DecodeBackupBodies(cluster, raw); err == nil {
			t.Fatal(name, "decoded")
		}
	}
	dup, err := EncodeBackupBodies(s.Cluster, []CertBody{body, body})
	if err == nil || dup != nil {
		t.Fatal("two bodies of one id were encoded")
	}
	foreign := body
	foreign.Certificate.Cluster = other
	if _, err := EncodeBackupBodies(s.Cluster, []CertBody{foreign}); err == nil {
		t.Fatal("another cluster's body was encoded")
	}
	tooMany := make([]CertBody, MaxEntries+1)
	for i := range tooMany {
		tooMany[i] = body
		tooMany[i].ID = CertID(i + 1)
	}
	if _, err := EncodeBackupBodies(s.Cluster, tooMany); err == nil {
		t.Fatal("more bodies than a store holds were encoded")
	}
}

// A data key sealed for the backup opens only with the same master and id, and
// the sealed keys survive the section codec.
func TestBackupKeysSealAndRoundTrip(t *testing.T) {
	master := bytes.Repeat([]byte{4}, 32)
	id := ID{9}
	key := bytes.Repeat([]byte{7}, 32)
	sealed, err := SealBackupKey(master, id, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenBackupKey(master, id, sealed); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("round trip: %x %v", got, err)
	}
	if _, err := OpenBackupKey(master, ID{8}, sealed); err == nil {
		t.Fatal("a key opened for another certificate")
	}
	if _, err := OpenBackupKey(bytes.Repeat([]byte{5}, 32), id, sealed); err == nil {
		t.Fatal("a key opened under another master")
	}
	s, r, c := liveFixture(t, "shop.example")
	body, err := SignBody(r.ID, 3, c, testSigner)
	if err != nil {
		t.Fatal(err)
	}
	section, err := EncodeBackup(s.Cluster, []CertBody{body}, []BackupKey{{ID: id, Sealed: sealed}})
	if err != nil {
		t.Fatal(err)
	}
	bodies, keys, err := DecodeBackup(s.Cluster, section)
	if err != nil || len(bodies) != 1 || len(keys) != 1 || keys[0].ID != id || !bytes.Equal(keys[0].Sealed, sealed) {
		t.Fatalf("section round trip: %d bodies %d keys %v", len(bodies), len(keys), err)
	}
}
