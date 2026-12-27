// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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

// Only accepted and stale end the owner's sending. A parked report is offered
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

// One gateway that does not answer holds nothing else back: queueReport
// returns at once and the other gateway's report is processed meanwhile.
func TestASlowGatewayDoesNotHoldTheOthersOrThePass(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := sfcp.NewTransport(self, [32]byte{1}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	slow, fast := [32]byte{8}, [32]byte{9}
	stuck, release := make(chan struct{}), make(chan struct{})
	r := &Runtime{Identity: self, Mesh: mesh, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	r.afterSeq = func(k liveSentKey) {
		if k.gateway == slow {
			close(stuck)
			<-release
		}
	}
	me := r.commandIdentity().Public
	ks := liveSentKey{gateway: slow, key: "k", service: "s", task: "a", generation: 1}
	kf := liveSentKey{gateway: fast, key: "k", service: "s", task: "b", generation: 1}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.queueReport(me, ks, pendingReport{spec: ingress.BackendSpec{Task: "a", Generation: 1}})
		r.queueReport(me, kf, pendingReport{spec: ingress.BackendSpec{Task: "b", Generation: 1}})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("queueing blocked behind a slow gateway")
	}
	<-stuck
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.liveBackends.mu.Lock()
		_, ok := r.liveBackends.sent[kf] // recorded (as failed: no such peer) once processed
		r.liveBackends.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fast gateway's report waited for the slow one")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
}

// A newer wanted report for a key replaces one that has not gone out.
func TestQueuedReportIsReplacedByANewerOne(t *testing.T) {
	r := &Runtime{ctx: context.Background()}
	gw := [32]byte{9}
	k := liveSentKey{gateway: gw, key: "k", service: "s", task: "a", generation: 1}
	r.liveBackends.work = map[[32]byte]*gatewayWork{gw: {pending: map[liveSentKey]pendingReport{}, running: true}} // a worker is "running"
	r.queueReport([32]byte{1}, k, pendingReport{spec: ingress.BackendSpec{Task: "old"}})
	r.queueReport([32]byte{1}, k, pendingReport{spec: ingress.BackendSpec{Task: "new"}})
	if w := r.liveBackends.work[gw]; len(w.pending) != 1 || w.pending[k].spec.Task != "new" {
		t.Fatalf("pending %+v", w.pending)
	}
}

// The pool names the owner of a report a changed order lists and it lacks;
// a report it drops or evicts never does.
func TestPoolAsksTheOwnerOfAReportItLost(t *testing.T) {
	var pool ingress.LivePool
	owner := [32]byte{5}
	pool.SetOrder("k", "s", []ingress.Ordered{{Task: "a", Generation: 1, Owner: owner}})
	if got := pool.TakeLost(); len(got) != 1 || got[0] != owner {
		t.Fatalf("an order that lists a report the pool lacks must ask its owner: %v", got)
	}
	pool.SetOrder("k", "s", []ingress.Ordered{{Task: "a", Generation: 1, Owner: owner}})
	if got := pool.TakeLost(); len(got) != 0 {
		t.Fatalf("an unchanged order asked again: %v", got)
	}
	// Reports the order does not list are dropped and never asked for again,
	// however often the order is set (the owner would park them, they would be
	// dropped again, and so on without end).
	pool.Offer(ingress.BackendReport{Key: "k", Service: "s", Task: "a", Generation: 1, Owner: owner, Epoch: 1, Seq: 1})
	listed := []ingress.Ordered{{Task: "a", Generation: 1, Owner: owner}}
	pool.SetOrder("k", "s", listed)
	pool.TakeLost()
	for n := 0; n < 3; n++ {
		pool.Offer(ingress.BackendReport{Key: "k", Service: "s", Task: "old", Generation: uint64(n + 1), Owner: owner, Epoch: 1, Seq: uint64(n + 2)}) // parked, unlisted
		pool.SetOrder("k", "s", listed)
		if got := pool.TakeLost(); len(got) != 0 {
			t.Fatalf("round %d: a dropped report asked its owner again: %v", n, got)
		}
	}
	other := [32]byte{6}
	pool.Offer(ingress.BackendReport{Key: "k", Service: "s", Task: "zz", Generation: 1, Owner: other, Epoch: 1, Seq: 1}) // parked, unlisted
	pool.SetOrder("k", "s", []ingress.Ordered{{Task: "a", Generation: 1, Owner: owner}})
	for _, o := range pool.TakeLost() {
		if o == other {
			t.Fatal("removing an unlisted report marked its owner lost")
		}
	}
}

// An owner asked less than needEvery ago is not dropped from the list: the
// next pass asks it.
func TestALossInsideTheAskWindowIsStillAskedAfterIt(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: self, ctx: context.Background(), moduleWake: make(chan struct{}, 1)}
	owner := [32]byte{5}
	t0 := time.Now()
	if got := r.planAsks([][32]byte{owner}, t0); len(got) != 1 {
		t.Fatalf("first ask: %v", got)
	}
	if got := r.planAsks([][32]byte{owner}, t0.Add(time.Second)); len(got) != 0 {
		t.Fatalf("asked again inside the window: %v", got)
	}
	again := r.livePool.TakeLost()
	if len(again) != 1 || again[0] != owner {
		t.Fatalf("the skipped owner was forgotten: %v", again)
	}
	if got := r.planAsks(again, t0.Add(needEvery+time.Second)); len(got) != 1 {
		t.Fatalf("not asked after the window: %v", got)
	}
}

