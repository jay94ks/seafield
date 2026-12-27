// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/secrets"
)

// A secret source gathers the items of one kind for a cluster backup. Each item
// is opened by a node that holds it and sealed straight to the backup's
// one-time recipient, which only the committed backup record names, so the
// voter that serves the backup sees the plain bytes only of what it holds
// itself. missing counts the items of the kind that nobody could give.
type secretSource struct {
	kind    string
	collect func(r *Runtime, ctx context.Context, s state.State, recipient [32]byte, operation string) (items []clusterbackup.SecretItem, missing int, err error)
}

// backupSecretSources are the kinds a backup carries, in the order they are
// gathered. Every kind that is sealed to node keys belongs here.
var backupSecretSources = []secretSource{
	{kind: certKeyKind, collect: (*Runtime).backupCertKeys},
	{kind: vaultKeyKind, collect: (*Runtime).backupVaultValues},
	{kind: credentialKeyKind, collect: backupDataKeys(credentialKeyKind)},
	{kind: providerKeyKind, collect: backupDataKeys(providerKeyKind)},
}

// backupSecrets is the secret-items section of a cluster backup (userauth's
// ClusterBackupSecrets): the sealed items by kind, and what is missing by kind.
func (r *Runtime) backupSecrets(ctx context.Context, s state.State, recipient [32]byte, operation string) ([]byte, []clusterbackup.SecretsMissing, error) {
	var items []clusterbackup.SecretItem
	var missing []clusterbackup.SecretsMissing
	for _, src := range backupSecretSources {
		got, lost, err := src.collect(r, ctx, s, recipient, operation)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, got...)
		if lost > 0 {
			missing = append(missing, clusterbackup.SecretsMissing{Kind: src.kind, Count: uint32(lost)})
			logsub.Warnf(logsub.Engine, "cluster backup: no holder gave %d item(s) of kind %s; they are not in the backup", lost, src.kind)
		}
	}
	section, err := clusterbackup.EncodeSecrets(items)
	return section, missing, err
}

// backupCertKeys seals the data key of each certificate this voter holds a box
// for. Every voter holds every certificate key, so no other node is asked; a
// body this voter does not hold, or a key it cannot open, is counted.
func (r *Runtime) backupCertKeys(ctx context.Context, s state.State, recipient [32]byte, operation string) ([]clusterbackup.SecretItem, int, error) {
	book, err := r.controlPolicy.CertRecords(s)
	if err != nil {
		return nil, 0, err
	}
	bodies, missing, err := r.certLive().Backup(book.Records)
	if err != nil {
		return nil, 0, err
	}
	node, err := r.certKeyOwnNode()
	if err != nil {
		return nil, 0, err
	}
	var items []clusterbackup.SecretItem
	for _, b := range bodies {
		id := b.Certificate.Metadata.ID
		it := certKeyItem(id)
		key, err := node.Open(it)
		if err != nil || certKeyVerify(b.Certificate.KeyID)(key) != nil {
			clear(key)
			missing++
			continue
		}
		sealed, err := clusterbackup.SealItem(recipient, r.controlPolicy.Cluster, operation, certKeyKind, it.ID, it.Revision, key)
		clear(key)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, sealed)
	}
	return items, missing, nil
}

// backupVaultValues seals each builtin vault value (secret values and password
// verifiers) this voter holds: the data key from its own box in front of the
// value as stored, which is sealed under that key. A holding this voter lacks
// the value or the key for is counted.
func (r *Runtime) backupVaultValues(ctx context.Context, s state.State, recipient [32]byte, operation string) ([]clusterbackup.SecretItem, int, error) {
	vault, err := r.controlPolicy.Vault(s)
	if err != nil {
		return nil, 0, err
	}
	var holdings []secrets.BuiltinHolding
	for _, tree := range vault.Trees {
		holdings = append(holdings, tree.BuiltinHoldings()...)
	}
	// A voter without the builtin store holds none of the values: every holding
	// is counted as missing, never reported as "nothing missing".
	plainOf := r.vaultItemPlain
	if r.vault.builtin == nil {
		plainOf = nil
	}
	return sealVaultHoldings(holdings, plainOf, recipient, r.controlPolicy.Cluster, operation)
}

// sealVaultHoldings seals the plain bytes plainOf gives for each holding; a
// holding it cannot give (or all of them, with no plainOf) is counted.
func sealVaultHoldings(holdings []secrets.BuiltinHolding, plainOf func([32]byte) ([]byte, error), recipient, cluster [32]byte, operation string) ([]clusterbackup.SecretItem, int, error) {
	var items []clusterbackup.SecretItem
	missing := 0
	for _, h := range holdings {
		if plainOf == nil {
			missing++
			continue
		}
		plain, err := plainOf(h.Digest)
		if err != nil {
			missing++
			continue
		}
		it := vaultKeyItem(h.Digest)
		sealed, err := clusterbackup.SealItem(recipient, cluster, operation, vaultKeyKind, it.ID, it.Revision, plain)
		clear(plain)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, sealed)
	}
	return items, missing, nil
}

