// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// This file keeps the voters' stores of credential and provider data keys and
// payloads in line with Raft (devel/next-version/per-node-sealing-prune.md): it
// fills what a voter lacks, deletes what can never commit or was committed and
// is gone, and never deletes by time or by a store mark. A payload and its key
// are handed over before the record that names them commits, so Raft shows no
// write in flight: only two things delete here.
//  1. A different digest committed for the same item (it can never commit).
//  2. The item was seen committed (a local marker) and is now gone.
// Anything else stays and is counted. The writer, the only node that can submit
// the record, keeps a journal entry per hand-over and can tell the voters that
// its write is over (a discard, accepted only from that writer).

const (
	// dataSeenKind marks that this voter saw the record of a key item committed.
	dataSeenKind = "data-seen"
	// dataWriterKind records which node handed over a payload.
	dataWriterKind = "data-writer"
	// dataJournalKind is the writer's journal of its hand-overs.
	dataJournalKind = "data-journal"
	// journalUnknownRoot marks a journal entry whose write can never be shown
	// dead by a state revision (a provider account): it stays until committed or
	// replaced, or until the ledger knows its request or the provider-accounts
	// book moved past the revision it was signed at (Actor, Request, At);
	// otherwise it is only counted.
	journalUnknownRoot = ^uint64(0)
)

// dataJournal is one hand-over of this node as writer.
type dataJournal struct {
	Kind   string // the key item kind
	ID     string // the key item ID
	Digest string // the payload digest, hex
	KeyID  string // sha256 of the data key, hex
	// Root is the credentials root revision the proposal was signed at, 0 while
	// nothing was submitted, journalUnknownRoot when no revision can tell.
	Root uint64
	// Actor and Request name the user operation that writes the record when
	// this node cannot see its outcome (a provider account): the ledger then
	// tells the sweep that it was answered. At is the provider accounts
	// revision that operation is signed at when AtKnown: the write applies only
	// while the book is still at At, so a later revision ends it.
	Actor   string `json:",omitempty"`
	Request string `json:",omitempty"`
	At      uint64 `json:",omitempty"`
	AtKnown bool   `json:",omitempty"`
}

// dataFence names the user operation that will write the record of a hand-over
// whose outcome the writer cannot see.
type dataFence struct {
	Actor, Request string
	At             uint64
	AtKnown        bool
}

func journalItem(key nodeseal.Item, digest [32]byte) nodeseal.Item {
	return nodeseal.Item{Kind: dataJournalKind, ID: key.Kind + "/" + key.ID + "/" + hex.EncodeToString(digest[:]), Revision: 1}
}

func writerItem(key nodeseal.Item, digest [32]byte) nodeseal.Item {
	return nodeseal.Item{Kind: dataWriterKind, ID: key.Kind + "/" + key.ID + "/" + hex.EncodeToString(digest[:]), Revision: 1}
}

func seenItem(key nodeseal.Item) nodeseal.Item {
	return nodeseal.Item{Kind: dataSeenKind, ID: key.Kind + "/" + key.ID, Revision: 1}
}

// dataHandState is the in-process state of the upkeep.
type dataHandState struct {
	upkeepAt time.Time
	counts   string
}

func (r *Runtime) journalWrite(key nodeseal.Item, digest [32]byte, j dataJournal) error {
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return (nodeseal.BoltStore{DB: r.reports}).Put(journalItem(key, digest), raw)
}

// dataHandOverBegun journals a hand-over before anything is pushed.
func (r *Runtime) dataHandOverBegun(key nodeseal.Item, digest, keyID [32]byte, fence *dataFence) error {
	// The caller submits the record where this node cannot see the outcome, so
	// no revision can show the write dead: the entry stays until the record
	// commits or a different one does (journalUnknownRoot).
	j := dataJournal{Kind: key.Kind, ID: key.ID, Digest: hex.EncodeToString(digest[:]), KeyID: hex.EncodeToString(keyID[:]), Root: journalUnknownRoot}
	if fence != nil {
		j.Actor, j.Request, j.At, j.AtKnown = fence.Actor, fence.Request, fence.At, fence.AtKnown
	}
	return r.journalWrite(key, digest, j)
}

