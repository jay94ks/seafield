// SPDX-License-Identifier: Apache-2.0

// Package live holds the cluster's live coordination data: what is held or
// locked right now. It is not Raft state (Jay, 2026-12-13: creating and
// destroying a resource is Raft; locking, unlocking and progress are live).
// See /mnt/project-files/next-version/cluster-lock.md.
//
// Every voter keeps the same hold table. A grant goes through the leader,
// which confirms it only after a majority of voters stored it, so a new
// leader that merges a majority's tables knows every confirmed hold.
//
// Terms are fenced like Raft votes: a voter that answered a term's Prepare
// promises not to accept entries of an older term, so a deposed leader cannot
// get a majority to confirm a grant once a newer leader has merged a majority.
//
// A hold transfer (an atomic move from one holder to another under one
// fence) is not here; it comes with PR 6, its first user.
package live

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

var (
	// ErrHeld: another holder has the resource.
	ErrHeld = errors.New("live: the resource is held")
	// ErrNoQuorum: a majority of voters did not store the change; it is not
	// confirmed, and the requester releases and asks again.
	ErrNoQuorum = errors.New("live: a majority of voters did not answer")
	// ErrNotReady: this leader has not merged a majority's tables yet.
	ErrNotReady = errors.New("live: the hold table is not merged yet")
	// ErrNotHolder: a release by someone who does not hold the resource.
	ErrNotHolder = errors.New("live: not the holder")
)

// Hold is one resource's entry. A zero Holder means free. Entries are ordered
// by (Term, Seq); the higher one wins on every voter and in every merge.
// Revision is the fence: the revision of the guarded Raft record the holder
// read when it was granted.
type Hold struct {
	Resource string
	Holder   [32]byte
	Term     uint64
	Seq      uint64
	Revision uint64
}

// Free reports whether h is a release.
func (h Hold) Free() bool { return h.Holder == ([32]byte{}) }

// newer reports whether a wins over b.
func newer(a, b Hold) bool { return a.Term > b.Term || a.Term == b.Term && a.Seq > b.Seq }

// maxFree bounds the free entries a table keeps (the oldest are dropped). A
// free entry only protects against a stale hold resurfacing from a voter that
// missed the release; the number of resources is small.
const maxFree = 4096

// Table is one voter's hold table.
type Table struct {
	mu       sync.Mutex
	holds    map[string]Hold
	promised uint64 // the highest term this voter promised to follow
	persist  func(uint64) error
	// keptPath is the file the entries under keptPrefix survive a restart in.
	keptPath, keptPrefix string
}

// Keep makes the entries whose resource starts with prefix survive a restart:
// it loads them from the file at path, and from then on a changed one is
// written and synced before it is answered as stored. All other entries live
// in memory only.
func (t *Table) Keep(path, prefix string) error {
	var kept []Hold
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &kept)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, h := range kept {
		if t.holds == nil {
			t.holds = map[string]Hold{}
		}
		if old, ok := t.holds[h.Resource]; !ok || newer(h, old) {
			t.holds[h.Resource] = h
		}
	}
	t.keptPath, t.keptPrefix = path, prefix
	return nil
}

// writeKeptLocked writes the kept entries. t.mu is held.
func (t *Table) writeKeptLocked() error {
	var kept []Hold
	for _, h := range t.holds {
		if strings.HasPrefix(h.Resource, t.keptPrefix) {
			kept = append(kept, h)
		}
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	return writeSynced(t.keptPath, raw)
}

// PersistPromises keeps the promised term in the file at path: it loads the
// file (and floor, e.g. Raft's stored term) as the starting promise, and from
// then on a promise is written and synced before it is answered, so a voter
// that restarts cannot forget it. One tiny write per term.
func (t *Table) PersistPromises(path string, floor uint64) error {
	var stored uint64
	if raw, err := os.ReadFile(path); err == nil && len(raw) == 8 {
		stored = binary.BigEndian.Uint64(raw)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.promised = max(t.promised, stored, floor)
	t.persist = func(term uint64) error { return writePromise(path, term) }
	return nil
}

func writePromise(path string, term uint64) error {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], term)
	return writeSynced(path, raw[:])
}

// writeSynced replaces the file at path through a synced temporary one.
func writeSynced(path string, raw []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err == nil {
		if d, derr := os.Open(filepath.Dir(path)); derr == nil {
			err = d.Sync()
			d.Close()
		}
	}
	return err
}

// raiseLocked raises the promise to term, persisting it first. t.mu is held.
func (t *Table) raiseLocked(term uint64) bool {
	if term == t.promised {
		return true
	}
	if t.persist != nil && t.persist(term) != nil {
		return false
	}
	t.promised = term
	return true
}

