// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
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
// maxUnorderedPerOwner per owner, and SetOrder drops what the order does not
// list. So a member cannot fill the pool, and cannot crowd out an ordered
// report.
type LivePool struct {
	mu      sync.Mutex
	reports map[poolKey]kept
	orders  map[serviceKey][]Ordered
	count   uint64
	// lost are owners whose reports the pool needs again: one a changed order
	// lists and the pool does not hold. A report the pool drops because the
	// order does not list it, or evicts while parked, is not wanted back and
	// never marks its owner. The app layer asks them for a sync (TakeLost).
	lost map[[32]byte]struct{}
	// last is the backend each task generation's owner last reported alive,
	// and absent when Rank began to hold it suspended because its report is
	// gone from the pool (evicted, dropped, the gateway restarted): it stays
	// in the serving set, down, until its owner reports again, so a missing
	// report never removes the backend from the balancer. Both are bounded by
	// maxReports and cleared when the order stops listing the generation, the
	// ingress goes, or the owner leaves the cluster (ForgetOwner).
	last   map[poolKey]BackendSpec
	absent map[poolKey]time.Time
}

// maxLostOwners bounds lost: one entry per node, never more.
const maxLostOwners = 1024

func (p *LivePool) markLostLocked(owner [32]byte) {
	if owner == ([32]byte{}) {
		return
	}
	if p.lost == nil {
		p.lost = map[[32]byte]struct{}{}
	}
	if len(p.lost) < maxLostOwners {
		p.lost[owner] = struct{}{}
	}
}

func (p *LivePool) dropLastLocked(k poolKey, why string) {
	delete(p.last, k)
	p.releaseAbsentLocked(k, why)
}

func (p *LivePool) releaseAbsentLocked(k poolKey, why string) {
	if _, held := p.absent[k]; held {
		delete(p.absent, k)
		logsub.Infof(logsub.Ingress, "ingress %s service %s: backend task %s generation %d is no longer held suspended: %s", k.key, k.service, k.task, k.generation, why)
	}
}

// ForgetOwner drops what is held for owner after it left the cluster: its
// last backends stop being held suspended.
func (p *LivePool) ForgetOwner(owner [32]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.last {
		if k.owner == owner {
			p.dropLastLocked(k, fmt.Sprintf("its owner %x left the cluster", owner[:4]))
		}
	}
}

// MarkLost puts owner back on the list TakeLost returns.
func (p *LivePool) MarkLost(owner [32]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.markLostLocked(owner)
}

// TakeLost returns the owners the pool needs a sync from and forgets them.
func (p *LivePool) TakeLost() [][32]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][32]byte, 0, len(p.lost))
	for o := range p.lost {
		out = append(out, o)
	}
	clear(p.lost)
	return out
}

func (p *LivePool) orderedLocked(k poolKey) bool {
	return slices.ContainsFunc(p.orders[serviceKey{k.key, k.service}], func(o Ordered) bool {
		return o.Task == k.task && o.Generation == k.generation && o.Owner == k.owner
	})
}

// orderActionLocked is the action Raft's order records for k's generation.
func (p *LivePool) orderActionLocked(k poolKey) ActionRef {
	for _, o := range p.orders[serviceKey{k.key, k.service}] {
		if o.Task == k.task && o.Generation == k.generation && o.Owner == k.owner {
			return o.Action
		}
	}
	return ActionRef{}
}

