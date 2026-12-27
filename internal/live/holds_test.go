// SPDX-License-Identifier: Apache-2.0

package live

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

type fakeVoter struct {
	table *Table
	down  bool
}

// fakeVoters is the other voters of one leader.
type fakeVoters struct {
	n      int // voters including the leader
	others []*fakeVoter
	mu     sync.Mutex
}

func (f *fakeVoters) Count() int { return f.n }
func (f *fakeVoters) Store(_ context.Context, h Hold) int {
	acks := 0
	for _, v := range f.others {
		if !v.down && v.table.Accept(h) {
			acks++
		}
	}
	return acks
}
func (f *fakeVoters) Tables(_ context.Context, term uint64) [][]Hold {
	var out [][]Hold
	for _, v := range f.others {
		if !v.down && v.table.Promise(term) {
			out = append(out, v.table.Snapshot())
		}
	}
	return out
}

func cluster(n int) (*Table, *fakeVoters) {
	f := &fakeVoters{n: n}
	for i := 1; i < n; i++ {
		f.others = append(f.others, &fakeVoter{table: &Table{}})
	}
	return &Table{}, f
}

func key(b byte) [32]byte { return [32]byte{b} }

func leader(t *testing.T, table *Table, v Voters, term uint64) *Leader {
	t.Helper()
	l := &Leader{Table: table, Voters: v, Term: term}
	if err := l.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestGrantNeedsAMajorityAndOneHolder(t *testing.T) {
	ctx := context.Background()
	table, voters := cluster(3)
	l := leader(t, table, voters, 1)
	h, err := l.Grant(ctx, "volume/a", key(1), 7)
	if err != nil || h.Holder != key(1) || h.Revision != 7 {
		t.Fatal("first grant", h, err)
	}
	if _, err = l.Grant(ctx, "volume/a", key(2), 7); !errors.Is(err, ErrHeld) {
		t.Fatal("a second holder won the same resource", err)
	}
	if again, err := l.Grant(ctx, "volume/a", key(1), 7); err != nil || again != h {
		t.Fatal("the holder asking again must get its hold", again, err)
	}
	// Both other voters have it.
	for i, v := range voters.others {
		if got, ok := v.table.Get("volume/a"); !ok || got != h {
			t.Fatal("voter", i, "does not hold the entry")
		}
	}
	if err = l.Release(ctx, "volume/a", key(2)); !errors.Is(err, ErrNotHolder) {
		t.Fatal("release by a stranger", err)
	}
	if err = l.Release(ctx, "volume/a", key(1)); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Grant(ctx, "volume/a", key(2), 8); err != nil {
		t.Fatal("grant after release", err)
	}
}

func TestOneVoterDownStillGrantsTwoDownDoNot(t *testing.T) {
	ctx := context.Background()
	table, voters := cluster(3)
	l := leader(t, table, voters, 1)
	voters.others[0].down = true
	if _, err := l.Grant(ctx, "addr/1", key(1), 1); err != nil {
		t.Fatal("a majority (leader + one voter) must grant", err)
	}
	voters.others[1].down = true
	if _, err := l.Grant(ctx, "addr/2", key(1), 1); !errors.Is(err, ErrNoQuorum) {
		t.Fatal("no majority, yet granted", err)
	}
	// The unconfirmed grant left no hold on the leader.
	if h, ok := table.Get("addr/2"); ok && !h.Free() {
		t.Fatal("an unconfirmed grant is still held", h)
	}
}

// The leader stores a grant on one voter, confirms nothing and dies. The new
// leader merges a majority: it either sees the hold (and keeps it) or does
// not; it can never confirm the same resource to two holders.
func TestNewLeaderNeverConfirmsTheSameHoldTwice(t *testing.T) {
	ctx := context.Background()
	table, voters := cluster(3)
	old := leader(t, table, voters, 1)
	h, err := old.Grant(ctx, "net/x", key(1), 3)
	if err != nil {
		t.Fatal(err)
	}
	// New leader is voter 0; the old leader is gone. Its table is voter 0's.
	newTable := voters.others[0].table
	nv := &fakeVoters{n: 3, others: []*fakeVoter{{table: voters.others[1].table}, {table: &Table{}, down: true}}}
	l2 := leader(t, newTable, nv, 2)
	if got, ok := newTable.Get("net/x"); !ok || got != h {
		t.Fatal("the confirmed hold was lost across the leader change", got)
	}
	if _, err = l2.Grant(ctx, "net/x", key(2), 3); !errors.Is(err, ErrHeld) {
		t.Fatal("the new leader re-granted a confirmed hold", err)
	}
	// A grant by the old leader (older term) is not stored once the newer term wrote the resource.
	if _, err = l2.Grant(ctx, "net/y", key(2), 1); err != nil {
		t.Fatal(err)
	}
	stale := Hold{Resource: "net/y", Holder: key(3), Term: 1, Seq: 99}
	if voters.others[1].table.Store(stale) {
		t.Fatal("a stale-term entry was acknowledged")
	}
	if got, _ := voters.others[1].table.Get("net/y"); got.Holder != key(2) {
		t.Fatal("a stale-term entry replaced the newer one", got)
	}
}

func TestPrepareNeedsAMajority(t *testing.T) {
	table, voters := cluster(3)
	voters.others[0].down, voters.others[1].down = true, true
	l := &Leader{Table: table, Voters: voters, Term: 1}
	if err := l.Prepare(context.Background()); !errors.Is(err, ErrNoQuorum) {
		t.Fatal("prepared without a majority", err)
	}
	if _, err := l.Grant(context.Background(), "r", key(1), 1); !errors.Is(err, ErrNotReady) {
		t.Fatal("granted before prepare", err)
	}
}

func TestLostHolderIsFreedAndMergeKeepsTheNewest(t *testing.T) {
	ctx := context.Background()
	table, voters := cluster(3)
	lost := map[[32]byte]bool{}
	l := &Leader{Table: table, Voters: voters, Term: 1, Lost: func(h Hold) bool { return lost[h.Holder] }}
	if err := l.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Grant(ctx, "vol/1", key(1), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Grant(ctx, "vol/1", key(2), 1); !errors.Is(err, ErrHeld) {
		t.Fatal(err)
	}
	lost[key(1)] = true
	if n := l.FreeLost(ctx); n != 1 {
		t.Fatal("freed", n)
	}
	if h, err := l.Grant(ctx, "vol/1", key(2), 2); err != nil || h.Holder != key(2) {
		t.Fatal("a lost holder's resource was not available", h, err)
	}
	// A stale hold on a lagging voter loses to the newer free/held entries.
	lagging := &Table{}
	lagging.Store(Hold{Resource: "vol/1", Holder: key(1), Term: 1, Seq: 1})
	lagging.Merge(table.Snapshot())
	if got, _ := lagging.Get("vol/1"); got.Holder != key(2) {
		t.Fatal("merge kept the stale hold", got)
	}
	if held := table.HeldBy(key(2)); len(held) != 1 {
		t.Fatal("HeldBy", held)
	}
}

// A deposed leader that does not know it lost cannot confirm a grant once the
// new term's Prepare reached a majority.
func TestDeposedLeaderCannotGrant(t *testing.T) {
	ctx := context.Background()
	table, voters := cluster(3)
	old := &Leader{Table: table, Voters: voters, Term: 1}
	if err := old.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	// A new leader of term 2 (its own table) prepares against the same voters.
	newTable := &Table{}
	newVoters := &fakeVoters{n: 3, others: voters.others}
	next := &Leader{Table: newTable, Voters: newVoters, Term: 2}
	if err := next.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Grant(ctx, "net/x", key(1), 1); !errors.Is(err, ErrNoQuorum) {
		t.Fatalf("deposed leader grant: %v", err)
	}
	if _, err := next.Grant(ctx, "net/x", key(2), 1); err != nil {
		t.Fatal(err)
	}
}

// A voter that promised a term and restarted still refuses older terms.
func TestPromiseSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "promise")
	var v Table
	if err := v.PersistPromises(path, 0); err != nil {
		t.Fatal(err)
	}
	if !v.Promise(5) {
		t.Fatal("promise 5")
	}
	var restarted Table
	if err := restarted.PersistPromises(path, 0); err != nil {
		t.Fatal(err)
	}
	if restarted.Accept(Hold{Resource: "net/x", Holder: key(1), Term: 4, Seq: 1}) {
		t.Fatal("old-term entry accepted after restart")
	}
	if !restarted.Accept(Hold{Resource: "net/x", Holder: key(1), Term: 5, Seq: 1}) {
		t.Fatal("current-term entry refused")
	}
	var floor Table
	if err := floor.PersistPromises(filepath.Join(t.TempDir(), "p"), 9); err != nil || floor.Promise(8) {
		t.Fatal("raft term is the floor")
	}
}

