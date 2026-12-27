// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"fmt"
	"net/netip"
	"testing"
)

func report(task string, gen, seq uint64, owner byte, addr string) BackendReport {
	return BackendReport{Key: "k", Service: "s", Task: task, Generation: gen, Epoch: 100, Seq: seq, Owner: [32]byte{owner},
		Backend: BackendSpec{ID: task, Network: "n", Address: netip.MustParseAddr(addr), Port: 80, Weight: 1}}
}

func ord(task string, gen uint64, owner byte) Ordered { return Ordered{task, gen, [32]byte{owner}} }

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
	p.SetOrder("k", "s", []Ordered{ord("t", 2, 1)})
	if len(p.reports) != 0 || p.Accept(BackendReport{}) {
		t.Fatal("a report the order moved past is kept")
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

// A gateway that is behind its owner in applying Raft ranks an older order, or
// none, after the owner's only report of the next generation arrived: the
// report still serves once the order reaches it, and what the order moved past
// is dropped.
func TestLivePoolKeepsAReportAheadOfTheOrder(t *testing.T) {
	const key, service, task = "ingress/app/t/a/http", "admin:3000", "workload/task/t/a/admin"
	owner, other := [32]byte{1}, [32]byte{2}
	report := func(o [32]byte, generation, seq uint64) BackendReport {
		return BackendReport{Key: key, Service: service, Task: task, Generation: generation, Owner: o, Epoch: 1, Seq: seq, Backend: BackendSpec{ID: service + "/admin", Task: task, Generation: generation}}
	}
	order := func(generation uint64) []Ordered {
		return []Ordered{{Task: task, Generation: generation, Owner: owner}}
	}
	for name, behind := range map[string][]Ordered{"older generation": order(5), "nothing": nil, "another task": {{Task: task + "-b", Generation: 9, Owner: owner}}} {
		t.Run(name, func(t *testing.T) {
			var p LivePool
			p.SetOrder(key, service, behind)
			if !p.Accept(report(owner, 5, 1)) || !p.Accept(report(owner, 6, 2)) || !p.Accept(report(other, 6, 1)) {
				t.Fatal("a report was not accepted")
			}
			p.SetOrder(key, service, behind)
			p.SetOrder(key, service, order(6))
			got := p.Rank(key, service, order(6), nil)
			if len(got) != 1 || got[0].Generation != 6 {
				t.Fatalf("the current generation does not serve: %+v", got)
			}
			if len(p.reports) != 1 {
				t.Fatalf("%d reports kept, want only the ordered one", len(p.reports))
			}
		})
	}
}

// A report parked before the order was read can be evicted by the owner's
// later ones. The pool says Parked, not Accepted, so the owner keeps sending
// it, and what it holds differs from what the owner sent.
func TestLivePoolEvictedParkedReportShowsInTheHeldSet(t *testing.T) {
	var p LivePool
	var sent []BackendReport
	var order []Ordered
	for n := 0; n <= maxUnorderedPerOwner; n++ {
		r := report(fmt.Sprintf("t%d", n), 1, 1, 1, "10.0.0.1")
		if v, why := p.Offer(r); v != Parked {
			t.Fatal(n, v, why)
		}
		sent, order = append(sent, r), append(order, ord(r.Task, 1, 1))
	}
	p.SetOrder("k", "s", order)
	held, count := p.Held(sent[0].Owner)
	if count != maxUnorderedPerOwner || held == Digest(sent) {
		t.Fatal("the evicted report is not missed", count)
	}
	p.ReplaceOwner(sent[0].Owner, 100, 2, sent)
	if held, count = p.Held(sent[0].Owner); count != len(sent) || held != Digest(sent) || len(p.Rank("k", "s", order, nil)) != len(sent) {
		t.Fatal("the snapshot did not restore it", count)
	}
}

// A report of a generation the order has moved past is not parked.
func TestLivePoolSupersededReport(t *testing.T) {
	var p LivePool
	p.SetOrder("k", "s", []Ordered{ord("t", 2, 1)})
	if v, _ := p.Offer(report("t", 1, 1, 1, "10.0.0.1")); v != Superseded {
		t.Fatal(v)
	}
	if v, _ := p.Offer(report("t", 3, 1, 1, "10.0.0.3")); v != Parked {
		t.Fatal(v)
	}
}
