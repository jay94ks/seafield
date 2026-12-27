// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"crypto/ed25519"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/storage"
)

// Actual bbolt/wallet envelopes and reopen: the upload receipt opens only with
// the installation identity that stored it.
func TestReceiptRequiresOriginalIdentityAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original.db")
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{26}, 32))
	next := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{27}, 32))
	native := Native{DB: db, Cluster: [32]byte{1}, Identity: old}
	material := certificateMaterial(t, []string{"app.test"}, 10, 500)
	defer material.Clear()
	in, _ := Inspect(material.Chain, 20)
	_ = in
	key := bytes.Repeat([]byte{28}, 32)
	v, err := native.Prepare("admin", "original", 20, material, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	native.DB = db
	replacement := native
	replacement.Identity = next
	if _, err = replacement.Recover("admin", "original"); err == nil {
		t.Fatal("new identity reinterpreted old receipt owner")
	}
	recovered, err := native.Recover("admin", "original")
	if err != nil || recovered.Digest() != v.Digest() || !bytes.Equal(recovered.SealedKey, v.SealedKey) {
		t.Fatal("original recovery replaced immutable receipt", err)
	}
	if _, err = Open(v, key); err != nil {
		t.Fatal(err)
	}
}
