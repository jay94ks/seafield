// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// The live backend pool. Raft decides only the order of a service's backend
// generations (which one is current, which are older); the nodes running the
// tasks report the concrete backends, and the gateway ranks the reports by
// that order (Jay, 2026-12-13). A report for a generation Raft has not
// ordered is ignored, so a report never creates precedence. The fence is the
// Raft generation plus the report's sequence.

// BackendReport is one task generation's backend as its owner node reports it.
type BackendReport struct {
	Key     string // the ingress key
	Service string
	Task    string
	// Generation is the Raft generation of the task.
	Generation uint64
	// Owner is the reporting node's key, set by the receiver from the
	// authenticated session, never from the wire. Rank uses a report only when
	// it equals the owner Raft assigned to the task.
	Owner [32]byte
	// Epoch is the owner's boot time in nanoseconds and Seq counts its reports
	// since: (Epoch, Seq) only grows, also across an owner restart.
	Epoch, Seq uint64
	Backend    BackendSpec
	// Gone is the owner's report that the backend stopped.
	Gone bool
}

func (r BackendReport) newerThan(o BackendReport) bool {
	return r.Epoch > o.Epoch || r.Epoch == o.Epoch && r.Seq > o.Seq
}

type poolKey struct {
	key, service, task string
	generation         uint64
	owner              [32]byte
}

const (
	// maxReports bounds the pool.
	maxReports = 4096
	// maxUnorderedPerOwner bounds what one owner can park for generations
	// Raft has not ordered (yet): a report may arrive before the gateway has
	// read the order that lists it. The oldest parked one makes room.
	maxUnorderedPerOwner = 64
)

type kept struct {
	BackendReport
	added uint64 // arrival counter: the oldest parked report is evicted first
}

type serviceKey struct{ key, service string }

// LivePool keeps the newest report per (task generation, owner). It is memory
// only: owners report again after a gateway restarts. Size bounds: an ordered
// report (its key, task, generation and owner are in the Raft order the
// gateway holds) is always kept, evicting the oldest parked unordered report
// when the pool is full; an unordered one is parked, at most
// maxUnorderedPerOwner per owner, and SetOrder drops what the order has moved
// past. So a member cannot fill the pool, and cannot crowd out an ordered
// report.
type LivePool struct {
	mu      sync.Mutex
	reports map[poolKey]kept
	orders  map[serviceKey][]Ordered
	count   uint64
}

func (p *LivePool) orderedLocked(k poolKey) bool {
	return slices.ContainsFunc(p.orders[serviceKey{k.key, k.service}], func(o Ordered) bool {
		return o.Task == k.task && o.Generation == k.generation && o.Owner == k.owner
	})
}

// evictParkedLocked drops the oldest unordered report of owner (any owner
// when all is true) and reports whether there was one.
func (p *LivePool) evictParkedLocked(owner [32]byte, all bool) bool {
	var oldest poolKey
	var at uint64
	for k, v := range p.reports {
		if (all || k.owner == owner) && !p.orderedLocked(k) && (at == 0 || v.added < at) {
			oldest, at = k, v.added
		}
	}
	if at == 0 {
		return false
	}
	delete(p.reports, oldest)
	return true
}

// Verdict is what the pool did with one report (Offer).
type Verdict string

const (
	// Accepted: stored, and Raft's order already lists it.
	Accepted Verdict = "accepted"
	// Parked: stored before the gateway has read the order that lists it; it
	// serves once SetOrder lists it.
	Parked Verdict = "parked"
	// Stale: the pool already holds a report of this task generation from
	// this owner that is as new or newer.
	Stale Verdict = "stale"
	// Superseded: Raft's order lists a newer generation of the task and not
	// this one: it is not wanted. Final for the sender.
	Superseded Verdict = "superseded"
	// Refused: not stored; the reason says why.
	Refused Verdict = "refused"
)

// Accept stores r when it is newer than the kept report of its task
// generation from the same owner, and reports whether it did. Reports of
// different owners never compete: Rank picks the one of the owner Raft
// assigned.
func (p *LivePool) Accept(r BackendReport) bool {
	v, _ := p.Offer(r)
	return v == Accepted || v == Parked
}

