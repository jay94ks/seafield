// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"fmt"
	"net/netip"
	"slices"
	"testing"
)

func report(task string, gen, seq uint64, owner byte, addr string) BackendReport {
	return BackendReport{Key: "k", Service: "s", Task: task, Generation: gen, Epoch: 100, Seq: seq, Owner: [32]byte{owner},
		Backend: BackendSpec{ID: task, Network: "n", Address: netip.MustParseAddr(addr), Port: 80, Weight: 1}}
}

func ord(task string, gen uint64, owner byte) Ordered {
	return Ordered{Task: task, Generation: gen, Owner: [32]byte{owner}}
}

func TestLivePoolRanksByRaftOrder(t *testing.T) {
	var p LivePool
	for _, r := range []BackendReport{report("t", 2, 1, 1, "10.0.0.2"), report("t", 1, 1, 1, "10.0.0.1"), report("t", 9, 1, 1, "10.0.0.9")} {
		if !p.Accept(r) {
			t.Fatal("accept", r.Generation)
		}
	}
	got := p.Rank("k", "s", []Ordered{ord("t", 2, 1), ord("t", 1, 1)}, nil)
	if len(got) != 2 || got[0].Generation != 2 || got[0].Draining || got[1].Generation != 1 || !got[1].Draining {
		t.Fatalf("current serves, older drains: %+v", got)
	}
	for _, b := range got {
		if b.Generation == 9 {
			t.Fatal("unordered generation ranked")
		}
	}
}

// A surge's original keeps serving until its successor has a live report.
func TestLivePoolOriginalServesUntilSuccessorReports(t *testing.T) {
	var p LivePool
	p.Accept(report("t", 1, 1, 1, "10.0.0.1"))
	order := []Ordered{ord("t", 2, 1), ord("t", 1, 1)}
	got := p.Rank("k", "s", order, nil)
	if len(got) != 1 || got[0].Generation != 1 || got[0].Draining {
		t.Fatalf("original must serve: %+v", got)
	}
	p.Accept(report("t", 2, 1, 1, "10.0.0.2"))
	if got = p.Rank("k", "s", order, func(o [32]byte) bool { return false }); len(got) != 2 || got[0].Draining || !got[1].Draining {
		t.Fatalf("successor serves, original drains: %+v", got)
	}
	// a suspended successor does not drain the original
	lost := func(o [32]byte) bool { return true }
	if got = p.Rank("k", "s", order, lost); got[0].Draining || got[1].Draining || !got[0].Suspended {
		t.Fatalf("suspended successor drains nothing: %+v", got)
	}
}

// Only the owner Raft assigned counts; a bigger Seq from another member
// cannot take the backend over.
func TestLivePoolOwnerFromRaft(t *testing.T) {
	var p LivePool
	p.Accept(report("t", 1, 1, 1, "10.0.0.1"))
	hijack := report("t", 1, 999, 2, "10.6.6.6")
	if !p.Accept(hijack) {
		t.Fatal("other owner's report is kept apart")
	}
	got := p.Rank("k", "s", []Ordered{ord("t", 1, 1)}, nil)
	if len(got) != 1 || got[0].Address.String() != "10.0.0.1" {
		t.Fatalf("hijack: %+v", got)
	}
	p.SetOrder("k", "s", []Ordered{ord("t", 1, 1)})
	if len(p.reports) != 1 {
		t.Fatalf("unassigned owner kept: %d", len(p.reports))
	}
}

