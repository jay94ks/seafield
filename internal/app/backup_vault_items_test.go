// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/secrets"
)

// A vault value travels in a backup as its data key and the value as stored,
// sealed to the backup's recipient. The restore keeps it only when the value is
// the one the item names and the key is the one the value names, and then holds
// the key in a box sealed to its own node, never plain.
func TestVaultItemRoundTripsAndRefusesMismatches(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	v := secrets.BuiltinValue{Schema: 1, Cluster: [32]byte{1}, Realm: "tenant", Kind: secrets.ValueWrite, Object: "data", Revision: 1, Keys: []string{"A"}, Write: "w1", KeyID: secrets.BuiltinKeyID(key), Sealed: make([]byte, 1)}
	// The largest value the store takes: its JSON at the store's own bound.
	var raw []byte
	for n := secrets.MaxBuiltinValue; ; n -= 64 {
		v.Sealed = make([]byte, n)
		if _, err := rand.Read(v.Sealed); err != nil {
			t.Fatal(err)
		}
		var err error
		if raw, err = json.Marshal(v); err != nil {
			t.Fatal(err)
		}
		if len(raw) <= secrets.MaxBuiltinValue+4096 {
			break
		}
	}
	plain := append(append([]byte{}, key...), raw...)
	if len(plain) > clusterbackup.MaxSecretItem {
		t.Fatalf("the largest vault value makes an item of %d bytes, over the bound %d", len(plain), clusterbackup.MaxSecretItem)
	}
	it := vaultKeyItem(v.Digest())
	recipient, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := clusterbackup.SealItem(recipient.Public(), v.Cluster, "op", vaultKeyKind, it.ID, it.Revision, plain)
	if err != nil {
		t.Fatal("the largest vault value does not seal", err)
	}
	opened, err := recipient.OpenItem(v.Cluster, "op", sealed)
	if err != nil {
		t.Fatal(err)
	}
	gotKey, got, ok := vaultItemValue(sealed, opened)
	if !ok || !bytes.Equal(gotKey, key) || got.Digest() != v.Digest() {
		t.Fatal("the item did not come back as it was sealed")
	}

	other := bytes.Repeat([]byte{8}, 32)
	if _, _, ok := vaultItemValue(sealed, append(append([]byte{}, other...), raw...)); ok {
		t.Fatal("a key the value does not name was kept")
	}
	moved := sealed
	moved.ID = vaultKeyItem([32]byte{9}).ID
	if _, _, ok := vaultItemValue(moved, opened); ok {
		t.Fatal("a value under another digest was kept")
	}
	if _, _, ok := vaultItemValue(sealed, key); ok {
		t.Fatal("an item with no value was kept")
	}

	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	store, err := secrets.OpenBuiltinStore(filepath.Join(t.TempDir(), "b.db"), 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	r := &Runtime{Identity: self}
	r.vault.builtin = store
	if !r.putVaultValue(gotKey, got) {
		t.Fatal("the restore could not store the value")
	}
	box, held := store.Box(v.Digest())
	if !held || bytes.Contains(box, key) || !store.Has(v.Digest()) {
		t.Fatal("the value or its box is not stored, or the box holds the plain key")
	}
	back, err := r.openBuiltinKey(got)
	if err != nil || !bytes.Equal(back, key) {
		t.Fatal("the restoring node cannot open the key from its own box", err)
	}
}

// A voter that has no builtin store makes a backup that lacks every vault value;
// it must say so, not report that nothing is missing.
func TestVaultHoldingsWithoutAStoreAreAllMissing(t *testing.T) {
	holdings := []secrets.BuiltinHolding{{Kind: secrets.ValueWrite, Object: "a", Revision: 1, Digest: [32]byte{1}}, {Kind: secrets.VerifierWrite, Object: "g", Revision: 2, Digest: [32]byte{2}}}
	recipient, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	items, missing, err := sealVaultHoldings(holdings, nil, recipient.Public(), [32]byte{1}, "op")
	if err != nil || len(items) != 0 || missing != len(holdings) {
		t.Fatalf("a voter with no store gave %d items and %d missing of %d holdings (%v)", len(items), missing, len(holdings), err)
	}
	// With a store, only the holding it cannot give is counted.
	plainOf := func(d [32]byte) ([]byte, error) {
		if d == holdings[0].Digest {
			return bytes.Repeat([]byte{3}, 40), nil
		}
		return nil, secrets.ErrBuiltin
	}
	items, missing, err = sealVaultHoldings(holdings, plainOf, recipient.Public(), [32]byte{1}, "op")
	if err != nil || len(items) != 1 || missing != 1 {
		t.Fatalf("a holding the voter lacks was not counted alone: %d items, %d missing (%v)", len(items), missing, err)
	}
}
