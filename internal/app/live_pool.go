// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func (r *Runtime) liveBackendsActive() bool {
	return r.Engine().ClusterFeatures().Has(buildinfo.MemberIngressLiveBackendsV1)
}

// currentPeer is the session's peer judged by the cluster view now, both
// ways. A session keeps the policy it was admitted with (Session.Peer): one
// a node opened while it was still joining says it is no member for as long
// as the connection lives, though the node has been promoted since, and one
// admitted as a member stays one after the view stops listing it. A receiver
// of member traffic (backend reports and syncs, hold syncs, the gateway
// grant) asks the view again: promoted is a member at once, and a key the
// view no longer names is refused at once, without waiting for the next
// ReviewMembers run to close its session.
func (r *Runtime) currentPeer(s *sfcp.Session) sfcp.Peer {
	peer := s.Peer()
	current, ok := r.Mesh.Peer(peer.Key)
	if !ok || current.Key != peer.Key {
		peer.Member = false
		return peer
	}
	current.ID = cmp.Or(current.ID, peer.ID)
	return current
}

// backendLostAfter is how long a silent owner keeps its backend (the liveness
// verdict, as for holds).
const backendReportTimeout = holdLostAfter / 10

// liveBackends is the owner side and the gateway side of the live ingress
// backends (ingress.LivePool). While the projection still carries the full
// backend list, an owner derives its reports from it, and a gateway builds the
// pool it serves from the reports ranked by the projection's order; the
// projection's Suspended and BindingRevision are not used. Its Draining is:
// the owner reports that its own generation is being stopped.
type liveBackends struct {
	mu    sync.Mutex
	epoch uint64
	seq   uint64
	sent  map[liveSentKey]liveSent
	// gone are the "gone" reports that did not arrive: sent again with a
	// backoff until delivered, until the backend is reported again, or until
	// the gateway is no longer a member.
	gone map[liveSentKey]liveSent
	rev  map[string]liveRevision
	// checked is when each gateway's held set was last compared with ours
	// (backend-sync probe), and resynced when a snapshot last went out.
	checked  map[[32]byte]time.Time
	resynced map[[32]byte]time.Time
	// asked is when this node, as a gateway, last asked each owner for a sync.
	asked map[[32]byte]time.Time
	// snapshotting are the gateways a snapshot is being sent to right now.
	snapshotting map[[32]byte]bool
	// staged are the snapshot pages this node, as a gateway, has received
	// and not yet applied.
	staged syncStaging
	// gw serializes, per gateway, a report's delivery (from taking its Seq to
	// recording it as sent) against a snapshot (from reading what is expected
	// to its last page): a snapshot never misses a report in flight or stamps
	// an older spec with a newer Seq. One entry per member node.
	gw      map[[32]byte]*sync.Mutex
	dropped droppedRows
	// work is what is waiting to go to each gateway: one worker per gateway
	// drains it, so a slow gateway never holds the pass or the others.
	work map[[32]byte]*gatewayWork
}

// gatewayWork is the latest wanted report per key for one gateway (a newer
// one replaces an older one that has not gone out) and whether a worker runs.
type gatewayWork struct {
	pending map[liveSentKey]pendingReport
	running bool
}

type pendingReport struct {
	spec   ingress.BackendSpec
	gone   bool // the backend is reported stopped (Suspended)
	isGone bool // the key was removed: send a gone report, old is its retry state
	old    liveSent
}

// gateway is the delivery/snapshot lock of one gateway.
func (l *liveBackends) gateway(g [32]byte) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gw == nil {
		l.gw = map[[32]byte]*sync.Mutex{}
	}
	m := l.gw[g]
	if m == nil {
		m = &sync.Mutex{}
		l.gw[g] = m
	}
	return m
}

type liveSentKey struct {
	gateway            [32]byte
	key, service, task string
	generation         uint64
}