func TestLivePoolFenceRestartLossAndBound(t *testing.T) {
	var p LivePool
	p.Accept(report("t", 1, 5, 1, "10.0.0.1"))
	if p.Accept(report("t", 1, 5, 1, "10.0.0.7")) || p.Accept(report("t", 1, 4, 1, "10.0.0.7")) {
		t.Fatal("stale seq accepted")
	}
	restarted := report("t", 1, 1, 1, "10.0.0.3") // seq restarts, boot epoch is newer
	restarted.Epoch = 200
	if !p.Accept(restarted) {
		t.Fatal("restarted owner refused")
	}
	older := report("t", 1, 50, 1, "10.0.0.8")
	if p.Accept(older) {
		t.Fatal("report of the previous boot accepted")
	}
	got := p.Rank("k", "s", []Ordered{ord("t", 1, 1)}, func(o [32]byte) bool { return o[0] == 1 })
	if len(got) != 1 || got[0].Address.String() != "10.0.0.3" || !got[0].Suspended {
		t.Fatalf("lost owner suspends: %+v", got)
	}
	gone := report("t", 1, 2, 1, "10.0.0.3")
	gone.Epoch, gone.Gone = 200, true
	p.Accept(gone)
	// Raft still lists the generation as the current one: it is down, not gone.
	if got := p.Rank("k", "s", []Ordered{ord("t", 1, 1)}, nil); len(got) != 1 || !got[0].Suspended || got[0].Draining {
		t.Fatalf("stopped current generation: %+v", got)
	}
	// Once Raft moves past it, a stopped older generation is not ranked.
	if got := p.Rank("k", "s", []Ordered{ord("t", 2, 1), ord("t", 1, 1)}, nil); len(got) != 0 {
		t.Fatalf("stopped older backend ranked: %+v", got)
	}
	p.SetOrder("k", "s", nil)
	if len(p.reports) != 0 || p.Accept(BackendReport{}) {
		t.Fatal("unordered reports kept")
	}
}

// Parked (unordered) reports are capped per owner, and a full pool still
// takes an ordered report by evicting the oldest parked one.
func TestLivePoolBoundAndOrderedNewcomer(t *testing.T) {
	var p LivePool
	for i := 0; i < 10*maxUnorderedPerOwner; i++ {
		p.Accept(report("t", uint64(i+1), 1, 1, "10.0.0.1"))
	}
	if len(p.reports) != maxUnorderedPerOwner {
		t.Fatalf("one owner parked %d", len(p.reports))
	}
	// many owners fill the pool with parked reports
	for o := 2; len(p.reports) < maxReports; o++ {
		for i := 0; i < maxUnorderedPerOwner && len(p.reports) < maxReports; i++ {
			var r BackendReport = report("t", uint64(i+1), 1, 0, "10.0.0.1")
			r.Key, r.Owner = "junk", [32]byte{byte(o), byte(o >> 8)}
			p.Accept(r)
		}
	}
	if len(p.reports) != maxReports {
		t.Fatalf("pool %d", len(p.reports))
	}
	p.SetOrder("k", "s", []Ordered{ord("new", 7, 9)})
	if !p.Accept(report("new", 7, 1, 9, "10.0.0.7")) {
		t.Fatal("full pool refused an ordered report")
	}
	if got := p.Rank("k", "s", []Ordered{ord("new", 7, 9)}, nil); len(got) != 1 {
		t.Fatalf("ordered report missing: %+v", got)
	}
	if len(p.reports) > maxReports {
		t.Fatal("unbounded")
	}
	// a report parked before its order arrived is kept once the order lists it
	var q LivePool
	q.Accept(report("t", 3, 1, 1, "10.0.0.3"))
	q.SetOrder("k", "s", []Ordered{ord("t", 3, 1)})
	if len(q.Rank("k", "s", []Ordered{ord("t", 3, 1)}, nil)) != 1 {
		t.Fatal("parked report lost")
	}
}

// Replicas of one service (different tasks) do not drain each other.
func TestLivePoolTasksIndependent(t *testing.T) {
	var p LivePool
	p.Accept(report("a", 2, 1, 1, "10.0.0.2"))
	p.Accept(report("a", 1, 1, 1, "10.0.0.1"))
	p.Accept(report("b", 1, 1, 2, "10.0.0.5"))
	got := p.Rank("k", "s", []Ordered{ord("a", 2, 1), ord("a", 1, 1), ord("b", 1, 2)}, nil)
	if len(got) != 3 || got[0].Draining || !got[1].Draining || got[2].Task != "b" || got[2].Draining {
		t.Fatalf("%+v", got)
	}
}

