// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"bytes"
	"errors"
	"testing"
)

func TestSecretItemOpensOnlyForItsRecipientOperationAndName(t *testing.T) {
	r, err := NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := NewRecipient()
	cluster := [32]byte{1}
	plain := bytes.Repeat([]byte{7}, 300)
	it, err := SealItem(r.Public(), cluster, "op-1", "vault-value", "db/password", 4, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(it.Sealed.Box, plain[:16]) {
		t.Fatal("plain bytes in the box")
	}
	got, err := r.OpenItem(cluster, "op-1", it)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal("recipient", err)
	}
	if _, err := other.OpenItem(cluster, "op-1", it); !errors.Is(err, ErrBackup) {
		t.Fatal("another recipient opened the item")
	}
	if _, err := r.OpenItem(cluster, "op-2", it); !errors.Is(err, ErrBackup) {
		t.Fatal("another operation opened the item")
	}
	if _, err := r.OpenItem([32]byte{2}, "op-1", it); !errors.Is(err, ErrBackup) {
		t.Fatal("another cluster opened the item")
	}
	for name, edit := range map[string]func(*SecretItem){
		"kind": func(i *SecretItem) { i.Kind = "cert-key" }, "id": func(i *SecretItem) { i.ID = "db/other" }, "revision": func(i *SecretItem) { i.Revision = 5 },
	} {
		moved := it
		edit(&moved)
		if _, err := r.OpenItem(cluster, "op-1", moved); !errors.Is(err, ErrBackup) {
			t.Fatal(name, "of a sealed item could be changed")
		}
	}
	if _, err := SealItem(r.Public(), cluster, "op-1", "vault-value", "x", 1, make([]byte, MaxSecretItem+1)); !errors.Is(err, ErrBackup) {
		t.Fatal("an oversize item was sealed")
	}
}

func TestSecretsSectionIsCanonicalAndStrict(t *testing.T) {
	r, _ := NewRecipient()
	mk := func(kind, id string) SecretItem {
		it, err := SealItem(r.Public(), [32]byte{1}, "op", kind, id, 1, []byte("secret-"+id))
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	section, err := EncodeSecrets([]SecretItem{mk("vault-value", "b"), mk("cert-key", "z"), mk("vault-value", "a")})
	if err != nil {
		t.Fatal(err)
	}
	items, err := DecodeSecrets(section)
	if err != nil || len(items) != 3 || items[0].Kind != "cert-key" || items[1].ID != "a" || items[2].ID != "b" {
		t.Fatal("order", err, items)
	}
	if empty, err := EncodeSecrets(nil); err != nil || empty != nil {
		t.Fatal("no items is no section", err)
	}
	if got, err := DecodeSecrets(nil); err != nil || got != nil {
		t.Fatal("empty section", err)
	}
	if _, err := EncodeSecrets([]SecretItem{mk("cert-key", "z"), mk("cert-key", "z")}); !errors.Is(err, ErrBackup) {
		t.Fatal("an item twice")
	}
	for name, bad := range map[string][]byte{
		"cut": section[:len(section)-1], "long": append(bytes.Clone(section), 0), "magic": append([]byte("XXXX"), section[4:]...),
		"changed": append(bytes.Clone(section[:len(section)-3]), "}]x"...),
	} {
		if _, err := DecodeSecrets(bad); !errors.Is(err, ErrBackup) {
			t.Fatal(name, "section was accepted")
		}
	}
}