type liveSent struct {
	// spec and gone are what was reported: a snapshot rebuilds the reports
	// from them.
	spec   ingress.BackendSpec
	gone   bool
	digest [32]byte
	since  time.Time // the gateway session the report went through
	// failed is set while the last delivery did not arrive: the report is
	// sent again once retryAt has passed, whatever the digest says.
	failed  bool
	retryAt time.Time
	backoff time.Duration
}

const (
	reportRetryFirst = time.Second
	reportRetryMax   = 30 * time.Second
)

type liveRevision struct {
	services []ingress.Service
	revision uint64
}

func (l *liveBackends) next() (epoch, seq uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.epoch == 0 {
		l.epoch = uint64(time.Now().UnixNano())
	}
	l.seq++
	return l.epoch, l.seq
}

// liveOrder is the Raft order of one service of spec: per task the
// generations newest first, tasks in the order the spec lists them. Owner is
// the node Raft committed the task to.
func liveOrder(p control.ResourceProjection, svc ingress.Service) []ingress.Ordered {
	var order []ingress.Ordered
	var tasks []string
	for _, b := range svc.Backends {
		if !slices.Contains(tasks, b.Task) {
			tasks = append(tasks, b.Task)
		}
	}
	for _, task := range tasks {
		var list []ingress.Ordered
		for _, b := range svc.Backends {
			if b.Task == task {
				list = append(list, ingress.Ordered{Task: task, Generation: b.Generation, Owner: p.Goals[task].Goal.Owner, Action: actionOf(b)})
			}
		}
		slices.SortStableFunc(list, func(a, b ingress.Ordered) int { return cmp.Compare(b.Generation, a.Generation) })
		order = append(order, list...)
	}
	return order
}

// liveSpec returns spec with its backends built from the live reports, ranked
// by the Raft order of the projection, and with a binding revision that
// grows with this gateway's own membership changes (never the Raft index).
func (r *Runtime) liveSpec(key string, p control.ResourceProjection, spec ingress.Spec) ingress.Spec {
	return r.liveSpecAs(key, key, p, spec)
}

// liveSpecAs is liveSpec for an instance kept under another key than the
// ingress key its reports name (a placed gateway's grant instance).
func (r *Runtime) liveSpecAs(key, instance string, p control.ResourceProjection, spec ingress.Spec) ingress.Spec {
	spec.Services = slices.Clone(spec.Services)
	kept, hasKept := r.ingress.Kept(instance)
	for at := range spec.Services {
		svc := &spec.Services[at]
		order := liveOrder(p, *svc)
		r.livePool.SetOrder(key, svc.ID, order)
		for _, o := range order {
			if r.ownerLeft(o.Owner) {
				r.livePool.ForgetOwner(o.Owner)
			}
		}
		backends := r.livePool.Rank(key, svc.ID, order, r.holdHolderLost)
		if hasKept {
			reported := func(of []ingress.Ordered) bool { return r.livePool.Reported(key, svc.ID, of) }
			backends = withUnreported(backends, svc.ID, order, kept, reported, r.holdHolderLost)
		}
		svc.Backends = backends
		r.noteEmptyService(key, instance, svc.ID, order, len(backends), hasKept)
	}
	spec.BindingRevision = r.liveBackends.revision(instance, spec.Services, kept.BindingRevision, kept.Services, hasKept)
	return spec
}

// ownerLeft says whether owner is no longer a member of the cluster (not this
// node, not a known member peer): what is held suspended for it is dropped,
// where an owner that is only disconnected stays held until it returns.
func (r *Runtime) ownerLeft(owner [32]byte) bool {
	if owner == r.commandIdentity().Public {
		return false
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(owner))
	return !ok || !peer.Member
}