// Needs that arrive while a snapshot runs do not stack more snapshots.
func TestOnlyOneSnapshotInFlightPerGateway(t *testing.T) {
	r := &Runtime{ctx: context.Background()}
	gw := [32]byte{7}
	if !r.beginSnapshot(gw) || r.beginSnapshot(gw) || !r.snapshotInFlight(gw) {
		t.Fatal("a second snapshot to the same gateway was allowed")
	}
	lock := r.liveBackends.gateway(gw)
	lock.Lock() // a running snapshot holds this; a second one must not queue behind it
	done := make(chan struct{})
	go func() { r.sendSnapshot(nil, gw); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a second sendSnapshot waited behind the first")
	}
	lock.Unlock()
	r.endSnapshot(gw)
	if r.snapshotInFlight(gw) || !r.beginSnapshot([32]byte{8}) {
		t.Fatal("the flag was not cleared or leaked to another gateway")
	}
}

// An owner this node does not know as a member has left (its suspended
// backends are dropped); this node itself never has.
func TestOwnerLeftIsAnUnknownOrNonMemberPeer(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := sfcp.NewTransport(self, [32]byte{1}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: self, Mesh: mesh, ctx: context.Background()}
	if r.ownerLeft(r.commandIdentity().Public) {
		t.Fatal("this node reported as left")
	}
	if !r.ownerLeft([32]byte{9}) {
		t.Fatal("an unknown owner was not treated as left")
	}
}

// An ask that fails (the owner refused, or is not reachable yet) leaves the
// owner on the lost list: before, one refusal in the first seconds after a
// node joined left its backends unknown for good. An owner that has left the
// membership is not asked again and its ask-table entry goes.
func TestAFailedAskIsAskedAgainWhileTheOwnerIsAMember(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	owner := [32]byte{5}
	isMember := true
	mesh, err := sfcp.NewTransport(self, [32]byte{1}, func(k sfcp.Identity) (sfcp.Peer, bool) {
		if k != sfcp.Identity(owner) {
			return sfcp.Peer{}, false
		}
		return sfcp.Peer{ID: "node-x", Policy: sfcp.Policy{Key: k, Member: isMember}}, true // no endpoint: the dial fails
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mesh.Close() })
	r := &Runtime{Identity: self, ctx: context.Background(), Mesh: mesh, moduleWake: make(chan struct{}, 1)}
	r.liveBackends.asked = map[[32]byte]time.Time{owner: time.Now()}
	r.askOwner(owner)
	lost := r.livePool.TakeLost()
	if len(lost) != 1 || lost[0] != owner {
		t.Fatalf("the owner whose ask failed is not on the lost list: %v", lost)
	}
	isMember = false
	r.askOwner(owner)
	if lost = r.livePool.TakeLost(); len(lost) != 0 {
		t.Fatalf("an owner that left the membership is asked again: %v", lost)
	}
	if _, kept := r.liveBackends.asked[owner]; kept {
		t.Fatal("the ask table still has the owner that left")
	}
}

// Reports refused for the same reason are one log line, however many different
// reports (tasks, generations) the owner sends again: the reason is the line,
// the report is in the debug log only.
func TestRefusedReportsOfOneReasonAreOneLogLine(t *testing.T) {
	log := logtest.Start(t)
	var pool ingress.LivePool
	member := sfcp.Peer{Key: sfcp.Identity{4}, Member: true}
	owner := [32]byte(member.Key)
	act := ingress.ActionRef{7}
	pool.SetOrder("k", "s", []ingress.Ordered{{Task: "a", Generation: 1, Owner: owner, Action: act}, {Task: "b", Generation: 3, Owner: owner, Action: act}})
	for seq, r := range []ingress.BackendReport{
		{Key: "k", Service: "s", Task: "a", Generation: 1},
		{Key: "k", Service: "s", Task: "b", Generation: 3},
		{Key: "k", Service: "s", Task: "a", Generation: 1},
		{Key: "k", Service: "s", Task: "b", Generation: 3},
	} {
		r.Epoch, r.Seq = 1, uint64(seq+1)
		raw, err := answerBackendSync(&pool, &syncStaging{}, true, member, syncBody(t, r))
		if err != nil || syncReply(t, raw).Results[0].Verdict != ingress.Refused {
			t.Fatalf("report %d: %v %s", seq, err, raw)
		}
	}
	if n := log.Count("backend reports from"); n != 1 {
		t.Fatalf("%d lines for one reason:\n%s", n, log.Text())
	}
	// Only the warn line is judged: the capture replaces the process log, so a
	// node of an earlier test that is still shutting down can write other lines
	// into it (one of them said "task a" and failed this test once).
	for _, line := range strings.Split(log.Text(), "\n") {
		if strings.Contains(line, "backend reports from") && (strings.Contains(line, "task a") || strings.Contains(line, "task b")) {
			t.Fatal("a report's task is in the warn line:", line)
		}
	}
}

// A parked gone report is delivered; any other failure is sent again.
func TestAParkedGoneReportIsDelivered(t *testing.T) {
	if err := goneDelivery(verdictError(syncResult{Verdict: ingress.Parked})); err != nil {
		t.Fatal(err)
	}
	if goneDelivery(verdictError(syncResult{Verdict: ingress.Refused, Reason: "pool full"})) == nil {
		t.Fatal("a refused gone report counted as delivered")
	}
}