// wantedData is what the committed state says every voter should hold.
type wantedData struct {
	key    nodeseal.Item
	digest [32]byte
	keyID  [32]byte
}

func (r *Runtime) wantedData(view cluster.View) ([]wantedData, error) {
	return wantedDataOf(r.controlPolicy, view.State)
}

// wantedDataOf is wantedData for any committed state, such as the one a backup
// restores.
func wantedDataOf(policy control.Policy, s state.State) ([]wantedData, error) {
	var out []wantedData
	for key, o := range s.Objects(control.CredentialsKey + "/") {
		if !o.Present {
			continue
		}
		id := strings.TrimPrefix(key, control.CredentialsKey+"/")
		rec, found, err := policy.BuiltinCredential(s, id)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, wantedData{credentialKeyItem(id), rec.Digest, rec.KeyID})
		}
	}
	accounts, err := policy.ProviderAccounts(s)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts.Accounts {
		out = append(out, wantedData{providerKeyItem(a.Credential.KeyID), a.Credential.Digest, a.Credential.KeyID})
	}
	return out, nil
}

// splitPayloadID splits the ID of a payload item into its key item ID and digest.
func splitPayloadID(id string) (owner string, digest [32]byte, ok bool) {
	i := strings.LastIndexByte(id, '/')
	if i <= 0 {
		return "", digest, false
	}
	raw, err := hex.DecodeString(id[i+1:])
	if err != nil || len(raw) != 32 {
		return "", digest, false
	}
	copy(digest[:], raw)
	return id[:i], digest, true
}

// upkeepDataKeys is one pass over the voter's stores of data keys and payloads.
func (r *Runtime) upkeepDataKeys(ctx context.Context) {
	if r.historicalOwner || r.reports == nil || r.Identity == nil {
		return
	}
	h := &r.vault.hand
	if time.Since(h.upkeepAt) < 30*time.Second {
		return
	}
	h.upkeepAt = time.Now()
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(r.Identity.Public) {
		return
	}
	want, err := r.wantedData(view)
	if err != nil {
		logsub.Changed(logsub.Engine, "data-upkeep", "data key upkeep: the committed records could not be read: %v", err)
		return
	}
	logsub.ClearChanged(logsub.Engine, "data-upkeep")
	store := nodeseal.BoltStore{DB: r.reports}
	committed := map[nodeseal.Item][32]byte{}
	for _, w := range want {
		committed[w.key] = w.digest
	}

	// Fill what this voter lacks, a few per pass, and mark what it saw committed.
	fills, missing := 0, 0
	for _, w := range want {
		if _, ok := store.Get(seenItem(w.key)); !ok {
			_ = store.Put(seenItem(w.key), []byte{1})
		}
		_, boxed := store.Get(w.key)
		payload, have := store.Get(payloadItem(w.key, w.digest))
		if boxed && have && sha256.Sum256(payload) == w.digest {
			continue
		}
		if fills >= builtinFillsPerTick {
			missing++
			continue
		}
		fills++
		if key, err := r.openDataKey(ctx, w.key, r.keyIDOf(w, view)); err == nil {
			clear(key)
		} else {
			missing++
			continue
		}
		if _, err := r.dataPayload(ctx, w.key, w.digest); err != nil {
			missing++
		}
	}
	if missing > 0 {
		logsub.Changed(logsub.Engine, "data-fill-missing", "%d credential or provider secret(s) this voter should hold could not be fetched from another voter yet", missing)
	} else {
		logsub.ClearChanged(logsub.Engine, "data-fill-missing")
	}

	deleted, leftover, leftBytes := pruneData(store, committed)

	r.upkeepJournal(ctx, view, store, committed)

	counts := fmt.Sprintf("%d committed; %d deleted this pass; %d uncommitted left (%d bytes)", len(want), deleted, leftover, leftBytes)
	if counts != h.counts {
		h.counts = counts
		logsub.Infof(logsub.Engine, "data keys: %s", counts)
	}
}