// Offer is Accept with the pool's answer: what it did with r, and for a
// refusal why.
func (p *LivePool) Offer(r BackendReport) (Verdict, string) {
	if r.Key == "" || r.Service == "" || r.Task == "" || r.Generation == 0 || r.Epoch == 0 || r.Seq == 0 || r.Owner == ([32]byte{}) {
		return Refused, "a field of the report is empty"
	}
	k := poolKey{r.Key, r.Service, r.Task, r.Generation, r.Owner}
	p.mu.Lock()
	defer p.mu.Unlock()
	old, ok := p.reports[k]
	if ok && !r.newerThan(old.BackendReport) {
		return Stale, ""
	}
	ordered := p.orderedLocked(k)
	if !ordered && p.olderThanOrderLocked(k) {
		delete(p.reports, k)
		return Superseded, ""
	}
	if !ok {
		if !ordered {
			parked := 0
			for pk := range p.reports {
				if pk.owner == r.Owner && !p.orderedLocked(pk) {
					parked++
				}
			}
			if parked >= maxUnorderedPerOwner && !p.evictParkedLocked(r.Owner, false) {
				return Refused, "the owner has too many reports parked for generations Raft has not ordered"
			}
		}
		if len(p.reports) >= maxReports && (!ordered || !p.evictParkedLocked(r.Owner, true)) {
			return Refused, "the pool is full"
		}
	}
	if p.reports == nil {
		p.reports = map[poolKey]kept{}
	}
	p.count++
	p.reports[k] = kept{r, p.count}
	if !ordered {
		return Parked, ""
	}
	return Accepted, ""
}

// olderThanOrderLocked says whether the order lists a newer generation of
// k's task than k's. A task the order does not know, or a generation newer
// than any listed, may still be ordered.
func (p *LivePool) olderThanOrderLocked(k poolKey) bool {
	return slices.ContainsFunc(p.orders[serviceKey{k.key, k.service}], func(o Ordered) bool {
		return o.Task == k.task && o.Generation > k.generation
	})
}

// Forget drops every report of key (its ingress is gone).
func (p *LivePool) Forget(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.reports {
		if k.key == key {
			delete(p.reports, k)
		}
	}
	for sk := range p.orders {
		if sk.key == key {
			delete(p.orders, sk)
		}
	}
}

// Ordered is one entry of the Raft order of a service: Order[0] is the
// current generation, the rest are older ones, newest first. Owner is the
// current key of the node Raft committed the task to.
type Ordered struct {
	Task       string
	Generation uint64
	Owner      [32]byte
}

// SetOrder records the Raft order of (key, service) and prunes its reports
// to it: a report of a generation or owner Raft has moved past is dropped (so
// is a stopped one, once it is ranked out). A report ahead of the order stays
// parked until the order reaches it: its owner sends it only once.
func (p *LivePool) SetOrder(key, service string, order []Ordered) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.orders == nil {
		p.orders = map[serviceKey][]Ordered{}
	}
	sk := serviceKey{key, service}
	if len(order) == 0 {
		delete(p.orders, sk)
	} else {
		p.orders[sk] = slices.Clone(order)
	}
	for k := range p.reports {
		if k.key == key && k.service == service && !p.orderedLocked(k) && p.passedLocked(k) {
			delete(p.reports, k)
		}
	}
}

// passedLocked says whether the order lists k's task and has no place left
// for k: it lists a newer generation, or the same one for another owner. A
// generation newer than any listed, and a task the order does not list, may
// still be ordered: the gateway can be behind the owner in applying Raft.
func (p *LivePool) passedLocked(k poolKey) bool {
	return slices.ContainsFunc(p.orders[serviceKey{k.key, k.service}], func(o Ordered) bool {
		return o.Task == k.task && o.Generation >= k.generation
	})
}

// Rank builds the backends of (key, service) for the Raft order, which lists
// the generations of each task newest first. Per task, the newest ordered
// generation that has a live (reported, not stopped, owner not lost) backend
// serves; its older generations drain, but only once such a serving one
// exists, so a surge never drains its original before the successor serves.
// A newer generation without a live report is left out; a backend whose owner
// is lost is suspended and never drains anything. Tasks do not affect each
// other (replicas of one service).
func (p *LivePool) Rank(key, service string, order []Ordered, lost func(owner [32]byte) bool) []BackendSpec {
	p.mu.Lock()
	defer p.mu.Unlock()
	type entry struct {
		b         BackendSpec
		suspended bool
	}
	var tasks []string
	byTask := map[string][]entry{}
	current := map[string]bool{}
	for _, o := range order {
		r, ok := p.reports[poolKey{key, service, o.Task, o.Generation, o.Owner}]
		first := !current[o.Task]
		current[o.Task] = true
		// A stopped report of the generation Raft still lists as the task's
		// current one is the owner restarting or stopping it, not its end:
		// the backend stays, down. It is retired only once Raft moves past it.
		down := ok && r.Gone && first && r.Backend.ID != ""
		if !ok || r.Gone && !down {
			continue
		}
		b := r.Backend
		b.Task, b.Generation = o.Task, o.Generation
		b.Revision = max(o.Generation, 1) // a dynamic backend's revision is never below its generation
		if _, seen := byTask[o.Task]; !seen {
			tasks = append(tasks, o.Task)
		}
		byTask[o.Task] = append(byTask[o.Task], entry{b, down || lost != nil && lost(o.Owner)})
	}
	var out []BackendSpec
	for _, task := range tasks {
		found := byTask[task]
		serving := slices.IndexFunc(found, func(e entry) bool { return !e.suspended })
		for at, e := range found {
			e.b.Suspended = e.suspended
			// A report's own Draining (its owner is stopping that generation)
			// stands even when no newer generation serves: a whole stop has
			// none, and the listener's drain acknowledgement is what releases
			// the task's stop.
			e.b.Draining = e.b.Draining || serving >= 0 && at > serving
			out = append(out, e.b)
		}
	}
	return out
}

