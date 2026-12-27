// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub/logtest"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func syncBody(t *testing.T, items ...ingress.BackendReport) []byte {
	t.Helper()
	raw, err := json.Marshal(syncRequest{Schema: 1, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func syncReply(t *testing.T, raw []byte) syncAnswer {
	t.Helper()
	var a syncAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// The gateway answers every item with what its pool did, and says what it
// holds of that owner so the owner can compare it with what it meant to send.
func TestBackendSyncAnswersEachItemAndSaysWhatIsHeld(t *testing.T) {
	var pool ingress.LivePool
	owner := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	one := ingress.BackendReport{Key: "k", Service: "s", Task: "a", Generation: 1, Epoch: 1, Seq: 1}
	bad := ingress.BackendReport{Key: "k", Service: "s", Generation: 1, Epoch: 1, Seq: 2} // no task
	raw, err := answerBackendSync(&pool, &syncStaging{}, true, owner, syncBody(t, one, bad))
	if err != nil {
		t.Fatal(err)
	}
	a := syncReply(t, raw)
	if len(a.Results) != 2 || a.Results[0].Verdict != ingress.Parked || a.Results[1].Verdict != ingress.Refused || a.Results[1].Reason == "" {
		t.Fatalf("answers %+v", a.Results)
	}
	one.Owner = owner.Key
	if a.Count != 1 || a.Held != ingress.Digest([]ingress.BackendReport{one}) {
		t.Fatalf("held %d %x", a.Count, a.Held)
	}
	// The same item again is stale, and the held set is unchanged.
	raw, err = answerBackendSync(&pool, &syncStaging{}, true, owner, syncBody(t, one))
	if err != nil || syncReply(t, raw).Results[0].Verdict != ingress.Stale {
		t.Fatalf("a repeated report: %v %s", err, raw)
	}
}

// A node whose cluster has not turned the feature on, a sender that is not a
// member, and a body that is not understood are refused, once per reason.
func TestBackendSyncRefusesWhatItMustNotAnswer(t *testing.T) {
	log := logtest.Start(t)
	var pool ingress.LivePool
	member := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	item := ingress.BackendReport{Key: "k", Service: "s", Task: "a", Generation: 1, Epoch: 1, Seq: 1}
	for name, c := range map[string]struct {
		active bool
		peer   sfcp.Peer
		body   []byte
	}{
		"feature off": {false, member, syncBody(t, item)},
		"non member":  {true, sfcp.Peer{Key: sfcp.Identity{5}}, syncBody(t, item)},
		"bad body":    {true, member, []byte("{")},
		"no items":    {true, member, syncBody(t)},
	} {
		if _, err := answerBackendSync(&pool, &syncStaging{}, c.active, c.peer, c.body); err == nil {
			t.Fatalf("%s: answered", name)
		}
	}
	log.Once("the cluster has not turned live backends on")
	if _, n := pool.Held([32]byte(member.Key)); n != 0 {
		t.Fatal("a refused request stored a report")
	}
}

// Accepted, stale and superseded end the owner's sending. A parked report is offered
// again (the gateway drops one that Raft's order does not list), and a refusal
// is offered again with its reason.
func TestOwnerKeepsAParkedReportPending(t *testing.T) {
	for verdict, want := range map[ingress.Verdict]string{ingress.Accepted: "", ingress.Stale: "", ingress.Parked: errReportParked.Error(), ingress.Refused: "the gateway refused the report: pool full", "odd": `the gateway's verdict "odd" is not understood`} {
		err := verdictError(syncResult{Verdict: verdict, Reason: "pool full"})
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Fatalf("%s: %q, want %q", verdict, got, want)
		}
	}
	if !errors.Is(verdictError(syncResult{Verdict: ingress.Parked}), errReportParked) {
		t.Fatal("a parked report is not recognised")
	}
}

func snapBody(t *testing.T, id uint64, page, pages int, digest [32]byte, items ...ingress.BackendReport) []byte {
	t.Helper()
	raw, err := json.Marshal(syncRequest{Schema: 1, Items: items, Snapshot: &syncSnapshot{ID: id, Page: page, Pages: pages, Digest: digest, BaseEpoch: 1, BaseSeq: 3}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSyncStagingAssemblesPagesAndExpires(t *testing.T) {
	var s syncStaging
	owner := [32]byte{1}
	now := time.Now()
	a := ingress.BackendReport{Key: "a", Task: "t", Generation: 1}
	b := ingress.BackendReport{Key: "b", Task: "t", Generation: 1}
	if _, ok := s.add(owner, syncSnapshot{ID: 1, Page: 1, Pages: 2}, []ingress.BackendReport{b}, now); ok {
		t.Fatal("complete with one page of two")
	}
	all, ok := s.add(owner, syncSnapshot{ID: 1, Page: 0, Pages: 2}, []ingress.BackendReport{a}, now)
	if !ok || len(all) != 2 || all[0].Key != "a" || all[1].Key != "b" {
		t.Fatalf("pages not assembled in order: %v %v", ok, all)
	}
	// A page of an older snapshot never joins a newer one; a stale stage expires.
	s.add(owner, syncSnapshot{ID: 2, Page: 0, Pages: 2}, []ingress.BackendReport{a}, now)
	if _, ok := s.add(owner, syncSnapshot{ID: 3, Page: 1, Pages: 2}, []ingress.BackendReport{b}, now); ok {
		t.Fatal("a page of snapshot 3 completed snapshot 2")
	}
	s.add(owner, syncSnapshot{ID: 4, Page: 0, Pages: 2}, []ingress.BackendReport{a}, now)
	if _, ok := s.add(owner, syncSnapshot{ID: 4, Page: 1, Pages: 2}, []ingress.BackendReport{b}, now.Add(2*snapshotStageLife)); ok {
		t.Fatal("an expired stage was completed")
	}
}

// Partial pages leave the pool alone; the last page replaces the owner's set.
func TestBackendSyncSnapshotAppliesOnTheLastPageOnly(t *testing.T) {
	var pool ingress.LivePool
	staged := &syncStaging{}
	owner := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	old := ingress.BackendReport{Key: "k", Service: "s", Task: "old", Generation: 1, Epoch: 1, Seq: 1}
	if _, err := answerBackendSync(&pool, staged, true, owner, syncBody(t, old)); err != nil {
		t.Fatal(err)
	}
	_, before := pool.Held(owner.Key)
	n1 := ingress.BackendReport{Key: "k", Service: "s", Task: "n1", Generation: 2, Epoch: 1, Seq: 2}
	n2 := ingress.BackendReport{Key: "k", Service: "s", Task: "n2", Generation: 2, Epoch: 1, Seq: 3}
	want := ingress.Digest([]ingress.BackendReport{n1, n2})
	raw, err := answerBackendSync(&pool, staged, true, owner, snapBody(t, 9, 0, 2, want, n1))
	if err != nil {
		t.Fatal(err)
	}
	if a := syncReply(t, raw); a.Applied || a.Count != before {
		t.Fatalf("a partial snapshot changed the pool: %+v (held before %d)", a, before)
	}
	raw, err = answerBackendSync(&pool, staged, true, owner, snapBody(t, 9, 1, 2, want, n2))
	if err != nil {
		t.Fatal(err)
	}
	a := syncReply(t, raw)
	if !a.Applied || a.Dropped < 1 {
		t.Fatalf("the last page did not apply the snapshot: %+v", a)
	}
}

func TestBackendSyncSnapshotRefusesPagesOutsideTheBound(t *testing.T) {
	var pool ingress.LivePool
	owner := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	for _, c := range []struct{ page, pages int }{{0, 0}, {2, 2}, {0, maxSnapshotPages + 1}, {-1, 2}} {
		if _, err := answerBackendSync(&pool, &syncStaging{}, true, owner, snapBody(t, 1, c.page, c.pages, [32]byte{})); err == nil {
			t.Fatalf("page %d of %d was accepted", c.page, c.pages)
		}
	}
}

// Pages that do not hash to the digest the owner announced are discarded: a
// wrong snapshot would otherwise drop live backends.
func TestBackendSyncSnapshotThatDoesNotMatchItsDigestIsDiscarded(t *testing.T) {
	var pool ingress.LivePool
	staged := &syncStaging{}
	owner := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	old := ingress.BackendReport{Key: "k", Service: "s", Task: "old", Generation: 1, Epoch: 1, Seq: 1}
	if _, err := answerBackendSync(&pool, staged, true, owner, syncBody(t, old)); err != nil {
		t.Fatal(err)
	}
	d0, n0 := pool.Held(owner.Key)
	n1 := ingress.BackendReport{Key: "k", Service: "s", Task: "n1", Generation: 2, Epoch: 1, Seq: 2}
	n2 := ingress.BackendReport{Key: "k", Service: "s", Task: "n2", Generation: 2, Epoch: 1, Seq: 3}
	announced := ingress.Digest([]ingress.BackendReport{n1})
	if _, err := answerBackendSync(&pool, staged, true, owner, snapBody(t, 5, 0, 2, announced, n1)); err != nil {
		t.Fatal(err)
	}
	raw, err := answerBackendSync(&pool, staged, true, owner, snapBody(t, 5, 1, 2, announced, n2))
	if err != nil {
		t.Fatal(err)
	}
	a := syncReply(t, raw)
	if d, n := pool.Held(owner.Key); a.Applied || d != d0 || n != n0 {
		t.Fatalf("a snapshot that does not match its digest changed the pool: %+v", a)
	}
	// Pages that disagree on the digest never join one stage.
	var s syncStaging
	if _, ok := s.add(owner.Key, syncSnapshot{ID: 6, Page: 0, Pages: 2, Digest: [32]byte{1}}, []ingress.BackendReport{n1}, time.Now()); ok {
		t.Fatal("complete after one page")
	}
	if _, ok := s.add(owner.Key, syncSnapshot{ID: 6, Page: 1, Pages: 2, Digest: [32]byte{2}}, []ingress.BackendReport{n2}, time.Now()); ok {
		t.Fatal("pages announcing different digests were joined")
	}
}

// Over the cap the owner sends no snapshot at all: a truncated one would be
// taken as the whole set.
func TestOwnerSendsNoSnapshotOverTheCap(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: self, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	gw := [32]byte{7}
	r.liveBackends.sent = map[liveSentKey]liveSent{}
	for n := 0; n <= maxSnapshotPages*sfcp.BackendSyncPage; n++ {
		r.liveBackends.sent[liveSentKey{gateway: gw, key: "k", service: "s", task: fmt.Sprint(n), generation: 1}] = liveSent{}
	}
	// A nil session would panic if any page were sent.
	r.sendSnapshot(nil, gw)
}

// A key whose last delivery failed is still expected: the snapshot is its
// retry, and leaving it out would make the gateway drop it.
func TestExpectedForKeepsFailedEntriesAndLeavesGoneOnes(t *testing.T) {
	r := &Runtime{}
	gw := [32]byte{7}
	mk := func(task string) liveSentKey {
		return liveSentKey{gateway: gw, key: "k", service: "s", task: task, generation: 2}
	}
	r.liveBackends.sent = map[liveSentKey]liveSent{
		mk("ok"):     {spec: ingress.BackendSpec{Task: "ok"}},
		mk("failed"): {spec: ingress.BackendSpec{Task: "failed"}, failed: true},
		mk("gone"):   {gone: true},
	}
	got := r.expectedFor(gw)
	if len(got) != 2 {
		t.Fatalf("expected %d entries, want ok and failed: %+v", len(got), got)
	}
	for _, e := range got {
		if e.Task == "gone" || e.Backend.Task != e.Task {
			t.Fatalf("wrong entry %+v", e)
		}
	}
}

// A single report accepted between the first and the last page survives the
// snapshot that does not list it.
func TestBackendSyncReportBetweenSnapshotPagesSurvives(t *testing.T) {
	var pool ingress.LivePool
	staged := &syncStaging{}
	owner := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	n1 := ingress.BackendReport{Key: "k", Service: "s", Task: "n1", Generation: 2, Epoch: 1, Seq: 2}
	n2 := ingress.BackendReport{Key: "k", Service: "s", Task: "n2", Generation: 2, Epoch: 1, Seq: 3}
	mid := ingress.BackendReport{Key: "k", Service: "s", Task: "mid", Generation: 2, Epoch: 1, Seq: 9}
	want := ingress.Digest([]ingress.BackendReport{n1, n2})
	body := func(page int, it ingress.BackendReport) []byte {
		raw, err := json.Marshal(syncRequest{Schema: 1, Items: []ingress.BackendReport{it}, Snapshot: &syncSnapshot{ID: 3, Page: page, Pages: 2, Digest: want, BaseEpoch: 1, BaseSeq: 5}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := answerBackendSync(&pool, staged, true, owner, body(0, n1)); err != nil {
		t.Fatal(err)
	}
	if _, err := answerBackendSync(&pool, staged, true, owner, syncBody(t, mid)); err != nil {
		t.Fatal(err)
	}
	raw, err := answerBackendSync(&pool, staged, true, owner, body(1, n2))
	if err != nil {
		t.Fatal(err)
	}
	a := syncReply(t, raw)
	if !a.Applied || a.Dropped != 0 || a.Count != 3 {
		t.Fatalf("the report between the pages did not survive: %+v", a)
	}
}

// A report in flight (its Seq taken, not yet recorded as sent) holds the
// snapshot back: the snapshot is then read after it and holds the new backend.
func TestSnapshotWaitsForAReportInFlight(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := sfcp.NewTransport(self, [32]byte{1}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	inFlight, release := make(chan struct{}), make(chan struct{})
	r := &Runtime{Identity: self, Mesh: mesh, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	r.afterSeq = func(liveSentKey) { close(inFlight); <-release }
	gw := r.commandIdentity().Public // this node's own pool: no session needed
	k := liveSentKey{gateway: gw, key: "k", service: "s", task: "y", generation: 1}
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		r.sendLiveBackend(k, ingress.BackendSpec{Task: "y", Generation: 1}, false)
	}()
	<-inFlight
	read := make(chan []ingress.BackendReport)
	go func() {
		lock := r.liveBackends.gateway(gw) // what sendSnapshot takes first
		lock.Lock()
		defer lock.Unlock()
		read <- r.expectedFor(gw)
	}()
	select {
	case <-read:
		t.Fatal("the snapshot was read while a report was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-delivered
	got := <-read
	if len(got) != 1 || got[0].Task != "y" {
		t.Fatalf("the snapshot missed the report that was in flight: %+v", got)
	}
}

// A gone report the gateway parks (its order does not name the task) is
// delivered: nothing keeps it to be sent again. One whose task the order
// still lists is accepted.
func TestAParkedGoneReportIsDelivered(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: self, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	me := r.commandIdentity().Public
	for _, listed := range []bool{false, true} {
		k := liveSentKey{gateway: me, key: "k", service: "s", task: fmt.Sprint(listed), generation: 1}
		if listed {
			r.livePool.SetOrder("k", "s", []ingress.Ordered{{Task: k.task, Generation: 1, Owner: me}})
		}
		sends := 0
		r.afterSeq = func(liveSentKey) { sends++ }
		r.sendGone(k, liveSent{})
		if sends != 1 || len(r.liveBackends.gone) != 0 {
			t.Fatalf("listed %v: %d sends, %d kept", listed, sends, len(r.liveBackends.gone))
		}
	}
	select {
	case <-r.moduleWake:
		t.Fatal("a delivered gone report asked for another pass")
	default:
	}
}

func TestHeldCountIsLoggedOnlyWhenItChanges(t *testing.T) {
	var l liveBackends
	gw := [32]byte{1}
	for n, want := range []bool{true, false, true} {
		if got := l.heldChanged(gw, []int{3, 3, 4}[n]); got != want {
			t.Fatal(n, got)
		}
	}
}
