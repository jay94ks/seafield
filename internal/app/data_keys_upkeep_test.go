// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/storage"
)

func pruneStore(t *testing.T) nodeseal.BoltStore {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return nodeseal.BoltStore{DB: db}
}

func putData(t *testing.T, s nodeseal.BoltStore, key nodeseal.Item, payload []byte) [32]byte {
	t.Helper()
	d := sha256.Sum256(payload)
	if err := s.Put(key, []byte("box")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(payloadItem(key, d), payload); err != nil {
		t.Fatal(err)
	}
	return d
}

func has(s nodeseal.BoltStore, it nodeseal.Item) bool { _, ok := s.Get(it); return ok }

// An uncommitted write survives any number of sweeps (no timer, no mark), then
// commits and stays; it is only counted while it waits.
func TestUncommittedDataSurvivesSweeps(t *testing.T) {
	s := pruneStore(t)
	key := credentialKeyItem("c1")
	d := putData(t, s, key, []byte("sealed-1"))
	for i := 0; i < 3; i++ {
		del, left, bytes := pruneData(s, map[nodeseal.Item][32]byte{})
		if del != 0 || left != 2 || bytes == 0 {
			t.Fatalf("sweep %d: deleted %d left %d bytes %d", i, del, left, bytes)
		}
	}
	committed := map[nodeseal.Item][32]byte{key: d}
	if del, left, _ := pruneData(s, committed); del != 0 || left != 0 {
		t.Fatalf("the committed write was touched: %d %d", del, left)
	}
	if !has(s, key) || !has(s, payloadItem(key, d)) {
		t.Fatal("the committed write lost its key or payload")
	}
}

// A different digest committed for the same item removes the stale payload at
// once and keeps the committed one.
func TestDifferentDigestCommittedPrunes(t *testing.T) {
	s := pruneStore(t)
	key := credentialKeyItem("c1")
	old := putData(t, s, key, []byte("sealed-old"))
	cur := sha256.Sum256([]byte("sealed-new"))
	if err := s.Put(payloadItem(key, cur), []byte("sealed-new")); err != nil {
		t.Fatal(err)
	}
	del, _, _ := pruneData(s, map[nodeseal.Item][32]byte{key: cur})
	if del != 1 || has(s, payloadItem(key, old)) || !has(s, payloadItem(key, cur)) {
		t.Fatalf("deleted %d, old kept %v, current kept %v", del, has(s, payloadItem(key, old)), has(s, payloadItem(key, cur)))
	}
}

// An item seen committed and then gone is deleted with its payload, a provider
// key the same way; an item never seen committed is not.
func TestSeenThenGonePrunes(t *testing.T) {
	s := pruneStore(t)
	gone := credentialKeyItem("c1")
	keep := providerKeyItem([32]byte{9})
	dg := putData(t, s, gone, []byte("a"))
	dk := putData(t, s, keep, []byte("b"))
	if err := s.Put(seenItem(gone), []byte{1}); err != nil {
		t.Fatal(err)
	}
	del, left, _ := pruneData(s, map[nodeseal.Item][32]byte{})
	if del != 2 || left != 2 {
		t.Fatalf("deleted %d left %d", del, left)
	}
	if has(s, gone) || has(s, payloadItem(gone, dg)) || has(s, seenItem(gone)) {
		t.Fatal("the seen-then-gone item was kept")
	}
	if !has(s, keep) || !has(s, payloadItem(keep, dk)) {
		t.Fatal("an item never seen committed was deleted")
	}
}

func journalFor(t *testing.T, s nodeseal.BoltStore, key nodeseal.Item, digest [32]byte, root uint64) {
	t.Helper()
	j := dataJournal{Kind: key.Kind, ID: key.ID, Digest: hex.EncodeToString(digest[:]), KeyID: "", Root: root}
	raw, _ := json.Marshal(j)
	if err := s.Put(journalItem(key, digest), raw); err != nil {
		t.Fatal(err)
	}
}

// A discard for a digest the voter's own committed view names is refused, and
// only the node that did the hand-over may discard.
func TestDiscardForCommittedDigestIsRefused(t *testing.T) {
	s := pruneStore(t)
	key := credentialKeyItem("c1")
	d := putData(t, s, key, []byte("sealed"))
	writer, stranger := [32]byte{1}, [32]byte{2}
	if err := s.Put(writerItem(key, d), writer[:]); err != nil {
		t.Fatal(err)
	}
	dropped := 0
	drop := func() { dropped++ }
	q := dataDiscard{Item: key, Digest: d}
	committed := func(nodeseal.Item) ([32]byte, bool) { return d, true }
	if applyDiscard(s, committed, writer, q, drop) || dropped != 0 {
		t.Fatal("a discard for a committed digest ran")
	}
	none := func(nodeseal.Item) ([32]byte, bool) { return [32]byte{}, false }
	if applyDiscard(s, none, stranger, q, drop) || dropped != 0 {
		t.Fatal("a discard from a node that did not hand over ran")
	}
	if !applyDiscard(s, none, writer, q, drop) || dropped != 1 {
		t.Fatal("the writer's discard of an uncommitted digest was refused")
	}
}

// The writer's journal after a restart: a submitted write stays while nothing
// shows it dead, survives a late commit (its entry is dropped, the payload is
// not discarded), and is discarded once a different record committed or its
// revision has passed.
func TestWriterJournalAfterRestart(t *testing.T) {
	s := pruneStore(t)
	key := credentialKeyItem("c1")
	d := sha256.Sum256([]byte("sealed"))
	journalFor(t, s, key, d, journalUnknownRoot)
	var discarded [][32]byte
	discard := func(_ nodeseal.Item, dg [32]byte, _ string) { discarded = append(discarded, dg) }

	if left := sweepJournal(s, map[nodeseal.Item][32]byte{}, 50, discard); left != 1 || len(discarded) != 0 {
		t.Fatalf("an undecided write was judged: left %d discarded %d", left, len(discarded))
	}
	// A late commit: the entry goes, nothing is discarded.
	if left := sweepJournal(s, map[nodeseal.Item][32]byte{key: d}, 51, discard); left != 0 || len(discarded) != 0 {
		t.Fatalf("a late commit was discarded: left %d discarded %d", left, len(discarded))
	}
	// A different record committed: discarded.
	journalFor(t, s, key, d, journalUnknownRoot)
	other := sha256.Sum256([]byte("other"))
	if left := sweepJournal(s, map[nodeseal.Item][32]byte{key: other}, 52, discard); left != 0 || len(discarded) != 1 {
		t.Fatalf("a superseded write was kept: left %d discarded %d", left, len(discarded))
	}
	// A known proposal revision that has passed: discarded; not yet passed: kept.
	journalFor(t, s, key, d, 60)
	if left := sweepJournal(s, map[nodeseal.Item][32]byte{}, 60, discard); left != 1 {
		t.Fatal("a proposal that can still apply was discarded")
	}
	if left := sweepJournal(s, map[nodeseal.Item][32]byte{}, 61, discard); left != 0 || len(discarded) != 2 {
		t.Fatal("a proposal that can no longer apply was kept")
	}
}

// A refused hand-over ends at once (voters told, journal entry gone); nothing
// happens without an entry; a discard that did not run (the committed view names
// the digest, or the view is unreadable) keeps the entry for the sweep.
func TestRefusedHandOverIsDiscardedAtOnce(t *testing.T) {
	s := pruneStore(t)
	key := credentialKeyItem("c1")
	d := sha256.Sum256([]byte("sealed"))
	journalFor(t, s, key, d, journalUnknownRoot)
	if refuseJournal(s, key, d, func(string) bool { return false }) || !has(s, journalItem(key, d)) {
		t.Fatal("a discard that did not run removed the journal entry")
	}
	var told int
	if !refuseJournal(s, key, d, func(string) bool { told++; return true }) || told != 1 || has(s, journalItem(key, d)) {
		t.Fatal("a refused hand-over was not discarded", told)
	}
	if refuseJournal(s, key, d, func(string) bool { told++; return true }) || told != 1 {
		t.Fatal("a second refusal discarded again")
	}
}

// The writer's own drop follows the voters' rule: a digest the committed view
// names is never dropped.
func TestCommittedViewKeepsTheDigest(t *testing.T) {
	key := credentialKeyItem("c1")
	d := sha256.Sum256([]byte("sealed"))
	other := sha256.Sum256([]byte("other"))
	named := func(nodeseal.Item) ([32]byte, bool) { return d, true }
	if !namesDigest(named, key, d) {
		t.Fatal("a named digest was not kept")
	}
	if namesDigest(named, key, other) || namesDigest(func(nodeseal.Item) ([32]byte, bool) { return [32]byte{}, false }, key, d) {
		t.Fatal("a digest the view does not name was kept")
	}
}

// What Put does with a hand-over: only a definite end discards, and an attempt
// with an unknown outcome stops every discard after it, whatever came before.
func TestPutDiscardsOnlyAtADefiniteEnd(t *testing.T) {
	rec := credentials.BuiltinRecord{ID: "c1"}
	missing := func() (credentials.BuiltinRecord, bool, error) { return credentials.BuiltinRecord{}, false, nil }
	script := func(steps ...any) func() (state.Code, error) {
		return func() (state.Code, error) {
			st := steps[0]
			steps = steps[1:]
			if err, ok := st.(error); ok {
				return 0, err
			}
			return st.(state.Code), nil
		}
	}
	cases := []struct {
		name  string
		read  func() (credentials.BuiltinRecord, bool, error)
		steps []any
		ended int
	}{
		{"refused then unknown", missing, []any{state.ConditionFailed, errors.New("timeout")}, 0},
		{"refused then applied", missing, []any{state.ConditionFailed, state.Applied}, 0},
		{"refused three times", missing, []any{state.ConditionFailed, state.ConditionFailed, state.ConditionFailed}, 1},
		{"refused for good", missing, []any{state.Forbidden}, 1},
		{"unknown first", missing, []any{errors.New("leader change")}, 0},
		{"a different record is there", func() (credentials.BuiltinRecord, bool, error) {
			return credentials.BuiltinRecord{ID: "c1", Receipt: "other"}, true, nil
		}, nil, 1},
		{"the read fails", func() (credentials.BuiltinRecord, bool, error) {
			return credentials.BuiltinRecord{}, false, errors.New("read")
		}, nil, 0},
	}
	for _, c := range cases {
		ended := 0
		_ = putRecord(rec, c.read, script(c.steps...), func() { ended++ })
		if ended != c.ended {
			t.Fatalf("%s: the hand-over ended %d times, want %d", c.name, ended, c.ended)
		}
	}
}