// withUnreported adds to backends, the reported ones of service, what the
// listener serves from now (kept) for as long as an owner has not spoken (a
// gateway that just restarted, an owner that has not reported yet): a listener
// switches when a report arrives or the owner is lost. Each task waits for its
// own owner, so the first owner's report does not take the others' backends
// away. The result is in the order of the tasks.
func withUnreported(backends []ingress.BackendSpec, service string, order []ingress.Ordered, kept ingress.Spec, reported func([]ingress.Ordered) bool, lost func([32]byte) bool) []ingress.BackendSpec {
	silent := func(of []ingress.Ordered) bool {
		return !reported(of) && !slices.ContainsFunc(of, func(o ingress.Ordered) bool { return lost(o.Owner) })
	}
	at := slices.IndexFunc(kept.Services, func(s ingress.Service) bool { return s.ID == service })
	if at < 0 {
		return backends
	}
	held := kept.Services[at].Backends
	if len(backends) == 0 && silent(order) {
		return held
	}
	rank := map[string]int{}
	for n, o := range order {
		if _, seen := rank[o.Task]; seen {
			continue
		}
		rank[o.Task] = n
		if !silent(slices.DeleteFunc(slices.Clone(order), func(other ingress.Ordered) bool { return other.Task != o.Task })) {
			continue
		}
		for _, b := range held {
			if b.Task == o.Task {
				backends = append(backends, b)
			}
		}
	}
	slices.SortStableFunc(backends, func(a, b ingress.BackendSpec) int { return cmp.Compare(rank[a.Task], rank[b.Task]) })
	return backends
}

// noteEmptyService logs, once per change of reason, why a listener serves a
// service with no backend: the owners have not reported, or reported only
// what is gone. A service with backends clears it.
func (r *Runtime) noteEmptyService(key, instance, service string, order []ingress.Ordered, n int, hasKept bool) {
	logKey := "live-empty/" + instance + "/" + service
	if n > 0 || len(order) == 0 {
		logsub.ClearChanged(logsub.Ingress, logKey)
		return
	}
	var owners []string
	for _, o := range order {
		owners = append(owners, fmt.Sprintf("%s generation %d (owner %x)", o.Task, o.Generation, o.Owner[:4]))
	}
	if r.livePool.Reported(key, service, order) {
		logsub.Changed(logsub.Ingress, logKey, "ingress %s service %s serves no backend: the owners' reports (%s) are all down, draining or gone", instance, service, strings.Join(owners, ", "))
		return
	}
	logsub.Changed(logsub.Ingress, logKey, "ingress %s service %s serves no backend: no report yet from the owners of %s (nothing kept: %t)", instance, service, strings.Join(owners, ", "), !hasKept)
}

// revision gives the binding revision for services: unchanged membership keeps
// the revision, a change takes a larger one. It starts above both the kept
// record's revision and this boot's time in nanoseconds, so a restarted
// gateway never goes backwards (the manager refuses that as a resurrection).
func (l *liveBackends) revision(key string, services []ingress.Service, keptRevision uint64, keptServices []ingress.Service, hasKept bool) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.epoch == 0 {
		l.epoch = uint64(time.Now().UnixNano())
	}
	if l.rev == nil {
		l.rev = map[string]liveRevision{}
	}
	last, ok := l.rev[key]
	if ok && reflect.DeepEqual(last.services, services) {
		return last.revision
	}
	if !ok && hasKept && keptRevision != 0 && reflect.DeepEqual(keptServices, services) {
		// A restarted gateway whose set did not change keeps the record's
		// revision: nothing to update.
		l.rev[key] = liveRevision{services: slices.Clone(services), revision: keptRevision}
		return keptRevision
	}
	next := max(l.epoch, keptRevision+1)
	if ok {
		next = max(next, last.revision+1)
	}
	l.rev[key] = liveRevision{services: slices.Clone(services), revision: next}
	return next
}

// prune forgets the binding revision of every ingress key that is no longer
// wanted here. A key that comes back starts above this boot's epoch, so it
// never goes backwards.
func (l *liveBackends) prune(wanted map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.rev {
		if !wanted[k] {
			delete(l.rev, k)
		}
	}
}

