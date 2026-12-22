// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/storage"
)

// An identity rotation gives the node a new seal key and a new, empty store.
// Before the new identity opens that store to anyone (a Pull, a holder receipt,
// the prune and journal sweeps, the seal key publication), everything the
// previous identity held is carried over once, so one store answers every read
// and a node that is the only holder of an item (a one-voter cluster) does not
// lose it. The previous identity's store stays where it is and keeps serving
// what only it serves.

// storeKindMode says what a rotation does with one kind of item in the store.
type storeKindMode uint8

const (
	// copySealed items are boxes sealed to the node's own key: opened with the
	// predecessor's seed and sealed to the new one.
	copySealed storeKindMode = iota + 1
	// copyPlain items hold no key (a ciphertext, a marker, a journal): copied as
	// they are.
	copyPlain
	// staysWithOldOwner items are served by the previous identity's own runtime
	// from its own store (a volume archive is owned by the identity that packed
	// it); the new identity never opens them.
	staysWithOldOwner
	// storeMarker is the rotation's own record that the copy ran.
	storeMarker
)

// storeCopiedKind marks, in the new store, that the copy from one predecessor
// ran to its end. Without it a later start would bring back items the prune
// already deleted.
const storeCopiedKind = "store-copied"

// nodeSealKinds is every kind of item this package keeps in the node store.
// TestEveryStoredKindIsCopiedOrStays fails for a kind that is not listed here.
var nodeSealKinds = map[string]storeKindMode{
	certKeyKind:           copySealed,
	vaultKeyKind:          copySealed,
	credentialKeyKind:     copySealed,
	providerKeyKind:       copySealed,
	credentialPayloadKind: copyPlain,
	providerPayloadKind:   copyPlain,
	dataSeenKind:          copyPlain,
	dataWriterKind:        copyPlain,
	dataJournalKind:       copyPlain,
	archiveKeyKind:        staysWithOldOwner,
	storeCopiedKind:       storeMarker,
}

func storeKinds(mode storeKindMode) []string {
	var out []string
	for kind, m := range nodeSealKinds {
		if m == mode {
			out = append(out, kind)
		}
	}
	slices.Sort(out)
	return out
}

func storeCopiedItem(from [32]byte) nodeseal.Item {
	return nodeseal.Item{Kind: storeCopiedKind, ID: hex.EncodeToString(from[:]), Revision: 1}
}

// predecessorOf is the identity this node's current one replaced.
func (r *Runtime) predecessorOf() ([32]byte, bool) {
	if r.installation == nil || r.Identity == nil {
		return [32]byte{}, false
	}
	for _, row := range r.installation.record.Root.Keys {
		if row.Proof.New == r.Identity.Public {
			return row.Proof.Old, true
		}
	}
	return [32]byte{}, false
}

// copyFromPredecessor runs the copy into db before db is published as r.reports.
// An I/O error holds the start and tries again, with one log line when it
// begins and one when it ends, until the runtime stops.
func (r *Runtime) copyFromPredecessor(db *storage.DB) error {
	old, ok := r.predecessorOf()
	if !ok || r.historicalOwner {
		return nil
	}
	const key = "store-copy"
	failed := false
	for {
		err := r.copyStoreOnce(db, old)
		if err == nil {
			if failed {
				logsub.ClearChanged(logsub.Engine, key)
				logsub.Infof(logsub.Engine, "identity rotation: the copy from the previous identity's store finished")
			}
			return nil
		}
		failed = true
		logsub.Changed(logsub.Engine, key, "identity rotation: the copy from the previous identity's store failed and is retried: %v", err)
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (r *Runtime) copyStoreOnce(db *storage.DB, old [32]byte) error {
	dst := nodeseal.BoltStore{DB: db}
	marker := storeCopiedItem(old)
	if _, done := dst.Get(marker); done {
		return nil
	}
	cfg, rec := r.installation.config, r.installation.record
	srcPath := filepath.Join(bootstrap.NativeOwnerPath(cfg, rec, old), "control", "observations.db")
	to, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return err
	}
	var from *nodeseal.Key
	seedMissing := false
	if path, ok := bootstrap.OwnerIdentityPath(cfg, rec, old); ok {
		prev, err := identity.Load(path)
		switch {
		case err == nil:
			from, err = nodeseal.NewKey(prev.Private.Seed())
			clear(prev.Private)
			if err != nil {
				return err
			}
		case errors.Is(err, os.ErrNotExist):
			seedMissing = true
		default:
			// Unreadable is not gone: hold the start and try again.
			return err
		}
	} else {
		seedMissing = true
	}
	if _, err := os.Lstat(srcPath); errors.Is(err, os.ErrNotExist) {
		// Nothing to copy from: every item this node should hold is missing like
		// any other and comes from the other holders; with none, the readers say
		// so.
		logsub.Warnf(logsub.Engine, "identity rotation: the previous identity's store is gone; the items this node held are fetched from the other holders (kinds: %s)", strings.Join(storeKinds(copySealed), ", "))
		return dst.Put(marker, []byte{1})
	} else if err != nil {
		return err
	}
	src, err := storage.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	res, err := dst.CopyFrom(nodeseal.BoltStore{DB: src}, from, to, storeKinds(copySealed), storeKinds(copyPlain))
	if err != nil {
		return err
	}
	logsub.Infof(logsub.Engine, "identity rotation: copied from the previous identity's store: %s", describeCopy(res))
	if len(res.Lost) > 0 {
		logsub.Warnf(logsub.Engine, "identity rotation: items that open under no key this node has are missing and are fetched from the other holders: %s", describeCounts(res.Lost))
	}
	if seedMissing {
		// The sealed items could not be opened, and no marker is written: once the
		// identity directory is back, the next start copies them. (The start
		// itself is refused by the historical owner opening, which needs the same
		// directory.)
		logsub.Warnf(logsub.Engine, "identity rotation: the previous identity's directory is missing, so its sealed items were not copied yet; restore it and start again")
		return nil
	}
	// Last: a restart after this point never copies again.
	return dst.Put(marker, []byte{1})
}

func describeCounts(m map[string]int) string {
	kinds := make([]string, 0, len(m))
	for k := range m {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	var b strings.Builder
	for i, k := range kinds {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s %d", k, m[k])
	}
	if b.Len() == 0 {
		return "none"
	}
	return b.String()
}

func describeCopy(c nodeseal.Copied) string {
	return "copied " + describeCounts(c.Copied) + "; already held " + describeCounts(c.Present)
}