// backupDataKeys seals, for one kind of data key (a user credential's verifier,
// a provider account's key pair), each key this voter holds with the payload it
// opens: the 32-byte key and then the sealed payload the committed record names.
// A holding this voter lacks the key or the payload for is counted.
func backupDataKeys(kind string) func(*Runtime, context.Context, state.State, [32]byte, string) ([]clusterbackup.SecretItem, int, error) {
	return func(r *Runtime, ctx context.Context, s state.State, recipient [32]byte, operation string) ([]clusterbackup.SecretItem, int, error) {
		wanted, err := wantedDataOf(r.controlPolicy, s)
		if err != nil {
			return nil, 0, err
		}
		node, err := r.dataKeyNode(nil)
		if err != nil {
			return nil, 0, err
		}
		var items []clusterbackup.SecretItem
		missing := 0
		for _, w := range wanted {
			if w.key.Kind != kind {
				continue
			}
			key, err := node.Open(w.key)
			payload, held := (nodeseal.BoltStore{DB: r.reports}).Get(payloadItem(w.key, w.digest))
			if err != nil || dataKeyCheck(w.keyID)(key) != nil || !held || sha256.Sum256(payload) != w.digest {
				clear(key)
				missing++
				continue
			}
			plain := append(append(make([]byte, 0, len(key)+len(payload)), key...), payload...)
			clear(key)
			sealed, err := clusterbackup.SealItem(recipient, r.controlPolicy.Cluster, operation, kind, w.key.ID, w.key.Revision, plain)
			clear(plain)
			if err != nil {
				return nil, 0, err
			}
			items = append(items, sealed)
		}
		return items, missing, nil
	}
}

// restoreDataKey puts a data-key item back: the key into this node's own box and
// the payload beside it, for a record of the restored state that names exactly
// this payload digest and this key.
func (r *Runtime) restoreDataKey(b *RestoreBackup, it clusterbackup.SecretItem, plain []byte) bool {
	if len(plain) <= 32 || len(plain)-32 > maxDataPayload {
		logsub.Warnf(logsub.Engine, "restore: a %s item is malformed", it.Kind)
		return false
	}
	key, payload := plain[:32], plain[32:]
	wanted, err := wantedDataOf(b.policy(), b.state)
	if err != nil {
		logsub.Warnf(logsub.Engine, "restore: a %s item was skipped: the restored records could not be read: %v", it.Kind, err)
		return false
	}
	item := nodeseal.Item{Kind: it.Kind, ID: it.ID, Revision: it.Revision}
	i := slices.IndexFunc(wanted, func(w wantedData) bool { return w.key == item })
	if i < 0 || wanted[i].digest != sha256.Sum256(payload) || dataKeyCheck(wanted[i].keyID)(key) != nil {
		logsub.Warnf(logsub.Engine, "restore: a %s item is not the one the restored record names", it.Kind)
		return false
	}
	node, err := r.dataKeyNode(nil)
	if err == nil {
		err = node.Put(item, key)
	}
	if err != nil {
		logsub.Warnf(logsub.Engine, "restore: a %s item was skipped: this server could not keep its key: %v", it.Kind, err)
		return false
	}
	if (nodeseal.BoltStore{DB: r.reports}).Put(payloadItem(item, wanted[i].digest), payload) != nil {
		logsub.Warnf(logsub.Engine, "restore: a %s payload could not be stored", it.Kind)
		return false
	}
	return true
}

// vaultItemPlain is the plain bytes of a vault item: the 32-byte data key and
// then the value as the store keeps it. The caller clears it.
func (r *Runtime) vaultItemPlain(d [32]byte) ([]byte, error) {
	v, err := r.vault.builtin.Get(d)
	if err != nil {
		return nil, err
	}
	key, err := r.openBuiltinKey(v)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(append(make([]byte, 0, len(key)+len(raw)), key...), raw...), nil
}

// vaultItemValue splits a vault item's plain bytes into the data key and the
// value, and checks that the value is the one the item names and that the key
// is the one the value names.
func vaultItemValue(it clusterbackup.SecretItem, plain []byte) (key []byte, v secrets.BuiltinValue, ok bool) {
	d, named := vaultKeyDigest(nodeseal.Item{Kind: it.Kind, ID: it.ID, Revision: it.Revision})
	if !named || len(plain) <= 32 {
		return nil, v, false
	}
	if json.Unmarshal(plain[32:], &v) != nil || v.Digest() != d || secrets.BuiltinKeyID(plain[:32]) != v.KeyID {
		return nil, secrets.BuiltinValue{}, false
	}
	return plain[:32], v, true
}