// Reported says whether any entry of order has a report (stopped ones count:
// the owner spoke).
func (p *LivePool) Reported(key, service string, order []Ordered) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(order, func(o Ordered) bool {
		_, ok := p.reports[poolKey{key, service, o.Task, o.Generation, o.Owner}]
		return ok
	})
}

// Digest is the hash of a set of reports, whatever the order they are given
// in: it covers each report's key, service, task, generation, whether it is
// gone and its backend, and not its Epoch, Seq or Owner, so the owner and the
// gateway get the same value for the same set. The owner compares what it
// meant to hold on the gateway with what the gateway says it holds.
func Digest(reports []BackendReport) [32]byte {
	type row struct {
		key, service, task string
		generation         uint64
		body               []byte
	}
	rows := make([]row, 0, len(reports))
	for _, r := range reports {
		raw, _ := json.Marshal(struct {
			B    BackendSpec
			Gone bool
		}{r.Backend, r.Gone})
		rows = append(rows, row{r.Key, r.Service, r.Task, r.Generation, raw})
	}
	slices.SortFunc(rows, func(a, b row) int {
		if c := strings.Compare(a.key, b.key); c != 0 {
			return c
		}
		if c := strings.Compare(a.service, b.service); c != 0 {
			return c
		}
		if c := strings.Compare(a.task, b.task); c != 0 {
			return c
		}
		switch {
		case a.generation < b.generation:
			return -1
		case a.generation > b.generation:
			return 1
		}
		return 0
	})
	h := sha256.New()
	for _, r := range rows {
		fmt.Fprintf(h, "%d:%s\x00%d:%s\x00%d:%s\x00%d\x00%d:", len(r.key), r.key, len(r.service), r.service, len(r.task), r.task, r.generation, len(r.body))
		h.Write(r.body)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Held is what the pool holds of owner (reports that say the backend is gone
// are not part of it), as Digest hashes it, and how many reports that is.
func (p *LivePool) Held(owner [32]byte) ([32]byte, int) {
	p.mu.Lock()
	var rs []BackendReport
	for k, v := range p.reports {
		if k.owner == owner && !v.Gone {
			rs = append(rs, v.BackendReport)
		}
	}
	p.mu.Unlock()
	return Digest(rs), len(rs)
}

// ReplaceOwner makes the pool hold exactly reports of owner: what it holds of
// owner that reports does not list is dropped, and each report is offered as
// usual (a report the pool already holds as new or newer stays). It returns
// the verdicts in the order of reports and how many held reports it dropped.
// Reports carry their owner; a report of another owner is refused. A held
// report newer than (baseEpoch, baseSeq), the owner's counter when it took the
// snapshot, was accepted while the snapshot was in flight and is kept.
func (p *LivePool) ReplaceOwner(owner [32]byte, baseEpoch, baseSeq uint64, reports []BackendReport) (verdicts []Verdict, dropped int) {
	listed := make(map[poolKey]bool, len(reports))
	for _, r := range reports {
		if r.Owner == owner {
			listed[poolKey{r.Key, r.Service, r.Task, r.Generation, r.Owner}] = true
		}
	}
	p.mu.Lock()
	for k, v := range p.reports {
		if k.owner == owner && !listed[k] && !v.newerThan(BackendReport{Epoch: baseEpoch, Seq: baseSeq}) {
			delete(p.reports, k)
			dropped++
		}
	}
	p.mu.Unlock()
	verdicts = make([]Verdict, len(reports))
	for n, r := range reports {
		if r.Owner != owner {
			verdicts[n] = Refused
			continue
		}
		verdicts[n], _ = p.Offer(r)
	}
	return verdicts, dropped
}