func TestLivePoolReported(t *testing.T) {
	var p LivePool
	order := []Ordered{ord("t", 1, 1)}
	if p.Reported("k", "s", order) {
		t.Fatal("nothing reported yet")
	}
	p.SetOrder("k", "s", order)
	p.Accept(report("t", 1, 1, 1, "10.0.0.1"))
	if !p.Reported("k", "s", order) {
		t.Fatal("report not seen")
	}
}

// The owner's Draining stands without a newer generation: a whole stop has no
// successor, and the listener's drain acknowledgement is what releases the
// stop of the task.
func TestLivePoolKeepsTheOwnersDraining(t *testing.T) {
	var p LivePool
	r := report("t", 1, 1, 1, "10.0.0.1")
	r.Backend.Draining = true
	p.Accept(r)
	got := p.Rank("k", "s", []Ordered{ord("t", 1, 1)}, nil)
	if len(got) != 1 || !got[0].Draining {
		t.Fatalf("%+v", got)
	}
	r2 := report("t", 1, 2, 1, "10.0.0.1")
	p.Accept(r2)
	if got := p.Rank("k", "s", []Ordered{ord("t", 1, 1)}, nil); len(got) != 1 || got[0].Draining {
		t.Fatalf("a later report without it serves again: %+v", got)
	}
}

func TestOfferSaysWhatThePoolDidWithEachReport(t *testing.T) {
	var p LivePool
	owner := [32]byte{1}
	r := BackendReport{Key: "k", Service: "s", Task: "t", Generation: 1, Owner: owner, Epoch: 5, Seq: 1}
	if v, _ := p.Offer(BackendReport{}); v != Refused {
		t.Fatalf("an empty report: %s", v)
	}
	if v, _ := p.Offer(r); v != Parked {
		t.Fatalf("before Raft's order lists it: %s", v)
	}
	if v, _ := p.Offer(r); v != Stale {
		t.Fatalf("the same report again: %s", v)
	}
	p.SetOrder("k", "s", []Ordered{{Task: "t", Generation: 1, Owner: owner}})
	r.Seq = 2
	if v, _ := p.Offer(r); v != Accepted {
		t.Fatalf("a newer report once ordered: %s", v)
	}
	if !p.Accept(BackendReport{Key: "k", Service: "s", Task: "t", Generation: 1, Owner: owner, Epoch: 5, Seq: 3}) {
		t.Fatal("Accept no longer takes a newer ordered report")
	}
}

func TestDigestIsTheSameForTheSameSetInAnyOrderAndOnlyThen(t *testing.T) {
	a := BackendReport{Key: "k", Service: "s", Task: "a", Generation: 1, Epoch: 1, Seq: 1}
	b := BackendReport{Key: "k", Service: "s", Task: "b", Generation: 2, Epoch: 1, Seq: 2}
	if Digest([]BackendReport{a, b}) != Digest([]BackendReport{b, a}) {
		t.Fatal("the order of the set changed its digest")
	}
	c := a
	c.Epoch, c.Seq, c.Owner = 9, 9, [32]byte{7}
	if Digest([]BackendReport{a, b}) != Digest([]BackendReport{c, b}) {
		t.Fatal("Epoch, Seq or Owner changed the digest")
	}
	if Digest([]BackendReport{a}) == Digest([]BackendReport{a, b}) {
		t.Fatal("a missing report did not change the digest")
	}
	c.Gone = true
	if Digest([]BackendReport{a, b}) == Digest([]BackendReport{c, b}) {
		t.Fatal("Gone did not change the digest")
	}
	var p LivePool
	owner := [32]byte{3}
	a.Owner, b.Owner = owner, owner
	p.Offer(a)
	p.Offer(b)
	got, n := p.Held(owner)
	if n != 2 || got != Digest([]BackendReport{a, b}) {
		t.Fatalf("held %d, digest differs from the owner's set", n)
	}
}

