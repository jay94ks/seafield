// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// MaxSecretItem bounds one secret item's plain bytes: the largest kind is a
// vault value (160 KiB, secrets.MaxBuiltinValue), with room for a frame. A test
// in internal/app keeps it above that.
const MaxSecretItem = 192 << 10

// SecretItem is one secret of the cluster (a certificate key, a vault value,
// ...) as a backup carries it: sealed by the node that holds it straight to the
// backup's one-time recipient. Kind, ID and Revision are bound into the seal, so
// an item cannot be passed off as another.
type SecretItem struct {
	Kind     string
	ID       string
	Revision uint64
	Sealed   SealedKey
}

func itemOperation(operation string, kind, id string, revision uint64) string {
	return fmt.Sprintf("%s\x00item\x00%s\x00%s\x00%d", operation, kind, id, revision)
}

func validItemName(kind, id string) bool {
	return text(kind, 32) && text(id, 256) && !strings.ContainsRune(kind, 0) && !strings.ContainsRune(id, 0)
}

// SealItem seals plain to recipient for the backup operation as the item
// kind/id at revision. A fresh ephemeral key per call makes the zero nonce safe.
func SealItem(recipient [32]byte, cluster [32]byte, operation, kind, id string, revision uint64, plain []byte) (SecretItem, error) {
	if !validItemName(kind, id) || len(plain) == 0 || len(plain) > MaxSecretItem {
		return SecretItem{}, ErrBackup
	}
	pub, err := ecdh.X25519().NewPublicKey(recipient[:])
	if err != nil {
		return SecretItem{}, ErrBackup
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return SecretItem{}, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return SecretItem{}, ErrBackup
	}
	defer clear(shared)
	out := SecretItem{Kind: kind, ID: id, Revision: revision}
	copy(out.Sealed.Ephemeral[:], eph.PublicKey().Bytes())
	op := itemOperation(operation, kind, id, revision)
	aead, info, err := sealKey(shared, cluster, op, recipient, out.Sealed.Ephemeral)
	if err != nil {
		return SecretItem{}, err
	}
	out.Sealed.Box = aead.Seal(nil, make([]byte, aead.NonceSize()), plain, info)
	return out, nil
}

// OpenItem opens an item sealed to r for the operation. The caller clears it.
func (r Recipient) OpenItem(cluster [32]byte, operation string, it SecretItem) ([]byte, error) {
	if !validItemName(it.Kind, it.ID) || len(it.Sealed.Box) == 0 || len(it.Sealed.Box) > MaxSecretItem+64 {
		return nil, ErrBackup
	}
	pub, err := ecdh.X25519().NewPublicKey(it.Sealed.Ephemeral[:])
	if err != nil {
		return nil, ErrBackup
	}
	shared, err := r.private.ECDH(pub)
	if err != nil {
		return nil, ErrBackup
	}
	defer clear(shared)
	aead, info, err := sealKey(shared, cluster, itemOperation(operation, it.Kind, it.ID, it.Revision), r.Public(), it.Sealed.Ephemeral)
	if err != nil {
		return nil, ErrBackup
	}
	plain, err := aead.Open(nil, make([]byte, aead.NonceSize()), it.Sealed.Box, info)
	if err != nil || len(plain) == 0 {
		return nil, ErrBackup
	}
	return plain, nil
}

const secretsMagic = "MDBS"

// EncodeSecrets is the secret-items section: the items sorted by kind and id,
// each once. The section holds only sealed bytes.
func EncodeSecrets(items []SecretItem) ([]byte, error) {
	if len(items) == 0 {
		return nil, nil
	}
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b SecretItem) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i, it := range sorted {
		if !validItemName(it.Kind, it.ID) || len(it.Sealed.Box) == 0 || len(it.Sealed.Box) > MaxSecretItem+64 || i > 0 && sorted[i-1].Kind == it.Kind && sorted[i-1].ID == it.ID {
			return nil, ErrBackup
		}
	}
	raw, err := json.Marshal(sorted)
	if err != nil || len(raw) > MaxSecretsSize-8 {
		return nil, ErrBackup
	}
	return append(binary.LittleEndian.AppendUint32([]byte(secretsMagic), uint32(len(raw))), raw...), nil
}

// DecodeSecrets reads a secret-items section strictly: the bytes must be the
// encoding of the items they hold.
func DecodeSecrets(section []byte) ([]SecretItem, error) {
	if len(section) == 0 {
		return nil, nil
	}
	if len(section) < 8 || string(section[:4]) != secretsMagic || uint64(binary.LittleEndian.Uint32(section[4:8])) != uint64(len(section)-8) {
		return nil, ErrBackup
	}
	var items []SecretItem
	d := json.NewDecoder(bytes.NewReader(section[8:]))
	d.DisallowUnknownFields()
	if d.Decode(&items) != nil || d.More() || len(items) == 0 {
		return nil, ErrBackup
	}
	again, err := EncodeSecrets(items)
	if err != nil || !bytes.Equal(again, section) {
		return nil, ErrBackup
	}
	return items, nil
}