// keyIDOf is the key ID the committed record names for w.
func (r *Runtime) keyIDOf(w wantedData, view cluster.View) [32]byte {
	switch w.key.Kind {
	case credentialKeyKind:
		if rec, found, err := r.controlPolicy.BuiltinCredential(view.State, w.key.ID); err == nil && found {
			return rec.KeyID
		}
	case providerKeyKind:
		raw, _ := hex.DecodeString(w.key.ID)
		var id [32]byte
		copy(id[:], raw)
		return id
	}
	return [32]byte{}
}

// upkeepJournal goes through this node's hand-overs as writer: it drops the
// ones whose record committed and tells the voters about the ones whose write is
// over.
func (r *Runtime) upkeepJournal(ctx context.Context, view cluster.View, store nodeseal.BoltStore, committed map[nodeseal.Item][32]byte) {
	root := view.State.Object(control.CredentialsKey).Revision
	accounts, ok := r.providerAccountsRevision(view.State)
	left := sweepJournal(store, committed, root, ledgerEnded(view.State, accounts, ok), func(key nodeseal.Item, digest [32]byte, keyID string) {
		r.discardData(ctx, key, digest, keyID, store)
	})
	if left > 0 {
		logsub.Changed(logsub.Engine, "data-journal-left", "%d hand-over(s) of this node wait for a write whose result is not known (put the account again, or delete it, to end them)", left)
	} else {
		logsub.ClearChanged(logsub.Engine, "data-journal-left")
	}
}

// ledgerEnded reports whether the user operation a journal entry names is over
// without having written its record: the ledger answered it (a refusal, since
// the record is not committed), or the provider accounts book has moved past the
// revision it was signed at, so it can no longer apply. A request the ledger no
// longer holds, with no revision to compare, is not shown and the entry stays.
// accounts is the book's revision, accountsOK false when it cannot be read.
func ledgerEnded(s state.State, accounts uint64, accountsOK bool) func(dataJournal) bool {
	return func(j dataJournal) bool {
		if j.Actor == "" || j.Request == "" {
			return false
		}
		return journalEnded(j, s.RequestKnown(state.Command{Actor: j.Actor, RequestID: j.Request}), accounts, accountsOK)
	}
}

// journalEnded is ledgerEnded for what the state showed: known is whether the
// ledger holds the request.
func journalEnded(j dataJournal, known bool, accounts uint64, accountsOK bool) bool {
	return known || accountsOK && j.AtKnown && accounts > j.At
}

// providerAccountsRevision is the committed revision of the provider accounts
// book, the one a put-provider-account is checked against.
func (r *Runtime) providerAccountsRevision(s state.State) (uint64, bool) {
	c, err := r.controlPolicy.ProviderAccounts(s)
	return c.Revision, err == nil
}

// sweepJournal goes through the hand-overs this node journaled as writer: an
// entry whose record committed is dropped; one whose write can no longer commit
// (a different record committed, or the revision its proposal was signed at has
// passed) is discarded and dropped; the rest stay, whatever their age.
func sweepJournal(store nodeseal.BoltStore, committed map[nodeseal.Item][32]byte, root uint64, ended func(dataJournal) bool, discard func(nodeseal.Item, [32]byte, string)) (left int) {
	for _, it := range store.List(dataJournalKind) {
		raw, ok := store.Get(it)
		var j dataJournal
		if !ok || json.Unmarshal(raw, &j) != nil {
			_ = store.Delete(it)
			continue
		}
		key := nodeseal.Item{Kind: j.Kind, ID: j.ID, Revision: 1}
		rawDigest, err := hex.DecodeString(j.Digest)
		if err != nil || len(rawDigest) != 32 {
			_ = store.Delete(it)
			continue
		}
		var digest [32]byte
		copy(digest[:], rawDigest)
		cur, isCommitted := committed[key]
		if isCommitted && cur == digest {
			_ = store.Delete(it) // the record committed: nothing is left to say
			continue
		}
		dead := isCommitted // a different record committed
		if !dead && ended != nil && ended(j) {
			dead = true // the operation that would write it was answered or can no longer run
		}
		if !dead && j.Root != journalUnknownRoot {
			dead = j.Root != 0 && root > j.Root // the proposal's revision has passed: it can no longer apply
		}
		if !dead {
			left++
			continue
		}
		discard(key, digest, j.KeyID)
		_ = store.Delete(it)
	}
	return left
}