func TestReplaceOwnerDropsWhatTheSnapshotDoesNotListAndKeepsTheRest(t *testing.T) {
	var p LivePool
	owner, other := [32]byte{1}, [32]byte{2}
	mk := func(task string, o [32]byte, seq uint64, gone bool) BackendReport {
		return BackendReport{Key: "k", Service: "s", Task: task, Generation: 1, Owner: o, Epoch: 1, Seq: seq, Gone: gone}
	}
	p.Offer(mk("a", owner, 1, false))
	p.Offer(mk("b", owner, 2, false))
	p.Offer(mk("c", owner, 3, true)) // a gone report is held but not part of Held
	p.Offer(mk("x", other, 1, false))
	if _, n := p.Held(owner); n != 2 {
		t.Fatalf("held %d, want 2 (a gone report does not count)", n)
	}
	verdicts, dropped := p.ReplaceOwner(owner, 1, 9, []BackendReport{mk("a", owner, 1, false), mk("d", owner, 9, false), mk("z", other, 1, false)})
	if dropped != 2 || verdicts[0] != Stale || verdicts[1] != Parked || verdicts[2] != Refused {
		t.Fatalf("dropped %d verdicts %v", dropped, verdicts)
	}
	if got, n := p.Held(owner); n != 2 || got != Digest([]BackendReport{mk("a", owner, 1, false), mk("d", owner, 9, false)}) {
		t.Fatalf("held %d after the replace", n)
	}
	if _, n := p.Held(other); n != 1 {
		t.Fatal("another owner's reports changed")
	}
}

// A report accepted after the snapshot was taken is not in it and stays.
func TestReplaceOwnerKeepsAReportNewerThanTheSnapshot(t *testing.T) {
	var p LivePool
	owner := [32]byte{1}
	mk := func(task string, seq uint64) BackendReport {
		return BackendReport{Key: "k", Service: "s", Task: task, Generation: 1, Owner: owner, Epoch: 1, Seq: seq}
	}
	p.Offer(mk("old", 1))
	p.Offer(mk("between", 8)) // arrived between the first and the last page
	_, dropped := p.ReplaceOwner(owner, 1, 5, []BackendReport{mk("listed", 4)})
	if dropped != 1 {
		t.Fatalf("dropped %d, want only the report older than the snapshot", dropped)
	}
	if _, n := p.Held(owner); n != 2 {
		t.Fatalf("held %d, want the listed report and the newer one", n)
	}
}

// evict removes a held report the way a pool eviction or a gateway restart
// does, leaving what the pool remembers of the backend.
func evict(p *LivePool, r BackendReport) {
	p.mu.Lock()
	delete(p.reports, poolKey{r.Key, r.Service, r.Task, r.Generation, r.Owner})
	p.mu.Unlock()
}