// Take gives the same holder a newer entry and no other holder a held one
// that is not lost.
func TestTake(t *testing.T) {
	l := &Leader{Table: &Table{}, Voters: &fakeVoters{}, Term: 1, Lost: func(Hold) bool { return false }}
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	first, err := l.Take(t.Context(), "web/writer", key(1))
	if err != nil {
		t.Fatal(err)
	}
	again, err := l.Take(t.Context(), "web/writer", key(1))
	if err != nil || !newer(again, first) {
		t.Fatal(first, again, err)
	}
	if got, err := l.Take(t.Context(), "web/writer", key(2)); err != ErrHeld || got != again {
		t.Fatal(got, err)
	}
}

// A server that changed its key still holds what its old key took, and a late
// release of an earlier number frees nothing.
func TestSameHolderAndReleaseNumber(t *testing.T) {
	l := &Leader{Table: &Table{}, Voters: &fakeVoters{}, Term: 1,
		Lost: func(Hold) bool { return false },
		Same: func(a, b [32]byte) bool { return a == key(1) && b == key(9) }}
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	first, err := l.Take(t.Context(), "web/writer", key(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Take(t.Context(), "web/writer", key(2)); err != ErrHeld {
		t.Fatal(err)
	}
	next, err := l.Take(t.Context(), "web/writer", key(9))
	if err != nil || !newer(next, first) {
		t.Fatal(next, err)
	}
	if err := l.ReleaseNumber(t.Context(), "web/writer", key(9), first.Term, first.Seq); err != nil {
		t.Fatal(err)
	}
	if h, _ := l.Table.Get("web/writer"); h != next {
		t.Fatal("a late release freed the new hold", h)
	}
	if err := l.ReleaseNumber(t.Context(), "web/writer", key(9), next.Term, next.Seq); err != nil {
		t.Fatal(err)
	}
	if h, _ := l.Table.Get("web/writer"); !h.Free() {
		t.Fatal(h)
	}
}

// A kept entry outlives a restart of every voter: another holder is still
// refused and the holder keeps its number.
func TestKeptOverRestarts(t *testing.T) {
	dir := t.TempDir()
	table := func(n int) *Table {
		tb := &Table{}
		if err := tb.Keep(filepath.Join(dir, strconv.Itoa(n)), "web/"); err != nil {
			t.Fatal(err)
		}
		return tb
	}
	voters := &fakeVoters{n: 3, others: []*fakeVoter{{table: table(1)}, {table: table(2)}}}
	l := &Leader{Table: table(0), Voters: voters, Term: 1}
	if err := l.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	held, err := l.Take(t.Context(), "web/writer", key(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Grant(t.Context(), "vol/1", key(1), 1); err != nil {
		t.Fatal(err)
	}
	voters.others[0].table, voters.others[1].table = table(1), table(2)
	next := &Leader{Table: table(0), Voters: voters, Term: 2}
	if err := next.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := next.Take(t.Context(), "web/writer", key(2)); err != ErrHeld || got != held {
		t.Fatal(got, err)
	}
}