// putVaultValue stores v and its data key, in a box sealed to this node, in
// this server's builtin store.
func (r *Runtime) putVaultValue(key []byte, v secrets.BuiltinValue) bool {
	if r.vault.builtin == nil {
		logsub.Warnf(logsub.Engine, "restore: a vault item was skipped: this server has no builtin store")
		return false
	}
	node, box, err := r.vaultKeyNode(nil)
	if err == nil {
		err = node.Put(vaultKeyItem(v.Digest()), key)
	}
	if err == nil {
		err = r.vault.builtin.PutWithBox("held/"+v.StoreKey(), v, *box)
	}
	if err != nil {
		logsub.Warnf(logsub.Engine, "restore: a vault item was skipped: this server could not store it: %v", err)
		return false
	}
	return true
}

// restoreVaultItem puts a vault item back into this server's builtin store. The
// value must be a holding of the restored vault, with the digest and the key
// the item names.
func (r *Runtime) restoreVaultItem(b *RestoreBackup, it clusterbackup.SecretItem, plain []byte) bool {
	key, v, ok := vaultItemValue(it, plain)
	if !ok {
		logsub.Warnf(logsub.Engine, "restore: a vault item is not the value it names")
		return false
	}
	vault, err := b.policy().Vault(b.state)
	if err != nil {
		logsub.Warnf(logsub.Engine, "restore: a vault item was skipped: the restored vault could not be read: %v", err)
		return false
	}
	tree, held := vault.Trees[v.Realm]
	if !held || !slices.ContainsFunc(tree.BuiltinHoldings(), func(h secrets.BuiltinHolding) bool { return h.Digest == v.Digest() }) {
		logsub.Warnf(logsub.Engine, "restore: a vault item names a value the restored vault does not hold")
		return false
	}
	return r.putVaultValue(key, v)
}

// restoreSecretItems opens the backup's secret items with the recipient the
// backup file kept and puts each one into this server's own node store, sealed
// to its own key. An item that does not open, is not at the revision its record
// holds, or does not match the record it belongs to is skipped with one line
// and counted; the restore goes on. The counts by kind are what the restore
// prints.
func (r *Runtime) restoreSecretItems(b *RestoreBackup) ([]SecretsRestored, error) {
	if len(b.items) == 0 {
		return nil, nil
	}
	recipient, err := clusterbackup.RecipientFromPrivate(b.recipient)
	if err != nil {
		return nil, err
	}
	byID := map[string]certstore.Certificate{}
	for _, body := range b.bodies {
		id := body.Certificate.Metadata.ID
		byID[certKeyItem(id).ID] = body.Certificate
	}
	node, err := r.certKeyOwnNode()
	if err != nil {
		return nil, err
	}
	counts := map[string]*SecretsRestored{}
	count := func(kind string) *SecretsRestored {
		if counts[kind] == nil {
			counts[kind] = &SecretsRestored{Kind: kind}
		}
		return counts[kind]
	}
	for _, it := range b.items {
		n := count(it.Kind)
		plain, err := recipient.OpenItem(b.Manifest.Cluster, b.Manifest.Operation, it)
		if err != nil {
			logsub.Warnf(logsub.Engine, "restore: a secret item of kind %s did not open", it.Kind)
			n.Skipped++
			continue
		}
		kept := false
		switch it.Kind {
		case certKeyKind:
			c, ok := byID[it.ID]
			var id certstore.ID
			raw, derr := hex.DecodeString(it.ID)
			if !ok || derr != nil || len(raw) != len(id) {
				logsub.Warnf(logsub.Engine, "restore: a certificate key item names no certificate of the backup")
				break
			}
			copy(id[:], raw)
			if it.Revision != certKeyItem(id).Revision {
				logsub.Warnf(logsub.Engine, "restore: the key of certificate %x is not at the revision the record holds", id[:4])
				break
			}
			if certKeyVerify(c.KeyID)(plain) != nil {
				logsub.Warnf(logsub.Engine, "restore: the key of certificate %x is not the one the certificate names", id[:4])
				break
			}
			if err = node.Put(certKeyItem(id), plain); err != nil {
				clear(plain)
				return nil, err
			}
			kept = true
		case vaultKeyKind:
			kept = r.restoreVaultItem(b, it, plain)
		case credentialKeyKind, providerKeyKind:
			kept = r.restoreDataKey(b, it, plain)
		default:
			logsub.Warnf(logsub.Engine, "restore: a secret item of kind %s is not one this build knows", it.Kind)
		}
		clear(plain)
		if kept {
			n.Kept++
		} else {
			n.Skipped++
		}
	}
	var out []SecretsRestored
	for _, n := range counts {
		logsub.Infof(logsub.Engine, "restore: secret items of kind %s: %d put back, %d skipped", n.Kind, n.Kept, n.Skipped)
		out = append(out, *n)
	}
	slices.SortFunc(out, func(a, b SecretsRestored) int { return strings.Compare(a.Kind, b.Kind) })
	return out, nil
}