// Promise records that a leader of term is preparing and reports whether the
// promise holds (false when a newer term was promised already). Afterwards
// Accept refuses entries of older terms.
func (t *Table) Promise(term uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if term < t.promised {
		return false
	}
	return t.raiseLocked(term)
}

// Accept is the voter's answer to a leader's entry: it stores h like Store
// unless h's term is older than a promised one.
func (t *Table) Accept(h Hold) bool {
	t.mu.Lock()
	if h.Term < t.promised {
		t.mu.Unlock()
		return false
	}
	ok := t.raiseLocked(h.Term)
	t.mu.Unlock()
	return ok && t.Store(h)
}

// Get returns the entry of resource.
func (t *Table) Get(resource string) (Hold, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.holds[resource]
	return h, ok
}

// Store keeps h when it is newer than the entry of its resource and reports
// whether the table now has h or something newer (the voter's "stored" answer).
func (t *Table) Store(h Hold) bool {
	if h.Resource == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.holds == nil {
		t.holds = map[string]Hold{}
	}
	old, had := t.holds[h.Resource]
	if had && !newer(h, old) {
		return old == h // a newer entry means this sender is behind: not an ack
	}
	t.holds[h.Resource] = h
	if t.keptPath != "" && strings.HasPrefix(h.Resource, t.keptPrefix) && t.writeKeptLocked() != nil {
		if had {
			t.holds[h.Resource] = old
		} else {
			delete(t.holds, h.Resource)
		}
		return false
	}
	t.pruneLocked()
	return true
}

func (t *Table) pruneLocked() {
	var free []Hold
	for _, h := range t.holds {
		if h.Free() {
			free = append(free, h)
		}
	}
	if len(free) <= maxFree {
		return
	}
	slices.SortFunc(free, func(a, b Hold) int {
		if newer(a, b) {
			return 1
		}
		return -1
	})
	for _, h := range free[:len(free)-maxFree] {
		delete(t.holds, h.Resource)
	}
}

// Snapshot returns every entry, sorted by resource.
func (t *Table) Snapshot() []Hold {
	t.mu.Lock()
	out := make([]Hold, 0, len(t.holds))
	for _, h := range t.holds {
		out = append(out, h)
	}
	t.mu.Unlock()
	slices.SortFunc(out, func(a, b Hold) int {
		switch {
		case a.Resource < b.Resource:
			return -1
		case a.Resource > b.Resource:
			return 1
		}
		return 0
	})
	return out
}

// Merge stores every entry of others (the newest per resource wins) and
// returns the highest Seq it has seen.
func (t *Table) Merge(others ...[]Hold) uint64 {
	var top uint64
	for _, list := range others {
		for _, h := range list {
			t.Store(h)
		}
	}
	for _, h := range t.Snapshot() {
		top = max(top, h.Seq)
	}
	return top
}

// HeldBy lists the resources holder holds.
func (t *Table) HeldBy(holder [32]byte) []Hold {
	var out []Hold
	for _, h := range t.Snapshot() {
		if h.Holder == holder && !h.Free() {
			out = append(out, h)
		}
	}
	return out
}

// Voters is the leader's view of the voters it replicates to.
type Voters interface {
	// Count is the number of voters, this node included.
	Count() int
	// Store asks every other voter to store h and returns how many of them
	// answered "stored" (this node's own copy is counted by the leader).
	Store(ctx context.Context, h Hold) int
	// Tables returns the tables of the other voters that answered; each of
	// them promised term first (a voter that promised a newer term does not
	// answer).
	Tables(ctx context.Context, term uint64) [][]Hold
}

// Leader runs grants on the leader node. It is created per term.
type Leader struct {
	Table  *Table
	Voters Voters
	Term   uint64
	// Lost reports that a held entry may be taken away from its holder. It
	// gets the whole Hold, because when that is so depends on the resource.
	Lost func(Hold) bool
	// Same reports that two keys are one holder (a server that changed its
	// key); nil means only equal keys are.
	Same func(held, asking [32]byte) bool

	mu    sync.Mutex
	ready bool
	seq   uint64
}

func majority(n int) int { return n/2 + 1 }

// Prepare merges the tables of a majority of voters into the leader's own,
// so every confirmed hold is known (lost holders are freed by FreeLost). It
// waits for nothing but the answers: with a majority connected it is one
// round trip.
func (l *Leader) Prepare(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.Table.Promise(l.Term) {
		return ErrNoQuorum // a newer leader exists
	}
	others := l.Voters.Tables(ctx, l.Term)
	if 1+len(others) < majority(l.Voters.Count()) {
		return ErrNoQuorum
	}
	l.seq = max(l.seq, l.Table.Merge(others...))
	l.ready = true
	return nil
}