// olderThanOrderLocked says whether the order lists a newer generation of
// k's task than k's: a generation Raft has moved past and no longer lists
// is not waiting to be ordered, it is gone. A task the order does not know,
// or a newer generation than any listed, may still be ordered: parked.
func (p *LivePool) olderThanOrderLocked(k poolKey) bool {
	for _, o := range p.orders[serviceKey{k.key, k.service}] {
		if o.Task == k.task && o.Generation > k.generation {
			return true
		}
	}
	return false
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
	// serves once SetOrder lists it and is dropped if the order does not.
	Parked Verdict = "parked"
	// Stale: the pool already holds a report of this task generation from
	// this owner that is as new or newer.
	Stale Verdict = "stale"
	// Superseded: the report is of a generation older than the newest one
	// Raft's order lists for the task, and the order does not list it: it is
	// not wanted, and not parked to be found out later. Final for the sender.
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
	if ordered {
		// The generation is one Raft ordered, with the action that minted it:
		// only a report naming that action is of it (an unrelated intent
		// never changes the pair, so a healthy report stays valid).
		if want := p.orderActionLocked(k); want != (ActionRef{}) && (r.Backend.Action == nil || *r.Backend.Action != want) {
			return Refused, "the report does not name the action Raft recorded for this generation"
		}
	} else if p.olderThanOrderLocked(k) {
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
	if !r.Gone && (len(p.last) < maxReports || p.last[k].ID != "") {
		if p.last == nil {
			p.last = map[poolKey]BackendSpec{}
		}
		p.last[k] = r.Backend
	}
	if !ordered {
		return Parked, ""
	}
	return Accepted, ""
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
	for k := range p.last {
		if k.key == key {
			p.dropLastLocked(k, "its ingress is gone")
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
	// Action is the action Raft records as the one that minted the
	// generation; the zero value says the record has none.
	Action ActionRef
}

// SetOrder records the Raft order of (key, service) and prunes its reports
// to it: a report of a generation or owner Raft does not list is dropped (so
// is a stopped one, once it is ranked out). Reports parked before the order
// was known stay when the order lists them.
func (p *LivePool) SetOrder(key, service string, order []Ordered) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.orders == nil {
		p.orders = map[serviceKey][]Ordered{}
	}
	sk := serviceKey{key, service}
	changed := !slices.Equal(p.orders[sk], order)
	if len(order) == 0 {
		delete(p.orders, sk)
	} else {
		p.orders[sk] = slices.Clone(order)
	}
	for k := range p.reports {
		if k.key == key && k.service == service && !p.orderedLocked(k) {
			delete(p.reports, k)
		}
	}
	for k := range p.last {
		if k.key == key && k.service == service && !p.orderedLocked(k) {
			p.dropLastLocked(k, "Raft's order no longer lists it")
		}
	}
	if changed {
		// An order that newly lists a report the pool does not hold: its
		// owner may have lost it (or never got it through), ask for a sync.
		for _, o := range order {
			if _, ok := p.reports[poolKey{key, service, o.Task, o.Generation, o.Owner}]; !ok {
				p.markLostLocked(o.Owner)
			}
		}
	}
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
		absent    bool // held from its last report, the report itself is gone
		pk        poolKey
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
		k := poolKey{key, service, o.Task, o.Generation, o.Owner}
		heldAbsent := false
		if !ok && first {
			// The current generation's report is gone from the pool but its
			// owner was seen alive: keep it as it was, down, until the owner
			// reports again (it is not the owner's end). Settled below, once
			// the task's other generations are known.
			if spec, had := p.last[k]; had {
				r = kept{BackendReport: BackendReport{Backend: spec}}
				ok, down, heldAbsent = true, true, true
			}
		} else if ok {
			if since, held := p.absent[k]; held {
				delete(p.absent, k)
				logsub.Infof(logsub.Ingress, "ingress %s service %s: backend task %s generation %d reported again after %s", key, service, o.Task, o.Generation, time.Since(since).Round(time.Second))
			}
		}
		if !ok || r.Gone && !down {
			continue
		}
		b := r.Backend
		b.Task, b.Generation = o.Task, o.Generation
		b.Revision = max(o.Generation, 1) // a dynamic backend's revision is never below its generation
		if _, seen := byTask[o.Task]; !seen {
			tasks = append(tasks, o.Task)
		}
		byTask[o.Task] = append(byTask[o.Task], entry{b, down || lost != nil && lost(o.Owner), heldAbsent, k})
	}
	var out []BackendSpec
	for _, task := range tasks {
		found := byTask[task]
		// Held from its last report only while no other generation of the
		// task is listed: beside a serving older one the balancer would take
		// the suspended newest first and refuse the older, so it is left out.
		if len(found) > 1 {
			found = slices.DeleteFunc(found, func(e entry) bool {
				if e.absent {
					p.releaseAbsentLocked(e.pk, "another generation of the task is listed")
				}
				return e.absent
			})
		}
		for _, e := range found {
			if _, held := p.absent[e.pk]; e.absent && !held {
				if p.absent == nil {
					p.absent = map[poolKey]time.Time{}
				}
				p.absent[e.pk] = time.Now()
				logsub.Infof(logsub.Ingress, "ingress %s service %s: backend task %s generation %d is held suspended: its report is gone from the pool and owner %x has not reported again", key, service, e.pk.task, e.pk.generation, e.pk.owner[:4])
			}
		}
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