// ownedBackend is one backend of a dynamic ingress goal whose task this node
// owns: what the node reports to the ingress's gateway and what it may let a
// placed gateway connect to.
type ownedBackend struct {
	Key     string // the ingress key
	Gateway [32]byte
	Tenant  string
	App     string
	Service string
	Backend ingress.BackendSpec
	// ViaGrant: the goal's owner is an ingress-only gateway node, which
	// reaches the backend through this node's grant, never by address.
	ViaGrant bool
}

// ownedBackends is the one filter of "the live backends this node runs": the
// backends of every dynamic ingress goal whose task Raft assigned to self.
// reportLiveBackends and the backend grant table both start from it, so a
// reported backend and a connectable one cannot drift apart.
func ownedBackends(p control.ResourceProjection, self [32]byte) []ownedBackend {
	var out []ownedBackend
	for key, g := range p.Goals {
		if g.Ingress == nil || !g.Ingress.DynamicBackends {
			continue
		}
		for _, svc := range g.Ingress.Services {
			for _, b := range svc.Backends {
				if p.Goals[b.Task].Goal.Owner != self {
					continue
				}
				out = append(out, ownedBackend{key, g.Goal.Owner, g.Ingress.Tenant, g.Ingress.App, svc.ID, b, g.Ingress.ViaGrant})
			}
		}
	}
	return out
}