// Ready reports whether Prepare has succeeded for this term.
func (l *Leader) Ready() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ready
}

func (l *Leader) commit(ctx context.Context, h Hold, previous Hold, had bool) error {
	if !l.Table.Accept(h) {
		return ErrNoQuorum // deposed: a newer term was promised here
	}
	acks := 1 + l.Voters.Store(ctx, h)
	if acks >= majority(l.Voters.Count()) {
		return nil
	}
	// Not confirmed. Undo the local copy with a newer free entry; voters
	// that stored h meanwhile get it on the next merge or release.
	l.seq++
	undo := Hold{Resource: h.Resource, Term: l.Term, Seq: l.seq}
	if had && !previous.Free() {
		undo = previous
		undo.Term, undo.Seq = l.Term, l.seq
	}
	l.Table.Store(undo)
	l.Voters.Store(ctx, undo)
	return ErrNoQuorum
}

// Grant gives resource to holder under the fence revision. The same holder
// asking again gets its hold back (a newer revision renews the fence); another
// holder gets ErrHeld unless the first one is lost.
func (l *Leader) Grant(ctx context.Context, resource string, holder [32]byte, revision uint64) (Hold, error) {
	if resource == "" || holder == ([32]byte{}) {
		return Hold{}, ErrHeld
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ready {
		return Hold{}, ErrNotReady
	}
	old, had := l.Table.Get(resource)
	if had && !old.Free() {
		if old.Holder == holder && old.Revision >= revision {
			return old, nil
		}
		if old.Holder != holder && (l.Lost == nil || !l.Lost(old)) {
			return Hold{}, ErrHeld
		}
	}
	l.seq++
	h := Hold{Resource: resource, Holder: holder, Term: l.Term, Seq: l.seq, Revision: revision}
	if err := l.commit(ctx, h, old, had); err != nil {
		return Hold{}, err
	}
	return h, nil
}

// Take is Grant for a holder that started again: it always gets an entry newer
// than any it had, so what the old process did can be told apart.
func (l *Leader) Take(ctx context.Context, resource string, holder [32]byte) (Hold, error) {
	if resource == "" || holder == ([32]byte{}) {
		return Hold{}, ErrHeld
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ready {
		return Hold{}, ErrNotReady
	}
	old, had := l.Table.Get(resource)
	if had && !old.Free() && old.Holder != holder && (l.Same == nil || !l.Same(old.Holder, holder)) && (l.Lost == nil || !l.Lost(old)) {
		return old, ErrHeld
	}
	l.seq++
	h := Hold{Resource: resource, Holder: holder, Term: l.Term, Seq: l.seq}
	if err := l.commit(ctx, h, old, had); err != nil {
		return Hold{}, err
	}
	return h, nil
}

// Release frees resource, which holder must hold (an already free resource is
// released; the requester of an unconfirmed grant calls this).
func (l *Leader) Release(ctx context.Context, resource string, holder [32]byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ready {
		return ErrNotReady
	}
	old, had := l.Table.Get(resource)
	if !had || old.Free() {
		return nil
	}
	if old.Holder != holder && (l.Lost == nil || !l.Lost(old)) {
		return ErrNotHolder
	}
	l.seq++
	return l.commit(ctx, Hold{Resource: resource, Term: l.Term, Seq: l.seq}, old, had)
}

// ReleaseNumber is Release of the entry (term, seq) only: a release that
// comes late does not free what was granted since.
func (l *Leader) ReleaseNumber(ctx context.Context, resource string, holder [32]byte, term, seq uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ready {
		return ErrNotReady
	}
	old, had := l.Table.Get(resource)
	if !had || old.Free() || old.Term != term || old.Seq != seq {
		return nil
	}
	if old.Holder != holder && (l.Same == nil || !l.Same(old.Holder, holder)) {
		return ErrNotHolder
	}
	l.seq++
	return l.commit(ctx, Hold{Resource: resource, Term: l.Term, Seq: l.seq}, old, had)
}

// FreeLost frees every hold whose holder is lost and returns how many.
func (l *Leader) FreeLost(ctx context.Context) int {
	if l.Lost == nil {
		return 0
	}
	n := 0
	for _, h := range l.Table.Snapshot() {
		if !h.Free() && l.Lost(h) && l.Release(ctx, h.Resource, h.Holder) == nil {
			n++
		}
	}
	return n
}
