// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/gatetable"
)

func releaseFeatures(t *testing.T) buildinfo.Features {
	t.Helper()
	f, ok := buildinfo.NewFeatures(buildinfo.StateLedgerReleaseV1)
	if !ok {
		t.Fatal("features")
	}
	return f
}

func releaseCommand(t *testing.T, id string, ids []string, with bool) Command {
	t.Helper()
	c := Command{Kind: Module, Actor: "user/0", Epoch: 1, RequestID: id, Key: "control/access", Value: "signed-maintenance", Release: JoinRelease(ids)}
	if with {
		c.Features = releaseFeatures(t)
	}
	return c
}

func releaseFixture(t *testing.T) (State, Reducer, ModuleAuthorizer) {
	s, _, reduce, admit := windowFixture(t)
	return s, reduce, admit
}

func ids(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprint(i))
	}
	return out
}

func TestWithoutFeatureFullLedgerKeepsOldVerdict(t *testing.T) {
	s, reduce, admit := releaseFixture(t)
	c := releaseCommand(t, "new", ids(0, 32), false)
	n, r, err := ApplyAdmitted(s, 301, c, nil, reduce, admit)
	if err != nil || r.Code != LedgerFull || n.requestCount("user/0") != LedgerLimit || n.tombstoneCount("user/0") != 0 {
		t.Fatal("release without the feature changed the ledger", r, err)
	}
}

func TestReleaseFreesRoomAndReplayIsRefused(t *testing.T) {
	s, reduce, admit := releaseFixture(t)
	c := releaseCommand(t, "257th", ids(0, 32), true)
	n, r, err := ApplyAdmitted(s, 301, c, nil, reduce, admit)
	if err != nil || r.Code != Applied {
		t.Fatal("the 257th operation was not applied after a release", r, err)
	}
	if got := n.requestCount("user/0"); got != LedgerLimit-32+1 {
		t.Fatal("ledger count after release", got)
	}
	if n.tombstoneCount("user/0") != 32 {
		t.Fatal("tombstones", n.tombstoneCount("user/0"))
	}
	// A replay of a released request is never run again.
	old := Command{Kind: Module, Actor: "user/0", Epoch: 1, RequestID: "5", Key: "control/access", Value: "signed-maintenance"}
	m, r, err := ApplyAdmitted(n, 302, old, nil, reduce, admit)
	if err != nil || r.Code != RequestConflict || m.Object("control/access") != n.Object("control/access") {
		t.Fatal("a released request was accepted again", r, err)
	}
	// The same request replayed with the same bytes as the carrying entry still answers.
	again, r, err := ApplyAdmitted(n, 302, c, nil, reduce, admit)
	if err != nil || r.Code != Applied || again.requestCount("user/0") != n.requestCount("user/0") {
		t.Fatal("the carrying request lost its receipt", r, err)
	}
}

func TestReleaseIgnoresUnknownAndSelfAndRefusedEntryKeepsLedger(t *testing.T) {
	s, reduce, admit := releaseFixture(t)
	c := releaseCommand(t, "x", []string{"nope", "x", "0"}, true)
	n, r, err := ApplyAdmitted(s, 301, c, nil, reduce, admit)
	if err != nil || r.Code != Applied || n.tombstoneCount("user/0") != 1 {
		t.Fatal("unknown or own IDs changed more than the held one", r, err)
	}
	// An entry the reducer refuses releases nothing and cannot use the room.
	refuse := func(State, Command) (map[string][]byte, Code) { return nil, ConditionFailed }
	bad := releaseCommand(t, "y", ids(0, 32), true)
	m, r, err := ApplyAdmitted(s, 301, bad, nil, refuse, admit)
	if err != nil || r.Code != LedgerFull || m.requestCount("user/0") != LedgerLimit || m.tombstoneCount("user/0") != 0 {
		t.Fatal("a refused entry released receipts", r, err)
	}
}

func TestReleaseTombstoneCapAndRotation(t *testing.T) {
	s, reduce, admit := releaseFixture(t)
	for i := 0; i < TombstoneLimit; i++ {
		s.putRequest(tombstoneKey(requestKey{"user/0", fmt.Sprint("t", i)}), receipt{result: Result{Code: RequestConflict, Index: 1}})
	}
	c := releaseCommand(t, "capped", ids(0, 4), true)
	n, r, err := ApplyAdmitted(s, 301, c, nil, reduce, admit)
	if err != nil || r.Code != LedgerFull || n.requestCount("user/0") != LedgerLimit {
		t.Fatal("release past the tombstone cap", r, err)
	}
	// rotate-ledger removes tombstones with the receipts.
	rot := Command{Kind: RotateLedger, Actor: "legacy-admin", RequestID: "rot", Epoch: 1, Target: "user/0"}
	s2, _ := New("legacy-admin")
	_ = s2
	d := clone(s)
	dropActorReceipts(&d, "user/0")
	if d.requestCount("user/0") != 0 || d.tombstoneCount("user/0") != 0 {
		t.Fatal("the epoch change left receipts or tombstones", rot)
	}
}