// reportLiveBackends sends the backends of the tasks this node owns to the
// gateways of the ingresses that follow them, when they changed or the
// gateway's session is new (it lost its pool).
func (r *Runtime) reportLiveBackends(s state.State, p control.ResourceProjection) {
	if !r.liveBackendsActive() {
		return
	}
	self := r.commandIdentity().Public
	seen := map[liveSentKey]bool{}
	placed := r.grants.table.Load()
	for _, o := range append(ownedBackends(p, self), r.heldBackends(s, p, self)...) {
		k := liveSentKey{o.Gateway, o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
		seen[k] = true
		report := o.Backend
		if o.ViaGrant {
			// The goal's owner is a gateway-only node: no address, the grant.
			report = grantedBackend(o, self)
		}
		r.queueReport(self, k, pendingReport{spec: report, gone: o.Backend.Suspended})
		// A gateway placed for the app but not its goal's owner gets the
		// backend without its address: it connects through the grant.
		for _, gw := range placed.gateways(o.Tenant, o.App) {
			if gw == o.Gateway || gw == self {
				continue
			}
			gk := liveSentKey{gw, o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
			seen[gk] = true
			r.queueReport(self, gk, pendingReport{spec: grantedBackend(o, self), gone: o.Backend.Suspended})
		}
	}
	r.liveBackends.mu.Lock()
	var gone []liveSentKey
	for k := range r.liveBackends.sent {
		if !seen[k] {
			gone = append(gone, k)
			delete(r.liveBackends.sent, k)
		}
	}
	r.liveBackends.mu.Unlock()
	for _, k := range gone {
		r.queueReport(self, k, pendingReport{isGone: true})
	}
	r.retryGone(seen)
	r.verifyGateways()
	r.requestSyncs()
}

// liveReportBackend is the backend as its owner reports it: the projection's
// Suspended (reported as Gone) and Revision are not sent. Draining is the
// owner's own fact: the retirement wave stops this task generation
// (RetirementView.Drains). The gateway needs it to acknowledge the drain,
// which gates the task's stop; Rank drains older generations on top of it.
func liveReportBackend(b ingress.BackendSpec) ingress.BackendSpec {
	b.Suspended, b.Revision = false, 0
	return b
}

// queueReport hands a report to the gateway's worker and returns at once. A
// report to this node's own pool is local and goes in line.
func (r *Runtime) queueReport(self [32]byte, k liveSentKey, p pendingReport) {
	if k.gateway == self {
		r.runPending(k, p)
		return
	}
	l := &r.liveBackends
	l.mu.Lock()
	if l.work == nil {
		l.work = map[[32]byte]*gatewayWork{}
	}
	w := l.work[k.gateway]
	if w == nil {
		w = &gatewayWork{pending: map[liveSentKey]pendingReport{}}
		l.work[k.gateway] = w
	}
	w.pending[k] = p
	start := !w.running
	w.running = true
	l.mu.Unlock()
	if start {
		go r.drainGateway(k.gateway)
	}
}

func (r *Runtime) runPending(k liveSentKey, p pendingReport) {
	if p.isGone {
		r.sendGone(k, p.old)
		return
	}
	r.sendLiveBackend(k, p.spec, p.gone)
}

// drainGateway sends what is queued for one gateway until nothing is left.
func (r *Runtime) drainGateway(gateway [32]byte) {
	l := &r.liveBackends
	for {
		l.mu.Lock()
		w := l.work[gateway]
		if w == nil || len(w.pending) == 0 || r.ctx.Err() != nil {
			delete(l.work, gateway)
			l.mu.Unlock()
			return
		}
		take := w.pending
		w.pending = map[liveSentKey]pendingReport{}
		l.mu.Unlock()
		for k, p := range take {
			r.runPending(k, p)
		}
	}
}

func (r *Runtime) sendLiveBackend(k liveSentKey, b ingress.BackendSpec, gone bool) {
	b = liveReportBackend(b)
	raw, _ := json.Marshal(struct {
		B    ingress.BackendSpec
		Gone bool
	}{b, gone})
	digest := sha256.Sum256(raw)
	var since time.Time
	if t, connected := r.Mesh.ConnectedSince(sfcp.Identity(k.gateway)); connected {
		since = t
	}
	r.liveBackends.mu.Lock()
	if r.liveBackends.sent == nil {
		r.liveBackends.sent = map[liveSentKey]liveSent{}
	}
	old, had := r.liveBackends.sent[k]
	if had && old.digest == digest && old.since.Equal(since) && (!old.failed || time.Now().Before(old.retryAt)) {
		r.liveBackends.mu.Unlock()
		return
	}
	r.liveBackends.mu.Unlock()
	lock := r.liveBackends.gateway(k.gateway)
	lock.Lock()
	defer lock.Unlock()
	err := r.deliverBackend(k, b, gone)
	entry := liveSent{spec: b, gone: gone, digest: digest, since: since}
	r.liveBackends.mu.Lock()
	if err != nil {
		entry.failed, entry.backoff = true, reportRetryFirst
		if had && old.failed && old.digest == digest {
			entry.backoff = min(old.backoff*2, reportRetryMax)
		}
		entry.retryAt = time.Now().Add(entry.backoff)
		time.AfterFunc(entry.backoff, r.wakeModules)
		logsub.Changed(logsub.Ingress, liveReportLogKey(k), "backend report of %s task %s generation %d to gateway %x is not settled (sent again with backoff): %v", k.key, k.task, k.generation, k.gateway[:4], err)
	} else if had && old.failed {
		logsub.ClearChanged(logsub.Ingress, liveReportLogKey(k))
		logsub.Infof(logsub.Ingress, "backend report of %s task %s generation %d to gateway %x arrived after earlier failures", k.key, k.task, k.generation, k.gateway[:4])
	}
	r.liveBackends.sent[k] = entry
	r.liveBackends.mu.Unlock()
}

// goneDelivery is what a gone report's delivery came to. One the gateway
// parks is delivered: its order does not name the task (any more), and it
// serves only what its order lists.
func goneDelivery(err error) error {
	if errors.Is(err, errReportParked) {
		return nil
	}
	return err
}

// sendGone delivers a gone report; a failure is kept to be sent again.
func (r *Runtime) sendGone(k liveSentKey, old liveSent) {
	lock := r.liveBackends.gateway(k.gateway)
	lock.Lock()
	defer lock.Unlock()
	err := goneDelivery(r.deliverBackend(k, ingress.BackendSpec{}, true))
	r.liveBackends.mu.Lock()
	defer r.liveBackends.mu.Unlock()
	if err == nil {
		if _, held := r.liveBackends.gone[k]; held {
			delete(r.liveBackends.gone, k)
			logsub.ClearChanged(logsub.Ingress, liveReportLogKey(k))
		}
		return
	}
	if r.liveBackends.gone == nil {
		r.liveBackends.gone = map[liveSentKey]liveSent{}
	}
	backoff := reportRetryFirst
	if old.failed {
		backoff = min(old.backoff*2, reportRetryMax)
	}
	r.liveBackends.gone[k] = liveSent{failed: true, backoff: backoff, retryAt: time.Now().Add(backoff)}
	logsub.Changed(logsub.Ingress, liveReportLogKey(k), "gone report of %s task %s generation %d to gateway %x did not arrive (sent again with backoff): %v", k.key, k.task, k.generation, k.gateway[:4], err)
	time.AfterFunc(backoff, r.wakeModules)
}

// retryGone sends the gone reports that failed again once their backoff
// passed, and forgets those whose backend is reported again (seen) or whose
// gateway is no longer a member.
func (r *Runtime) retryGone(seen map[liveSentKey]bool) {
	now := time.Now()
	r.liveBackends.mu.Lock()
	var due []liveSentKey
	var olds []liveSent
	for k, e := range r.liveBackends.gone {
		peer, ok := r.Mesh.Peer(sfcp.Identity(k.gateway))
		if seen[k] || !ok || !peer.Member {
			delete(r.liveBackends.gone, k)
			logsub.ClearChanged(logsub.Ingress, liveReportLogKey(k))
			continue
		}
		if !now.Before(e.retryAt) {
			due = append(due, k)
			olds = append(olds, e)
		}
	}
	r.liveBackends.mu.Unlock()
	self := r.commandIdentity().Public
	for n, k := range due {
		r.queueReport(self, k, pendingReport{isGone: true, old: olds[n]})
	}
}

func liveReportLogKey(k liveSentKey) string {
	return fmt.Sprintf("live-report/%x/%s/%s/%s/%d", k.gateway[:8], k.key, k.service, k.task, k.generation)
}

// deliverBackend sends one report and says why it did not arrive: a report
// lost without a trace left a gateway with no backends for good.
func (r *Runtime) deliverBackend(k liveSentKey, b ingress.BackendSpec, gone bool) error {
	epoch, seq := r.liveBackends.next()
	if r.afterSeq != nil {
		r.afterSeq(k)
	}
	report := ingress.BackendReport{Key: k.key, Service: k.service, Task: k.task, Generation: k.generation, Owner: r.commandIdentity().Public, Epoch: epoch, Seq: seq, Backend: b, Gone: gone}
	if k.gateway == report.Owner {
		if !r.livePool.Accept(report) {
			return errors.New("this node's own pool refused the report")
		}
		return nil
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(k.gateway))
	if !ok {
		return errors.New("the gateway is not a known peer")
	}
	if !peer.Member {
		return errors.New("the gateway is not a member")
	}
	ctx, cancel := context.WithTimeout(r.ctx, backendReportTimeout)
	defer cancel()
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	if !canSync(session) {
		// No older report kind to fall back on: a gateway that does not take
		// backend-sync is an error, and the report is sent again with backoff.
		return errors.New("the gateway does not take backend-sync")
	}
	// The answered channel: the gateway says what its pool did with the
	// report, so a refusal comes back with its reason.
	return r.syncBackend(ctx, session, report)
}

// actionOf is the action recorded for a backend's task generation, zero when
// the claim has none.
func actionOf(b ingress.BackendSpec) ingress.ActionRef {
	if b.Action == nil {
		return ingress.ActionRef{}
	}
	return *b.Action
}
