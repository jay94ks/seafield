// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// maxBackendReport bounds one backend report on the wire.
const maxBackendReport = 8 << 10

func (r *Runtime) liveBackendsActive() bool {
	return r.Engine().ClusterFeatures().Has(buildinfo.MemberIngressLiveBackendsV1)
}

// receiveBackendReport is the gateway side of a KindBackendReport: the node
// running a task reports its backend. Only a cluster member may report, and
// only as itself (the report's Owner is the session's peer, never taken from
// the body). Which generations count is decided when the pool is ranked
// against the order Raft keeps, not here.
func (r *Runtime) receiveBackendReport(s *sfcp.Session, raw []byte) error {
	peer := s.Peer()
	var report ingress.BackendReport
	if !r.liveBackendsActive() || !peer.Member || len(raw) > maxBackendReport || json.Unmarshal(raw, &report) != nil {
		return sfcp.ErrAdmission
	}
	report.Owner = peer.Key
	if !r.livePool.Accept(report) {
		return sfcp.ErrAdmission
	}
	return nil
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
	rev   map[string]liveRevision
}

type liveSentKey struct {
	gateway            [32]byte
	key, service, task string
	generation         uint64
}

type liveSent struct {
	digest [32]byte
	since  time.Time // the gateway session the report went through
}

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
				list = append(list, ingress.Ordered{Task: task, Generation: b.Generation, Owner: p.Goals[task].Goal.Owner})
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
		backends := r.livePool.Rank(key, svc.ID, order, r.holdHolderLost)
		// Make before break: until an owner has reported (a gateway that just
		// restarted, an owner that has not spoken yet), keep what the listener
		// serves from now; switch when a report arrives or the owners are lost.
		if hasKept && len(backends) == 0 && !r.livePool.Reported(key, svc.ID, order) && !slices.ContainsFunc(order, func(o ingress.Ordered) bool { return r.holdHolderLost(o.Owner) }) {
			for _, k := range kept.Services {
				if k.ID == svc.ID {
					backends = k.Backends
				}
			}
		}
		svc.Backends = backends
	}
	spec.BindingRevision = r.liveBackends.revision(instance, spec.Services, kept.BindingRevision, kept.Services, hasKept)
	return spec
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
func (r *Runtime) reportLiveBackends(p control.ResourceProjection) {
	if !r.liveBackendsActive() {
		return
	}
	self := r.commandIdentity().Public
	seen := map[liveSentKey]bool{}
	placed := r.grants.table.Load()
	for _, o := range ownedBackends(p, self) {
		k := liveSentKey{o.Gateway, o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
		seen[k] = true
		report := o.Backend
		if o.ViaGrant {
			// The goal's owner is a gateway-only node: no address, the grant.
			report = grantedBackend(o, self)
		}
		r.sendLiveBackend(k, report, o.Backend.Suspended)
		// A gateway placed for the app but not its goal's owner gets the
		// backend without its address: it connects through the grant.
		for _, gw := range placed.gateways(o.Tenant, o.App) {
			if gw == o.Gateway || gw == self {
				continue
			}
			gk := liveSentKey{gw, o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
			seen[gk] = true
			r.sendLiveBackend(gk, grantedBackend(o, self), o.Backend.Suspended)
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
		r.deliverBackend(k, ingress.BackendSpec{}, true)
	}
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
	if had && old.digest == digest && old.since.Equal(since) {
		r.liveBackends.mu.Unlock()
		return
	}
	r.liveBackends.sent[k] = liveSent{digest, since}
	r.liveBackends.mu.Unlock()
	r.deliverBackend(k, b, gone)
}

func (r *Runtime) deliverBackend(k liveSentKey, b ingress.BackendSpec, gone bool) {
	epoch, seq := r.liveBackends.next()
	report := ingress.BackendReport{Key: k.key, Service: k.service, Task: k.task, Generation: k.generation, Owner: r.commandIdentity().Public, Epoch: epoch, Seq: seq, Backend: b, Gone: gone}
	if k.gateway == report.Owner {
		r.livePool.Accept(report)
		return
	}
	raw, err := json.Marshal(report)
	peer, ok := r.Mesh.Peer(sfcp.Identity(k.gateway))
	if err != nil || !ok || !peer.Member {
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, backendReportTimeout)
	defer cancel()
	if session, err := r.Mesh.Dial(ctx, peer); err == nil {
		_ = session.Report(ctx, sfcp.KindBackendReport, raw)
	}
}