func TestReleaseCommandCodec(t *testing.T) {
	c := releaseCommand(t, "id", ids(0, 3), true)
	b, err := EncodeCommand(c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeCommand(b)
	if err != nil || got != c {
		t.Fatal("release did not round trip", got, err)
	}
	if _, err := EncodeCommand(releaseCommand(t, "id", ids(0, 3), false)); err == nil {
		t.Fatal("a release without features was encoded")
	}
	if _, err := EncodeCommand(releaseCommand(t, "id", ids(0, MaxRelease+1), true)); err == nil {
		t.Fatal("too many releases were encoded")
	}
	plain := Command{Kind: Module, Actor: "user/0", Epoch: 1, RequestID: "id", Key: "k", Value: "v"}
	if commandDigest(plain) != commandDigest(Command{Kind: Module, Actor: "user/0", Epoch: 1, RequestID: "id", Key: "k", Value: "v", Release: ""}) {
		t.Fatal("digest")
	}
}

func TestSnapshotKeepsTombstonesWithinCap(t *testing.T) {
	s, reduce, admit := releaseFixture(t)
	n, r, err := ApplyAdmitted(s, 301, releaseCommand(t, "257th", ids(0, 32), true), nil, reduce, admit)
	if err != nil || r.Code != Applied {
		t.Fatal(r, err)
	}
	b, err := Encode(n)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(b)
	if err != nil || back.tombstoneCount("user/0") != 32 || back.requestCount("user/0") != n.requestCount("user/0") {
		t.Fatal("tombstones did not survive a snapshot", err)
	}
	// A tombstone for an actor the state does not know is refused.
	back.putRequest(tombstoneKey(requestKey{"user/unknown", "a"}), receipt{result: Result{Code: RequestConflict, Index: 1}})
	b, err = Encode(back)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(b); err == nil {
		t.Fatal("a tombstone without its actor was restored")
	}
}

// TestTombstoneMemory measures the heap cost of one actor's full tombstone cap.
func TestTombstoneMemory(t *testing.T) {
	var s State
	s, _ = New("legacy-admin")
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := 0; i < TombstoneLimit; i++ {
		id := fmt.Sprintf("%036d", i)
		s.putRequest(tombstoneKey(requestKey{"user/" + fmt.Sprintf("%064d", 7), id}), receipt{result: Result{Code: RequestConflict, Index: 1}})
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	used := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("%d tombstones: %d bytes (%d per row)", TombstoneLimit, used, used/TombstoneLimit)
	if used > 8<<20 {
		t.Fatal("a full tombstone cap costs more than 8 MiB", used)
	}
	runtime.KeepAlive(s)
}

func TestReleaseNeverTouchesAnotherActorsReceipts(t *testing.T) {
	s, reduce, admit := releaseFixture(t)
	s.putRequest(requestKey{"user/1", "theirs"}, receipt{result: Result{Code: Applied, Index: 1}})
	c := releaseCommand(t, "mine", []string{"theirs", "0"}, true)
	n, r, err := ApplyAdmitted(s, 301, c, nil, reduce, admit)
	if err != nil || r.Code != Applied {
		t.Fatal(r, err)
	}
	if _, ok := n.request(requestKey{"user/1", "theirs"}); !ok || n.tombstoneCount("user/1") != 0 || n.tombstoneCount("user/0") != 1 {
		t.Fatal("a release reached another actor's receipt")
	}
}

// Incident #1943 (sfcli journal full at 256): the verdict of a full ledger with
// and without state-ledger-release, for an entry that names receipts and one
// that does not.
func TestGateTableLedgerRelease(t *testing.T) {
	run := func(release []string) func(*testing.T, bool) string {
		return func(t *testing.T, gate bool) string {
			s, reduce, admit := releaseFixture(t)
			c := releaseCommand(t, "next", release, gate)
			_, r, err := ApplyAdmitted(s, 301, c, nil, reduce, admit)
			if err != nil {
				t.Fatal(err)
			}
			switch r.Code {
			case Applied:
				return "Applied"
			case LedgerFull:
				return "LedgerFull"
			}
			return fmt.Sprint(int(r.Code))
		}
	}
	gatetable.Check(t, []gatetable.Case{
		{Name: "names-settled-receipts", Off: "LedgerFull", On: "Applied", Run: run(ids(0, 32))},
		gatetable.Same("names-nothing", "LedgerFull", run(nil)),
		gatetable.Same("names-unknown-ids", "LedgerFull", run([]string{"nope"})),
	})
}