// Rank table: what a service serves when the current generation's report is
// gone from the pool. The 12-15 case: the owner restarts while its generation
// is the only one; the same generation comes back with no 503 in between.
func TestRankKeepsTheOnlyGenerationSuspendedWhileItsReportIsGone(t *testing.T) {
	o1 := report("t", 1, 1, 1, "10.0.0.1")
	o2 := report("t", 2, 1, 1, "10.0.0.2")
	cases := []struct {
		name    string
		reports []BackendReport
		gone    []BackendReport // evicted after being held
		order   []Ordered
		want    []string // "generation:suspended|draining|serving" per backend
	}{
		{"only generation, report gone: held down", []BackendReport{o1}, []BackendReport{o1}, []Ordered{ord("t", 1, 1)}, []string{"1:suspended"}},
		{"never reported: nothing to hold", nil, nil, []Ordered{ord("t", 1, 1)}, nil},
		{"report present: serves", []BackendReport{o1}, nil, []Ordered{ord("t", 1, 1)}, []string{"1:serving"}},
		{"successor gone beside a serving original: left out as before", []BackendReport{o1, o2}, []BackendReport{o2}, []Ordered{ord("t", 2, 1), ord("t", 1, 1)}, []string{"1:serving"}},
	}
	for _, c := range cases {
		var p LivePool
		for _, r := range c.reports {
			p.Offer(r)
		}
		p.SetOrder("k", "s", c.order)
		for _, r := range c.gone {
			evict(&p, r)
		}
		var got []string
		for _, b := range p.Rank("k", "s", c.order, nil) {
			state := "serving"
			switch {
			case b.Suspended:
				state = "suspended"
			case b.Draining:
				state = "draining"
			}
			got = append(got, fmt.Sprintf("%d:%s", b.Generation, state))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	// The owner reports the same generation again: it serves, nothing 503s in between.
	var p LivePool
	order := []Ordered{ord("t", 1, 1)}
	p.Offer(o1)
	p.SetOrder("k", "s", order)
	evict(&p, o1)
	if got := p.Rank("k", "s", order, nil); len(got) != 1 || !got[0].Suspended {
		t.Fatalf("while the report is gone: %+v", got)
	}
	back := o1
	back.Epoch, back.Seq = 200, 1
	p.Offer(back)
	if got := p.Rank("k", "s", order, nil); len(got) != 1 || got[0].Suspended {
		t.Fatalf("after the report: %+v", got)
	}
	if len(p.absent) != 0 {
		t.Fatal("the suspended mark was not cleared by the report")
	}
}

// What is held suspended is dropped when its owner leaves the cluster and
// when Raft's order stops listing the generation, not only when it returns.
func TestHeldSuspendedBackendClearsWhenItsOwnerLeavesOrTheOrderMovesOn(t *testing.T) {
	o1 := report("t", 1, 1, 1, "10.0.0.1")
	order := []Ordered{ord("t", 1, 1)}
	for _, c := range []struct {
		name  string
		clear func(p *LivePool)
	}{
		{"owner left", func(p *LivePool) { p.ForgetOwner(o1.Owner) }},
		{"order moved on", func(p *LivePool) { p.SetOrder("k", "s", []Ordered{ord("t", 2, 1)}) }},
		{"ingress gone", func(p *LivePool) { p.Forget("k") }},
	} {
		var p LivePool
		p.Offer(o1)
		p.SetOrder("k", "s", order)
		evict(&p, o1)
		if got := p.Rank("k", "s", order, nil); len(got) != 1 {
			t.Fatalf("%s: not held: %+v", c.name, got)
		}
		c.clear(&p)
		if got := p.Rank("k", "s", order, nil); len(got) != 0 {
			t.Fatalf("%s: still held after: %+v", c.name, got)
		}
		if len(p.last) != 0 || len(p.absent) != 0 {
			t.Fatalf("%s: memory left behind: %d %d", c.name, len(p.last), len(p.absent))
		}
	}
}

func actionRef(b byte) *ActionRef { a := ActionRef{b}; return &a }

// A report of a generation Raft orders with an action must name that action:
// the pair (action, generation) decides, and a report of another action is
// refused, one without any too.
func TestOfferHoldsAnOrderedGenerationToItsRecordedAction(t *testing.T) {
	var p LivePool
	owner := [32]byte{1}
	p.SetOrder("k", "s", []Ordered{{Task: "t", Generation: 1, Owner: owner, Action: ActionRef{7}}})
	mk := func(seq uint64, a *ActionRef) BackendReport {
		return BackendReport{Key: "k", Service: "s", Task: "t", Generation: 1, Owner: owner, Epoch: 1, Seq: seq, Backend: BackendSpec{Action: a}}
	}
	if v, why := p.Offer(mk(1, nil)); v != Refused || why == "" {
		t.Fatalf("a report without the action: %s %q", v, why)
	}
	if v, why := p.Offer(mk(2, actionRef(8))); v != Refused || why == "" {
		t.Fatalf("a report of another action: %s %q", v, why)
	}
	if v, _ := p.Offer(mk(3, actionRef(7))); v != Accepted {
		t.Fatalf("a report of the recorded action: %s", v)
	}
	// An order whose record has no action (claims from before the pair)
	// takes the report as it is.
	p.SetOrder("k", "s", []Ordered{{Task: "t", Generation: 1, Owner: owner}})
	if v, _ := p.Offer(mk(4, nil)); v != Accepted {
		t.Fatalf("an order with no recorded action: %s", v)
	}
}

// A report of a generation older than the newest one the order lists for its
// task is superseded (final), not parked for ever; a newer one is parked
// until the order lists it; a task the order does not know stays parked.
func TestOfferSupersedesOlderGenerationsAndParksNewerOnes(t *testing.T) {
	var p LivePool
	owner := [32]byte{1}
	p.SetOrder("k", "s", []Ordered{{Task: "t", Generation: 5, Owner: owner}})
	mk := func(task string, gen, seq uint64) BackendReport {
		return BackendReport{Key: "k", Service: "s", Task: task, Generation: gen, Owner: owner, Epoch: 1, Seq: seq}
	}
	if v, _ := p.Offer(mk("t", 4, 1)); v != Superseded {
		t.Fatalf("older than the order's newest: %s", v)
	}
	if v, _ := p.Offer(mk("t", 6, 2)); v != Parked {
		t.Fatalf("newer than the order's newest: %s", v)
	}
	if v, _ := p.Offer(mk("other", 1, 3)); v != Parked {
		t.Fatalf("a task the order does not know: %s", v)
	}
	if _, n := p.Held(owner); n != 2 {
		t.Fatalf("held %d: the superseded report must not be kept", n)
	}
	// Another service's order never decides this one's reports.
	p.SetOrder("k", "elsewhere", []Ordered{{Task: "t", Generation: 9, Owner: owner}})
	if v, _ := p.Offer(mk("t", 5, 4)); v != Accepted {
		t.Fatalf("another service's order moved on: %s", v)
	}
}

// A gateway that is behind its owner in applying Raft ranks an older order, or
// none, after the owner's report of the next generation arrived. When the
// order reaches that generation the pool either still holds the report or asks
// its owner for it again, and the generation serves.
func TestLivePoolServesAReportAheadOfTheOrder(t *testing.T) {
	const key, service, task = "ingress/app/t/a/http", "admin:3000", "workload/task/t/a/admin"
	owner := [32]byte{1}
	report := BackendReport{Key: key, Service: service, Task: task, Generation: 6, Owner: owner, Epoch: 1, Seq: 2, Backend: BackendSpec{ID: service + "/admin", Task: task, Generation: 6}}
	order := func(generation uint64) []Ordered {
		return []Ordered{{Task: task, Generation: generation, Owner: owner}}
	}
	for name, behind := range map[string][]Ordered{"older generation": order(5), "nothing": nil, "another task": {{Task: task + "-b", Generation: 9, Owner: owner}}} {
		t.Run(name, func(t *testing.T) {
			var p LivePool
			p.SetOrder(key, service, behind)
			p.TakeLost()
			if !p.Accept(report) {
				t.Fatal("the report was not accepted")
			}
			p.SetOrder(key, service, behind)
			p.SetOrder(key, service, order(6))
			if len(p.Rank(key, service, order(6), nil)) == 0 {
				if !slices.Contains(p.TakeLost(), owner) {
					t.Fatal("the report is gone and its owner is not asked again")
				}
				if !p.Accept(report) {
					t.Fatal("the report sent again was refused")
				}
			}
			if got := p.Rank(key, service, order(6), nil); len(got) != 1 || got[0].Generation != 6 {
				t.Fatalf("the current generation does not serve: %+v", got)
			}
		})
	}
}