// dataDiscard tells a voter that the write that handed over Digest is over.
type dataDiscard struct {
	Item   nodeseal.Item
	Digest [32]byte
	KeyID  [32]byte
}

// discardData deletes this node's own copy and tells the voters. It reports
// whether the discard ran: a digest this node's committed view names is kept,
// and a view that cannot be read keeps everything for the sweep.
func (r *Runtime) discardData(ctx context.Context, key nodeseal.Item, digest [32]byte, keyIDHex string, store nodeseal.BoltStore) bool {
	var keyID [32]byte
	if raw, err := hex.DecodeString(keyIDHex); err == nil && len(raw) == 32 {
		copy(keyID[:], raw)
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil {
		return false
	}
	v, err := r.dataKeyView(view)
	if err != nil || namesDigest(v.Digest, key, digest) {
		return false
	}
	r.dropData(key, digest, keyID, store)
	if view.Local {
		return true
	}
	members := v.members
	body, err := json.Marshal(builtinValueRequest{Schema: 1, Discard: &dataDiscard{Item: key, Digest: digest, KeyID: keyID}})
	if err != nil {
		return true
	}
	for _, peer := range r.voterPeers(members) {
		if [32]byte(peer.Key) == r.Identity.Public {
			continue
		}
		call, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = r.callVaultValue(call, peer, body)
		cancel()
	}
	logsub.Infof(logsub.Engine, "data keys: a write that cannot commit was discarded (%s)", nodeseal.Fingerprint(digest))
	return true
}

// dropData deletes a hand-over's payload, its writer record and, when it is the
// key that hand-over carried, the key's box.
func (r *Runtime) dropData(key nodeseal.Item, digest, keyID [32]byte, store nodeseal.BoltStore) {
	_ = store.Delete(payloadItem(key, digest))
	_ = store.Delete(writerItem(key, digest))
	if box, ok := store.Get(key); ok && keyID != ([32]byte{}) {
		if node, err := r.dataKeyNode(nil); err == nil {
			if plain, err := node.Open(key); err == nil {
				if sha256.Sum256(plain) == keyID {
					_ = store.Delete(key)
				}
				clear(plain)
			}
		}
		_ = box
	}
}

// serveDataDiscard deletes a hand-over's leftovers at the request of the node
// that did the hand-over, unless this node's own committed view names that
// digest.
func (r *Runtime) serveDataDiscard(ctx context.Context, caller [32]byte, q dataDiscard) ([]byte, error) {
	if q.Item.Kind != credentialKeyKind && q.Item.Kind != providerKeyKind || q.Item.Revision != 1 || len(q.Item.ID) != 64 {
		return nil, sfcp.ErrAdmission
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	v, err := r.dataKeyView(view)
	if err != nil || !v.members.VoterKey(caller) || !v.members.VoterKey(r.Identity.Public) {
		return nil, sfcp.ErrAdmission
	}
	store := nodeseal.BoltStore{DB: r.reports}
	if !applyDiscard(store, v.Digest, caller, q, func() { r.dropData(q.Item, q.Digest, q.KeyID, store) }) {
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(builtinValueReply{Schema: 1})
}

// namesDigest reports whether a committed view names digest for the item. A
// digest it names is never dropped, on the writer or on a voter.
func namesDigest(digestOf func(nodeseal.Item) ([32]byte, bool), key nodeseal.Item, digest [32]byte) bool {
	cur, committed := digestOf(key)
	return committed && cur == digest
}

// applyDiscard runs a discard when it may run: never for a digest this node's
// own committed view names, and only when the caller is the node that handed
// the payload over. drop deletes the hand-over's leftovers.
func applyDiscard(store nodeseal.BoltStore, digestOf func(nodeseal.Item) ([32]byte, bool), caller [32]byte, q dataDiscard, drop func()) bool {
	if namesDigest(digestOf, q.Item, q.Digest) {
		logsub.Changed(logsub.Engine, "data-discard-refused", "a discard from %s for a committed payload was refused", nodeseal.Fingerprint(caller))
		return false
	}
	writer, ok := store.Get(writerItem(q.Item, q.Digest))
	if !ok || !bytes.Equal(writer, caller[:]) {
		return false
	}
	drop()
	return true
}

// pruneData deletes what can never commit (a different digest committed for the
// same item) or committed and is gone (the item was seen committed, now it is
// not); it never deletes by time or by a store mark. What it cannot judge stays
// and is counted.
func pruneData(store nodeseal.BoltStore, committed map[nodeseal.Item][32]byte) (deleted, leftover, leftBytes int) {
	for _, kind := range []string{credentialPayloadKind, providerPayloadKind} {
		for _, it := range store.List(kind) {
			owner, digest, ok := splitPayloadID(it.ID)
			if !ok {
				continue
			}
			ownerKind := credentialKeyKind
			if kind == providerPayloadKind {
				ownerKind = providerKeyKind
			}
			key := nodeseal.Item{Kind: ownerKind, ID: owner, Revision: 1}
			cur, isCommitted := committed[key]
			_, seen := store.Get(seenItem(key))
			switch {
			case isCommitted && cur == digest:
				continue
			case isCommitted, seen:
				// A different digest committed, or the record is gone after it was seen.
				_ = store.Delete(it)
				deleted++
			default:
				leftover++
				if b, ok := store.Get(it); ok {
					leftBytes += len(b)
				}
			}
		}
	}
	for _, kind := range []string{credentialKeyKind, providerKeyKind} {
		for _, it := range store.List(kind) {
			if _, isCommitted := committed[it]; isCommitted {
				continue
			}
			if _, seen := store.Get(seenItem(it)); seen {
				_ = store.Delete(it)
				_ = store.Delete(seenItem(it))
				deleted++
				continue
			}
			leftover++
			if b, ok := store.Get(it); ok {
				leftBytes += len(b)
			}
		}
	}
	for _, it := range store.List(dataSeenKind) {
		kind, id, _ := strings.Cut(it.ID, "/")
		key := nodeseal.Item{Kind: kind, ID: id, Revision: 1}
		if _, isCommitted := committed[key]; !isCommitted {
			if _, boxed := store.Get(key); !boxed {
				_ = store.Delete(it)
			}
		}
	}

	return deleted, leftover, leftBytes
}

// dataHandOverRefused ends this node's hand-over of digest after the cluster
// committed a refusal of its record. The caller's context may be gone by now,
// so the discard runs on its own bounded one. A discard that did not run keeps
// the journal entry for the sweep.
func (r *Runtime) dataHandOverRefused(key nodeseal.Item, digest [32]byte) {
	if r.reports == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := nodeseal.BoltStore{DB: r.reports}
	refuseJournal(store, key, digest, func(keyID string) bool { return r.discardData(ctx, key, digest, keyID, store) })
}

// refuseJournal runs discard for the journal entry of a refused hand-over and,
// when it ran, removes the entry; it reports whether the entry was discarded.
func refuseJournal(store nodeseal.BoltStore, key nodeseal.Item, digest [32]byte, discard func(keyID string) bool) bool {
	raw, ok := store.Get(journalItem(key, digest))
	if !ok {
		return false
	}
	var j dataJournal
	if json.Unmarshal(raw, &j) != nil || !discard(j.KeyID) {
		return false
	}
	_ = store.Delete(journalItem(key, digest))
	return true
}
