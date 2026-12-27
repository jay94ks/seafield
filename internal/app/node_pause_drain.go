// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Before the pause stops a container that a listener sends requests to, the
// container's backends are reported gone, so the gateways give it nothing
// new, and the stop waits for the requests already on it. A backend with a
// copy on another server is suspended when the pause begins, the only one
// right before its own stop. No gateway cuts the requests of a suspended
// backend: this server holds the limits, the same as a deploy's.
const (
	methodBackendRequests = "backend-requests"
	// pauseBound is how long a pause waits in all.
	pauseBound = 10 * time.Minute
	// pauseAnswer is how long a gateway has to suspend the backend.
	pauseAnswer = 10 * time.Second
	pauseAsk    = 2 * time.Second
)

type backendRequests struct {
	Schema   int
	Backends []ingress.BackendAsk
}

type backendLoads struct {
	Schema   int
	Backends []ingress.BackendLoad
}

// copyElsewhere reports whether a listener that follows task has a backend of
// the same service on another server that is not paused.
func copyElsewhere(p control.ResourceProjection, self [32]byte, paused func(node string) bool, task string) bool {
	for _, g := range p.Goals {
		if g.Ingress == nil || !g.Ingress.DynamicBackends {
			continue
		}
		for _, svc := range g.Ingress.Services {
			if !slices.ContainsFunc(svc.Backends, func(b ingress.BackendSpec) bool { return b.Task == task }) {
				continue
			}
			if slices.ContainsFunc(svc.Backends, func(b ingress.BackendSpec) bool {
				return p.Goals[b.Task].Goal.Owner != self && !paused(b.Node)
			}) {
				return true
			}
		}
	}
	return false
}

// gatewayWait is what one row waits for from each gateway.
type gatewayWait map[[32]byte][]ingress.BackendAsk

// gatewayAsks are the backends of the tasks and the gateways that carry each.
func (r *Runtime) gatewayAsks(p control.ResourceProjection, tasks map[string]bool) gatewayWait {
	waiting := gatewayWait{}
	placed := r.grants.table.Load()
	for _, o := range ownedBackends(p, r.commandIdentity().Public) {
		if !tasks[o.Backend.Task] {
			continue
		}
		ask := ingress.BackendAsk{Key: o.Key, Service: o.Service, Task: o.Backend.Task, Generation: o.Backend.Generation}
		for _, gateway := range append([][32]byte{o.Gateway}, placed.gateways(o.Tenant, o.App)...) {
			if !slices.Contains(waiting[gateway], ask) {
				waiting[gateway] = append(waiting[gateway], ask)
			}
		}
	}
	return waiting
}

// copiedTasks are the asked tasks whose service every gateway that carries it
// can serve from a healthy backend of another server. A gateway that does not
// answer means no copy.
func copiedTasks(waiting gatewayWait, answers map[[32]byte][]ingress.BackendLoad) map[string]bool {
	carried, lacks := map[string]bool{}, map[string]bool{}
	for gateway, asked := range waiting {
		got := answers[gateway]
		if len(got) != len(asked) {
			for _, a := range asked {
				lacks[a.Task] = true
			}
			continue
		}
		for n, l := range got {
			if !l.Carried {
				continue
			}
			carried[asked[n].Task] = true
			if !l.Another {
				lacks[asked[n].Task] = true
			}
		}
	}
	for task := range lacks {
		delete(carried, task)
	}
	return carried
}

// healthyCopies asks the gateways which of tasks have a copy that serves,
// among those the projection shows one on a server that is not paused.
func (r *Runtime) healthyCopies(ctx context.Context, p control.ResourceProjection, paused func(node string) bool, tasks []string) map[string]bool {
	self := r.commandIdentity().Public
	want := map[string]bool{}
	for _, task := range tasks {
		if task != "" && copyElsewhere(p, self, paused, task) {
			want[task] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	waiting := r.gatewayAsks(p, want)
	return copiedTasks(waiting, r.askGateways(ctx, p, waiting))
}

// askGateways asks every gateway of waiting at once; one that does not answer
// is left out.
func (r *Runtime) askGateways(ctx context.Context, p control.ResourceProjection, waiting gatewayWait) map[[32]byte][]ingress.BackendLoad {
	answers := map[[32]byte][]ingress.BackendLoad{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for gateway, asks := range waiting {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var got []ingress.BackendLoad
			for part := range slices.Chunk(asks, ingress.MaxBackendAsks) {
				loads, err := r.askBackendRequests(ctx, p, gateway, part)
				if err != nil {
					logsub.Changed(logsub.Engine, fmt.Sprintf("node-pause-gateway/%x", gateway[:8]), "node pause: gateway %x: %v", gateway[:4], err)
					return
				}
				got = append(got, loads...)
			}
			mu.Lock()
			defer mu.Unlock()
			answers[gateway] = got
		}()
	}
	wg.Wait()
	return answers
}

// ownTask reports whether Raft gave a task to owner.
func ownTask(p control.ResourceProjection, owner [32]byte) func(string) bool {
	return func(task string) bool { return p.Goals[task].Goal.Owner == owner }
}

// drainedBy removes from waiting the gateways that are done: every asked
// backend is suspended and has no ordinary request. heard is when each last
// answered with them suspended (begun until it has): a gateway silent for
// pauseAnswer since is dropped and returned in silent.
func drainedBy(waiting gatewayWait, answers map[[32]byte][]ingress.BackendLoad, heard map[[32]byte]time.Time, begun, now time.Time) (silent [][32]byte) {
	for gateway, asked := range waiting {
		got := answers[gateway]
		applied := len(got) == len(asked) && !slices.ContainsFunc(got, func(l ingress.BackendLoad) bool { return !l.Applied })
		if applied {
			heard[gateway] = now
			if !slices.ContainsFunc(got, func(l ingress.BackendLoad) bool { return l.Requests > 0 }) {
				delete(waiting, gateway)
			}
			continue
		}
		last, ok := heard[gateway]
		if !ok {
			last = begun
		}
		if now.Sub(last) >= pauseAnswer {
			delete(waiting, gateway)
			silent = append(silent, gateway)
		}
	}
	return silent
}

// drainPauseRow takes row i off the gateways and waits for its requests. It
// reports false when the pause is over meanwhile and the row must not stop.
func (r *Runtime) drainPauseRow(ctx context.Context, rec *pauseRecord, i int) (bool, error) {
	row := &rec.Rows[i]
	if row.Task == "" || row.State != pausePending || !r.liveBackendsActive() {
		return true, nil
	}
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return false, err
	}
	p, err := r.controlPolicy.BorrowedProjection(v.State)
	if err != nil {
		return false, err
	}
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return false, err
	}
	waiting := r.gatewayAsks(p, map[string]bool{row.Task: true})
	if len(waiting) == 0 {
		return true, nil
	}
	node := r.installation.record.Root.Self.ID
	another, limit := ingress.LeaveLimits()
	// Asked before the row is taken off, and again at its turn: a copy
	// counts only while it serves.
	if r.healthyCopies(ctx, p, func(n string) bool { return n != "" && d.Pause(n).Enabled }, []string{row.Task})[row.Task] {
		limit = another
	}
	if row.Off == 0 {
		row.Off = time.Now().Unix()
		if err := r.savePause(*rec); err != nil {
			return false, err
		}
		r.wakeModules()
	}
	off, begun := time.Unix(row.Off, 0), time.Now()
	until := off.Add(limit)
	if end := time.Unix(d.Pause(node).At, 0).Add(pauseBound); end.Before(until) {
		until = end
	}
	logsub.Infof(logsub.Engine, "node pause: task %s: waiting for its requests on %d gateway(s), at most %s", row.Task, len(waiting), time.Until(until).Round(time.Second))
	heard := map[[32]byte]time.Time{}
	for {
		mark, err := r.pauseMark(ctx, node)
		if err != nil {
			return false, err
		}
		if !mark.Enabled || mark.Revision != rec.Revision {
			return false, nil
		}
		answers := r.askGateways(ctx, p, waiting)
		for _, gateway := range drainedBy(waiting, answers, heard, begun, time.Now()) {
			logsub.Warnf(logsub.Engine, "node pause: task %s: gateway %x does not answer; going on without it", row.Task, gateway[:4])
		}
		if len(waiting) == 0 {
			return true, nil
		}
		if !time.Now().Before(until) {
			logsub.Warnf(logsub.Engine, "node pause: task %s: the wait for its requests is over; %d gateway(s) still have some, which the stop cuts", row.Task, len(waiting))
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (r *Runtime) pauseMark(ctx context.Context, node string) (membership.Pause, error) {
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return membership.Pause{}, err
	}
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return membership.Pause{}, err
	}
	return d.Pause(node), nil
}

func (r *Runtime) askBackendRequests(ctx context.Context, p control.ResourceProjection, gateway [32]byte, asks []ingress.BackendAsk) ([]ingress.BackendLoad, error) {
	if gateway == r.commandIdentity().Public {
		if r.ingress == nil {
			return nil, sfcp.ErrAdmission
		}
		return r.ingress.BackendLoad(asks, ownTask(p, gateway)), nil
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(gateway))
	if !ok || !peer.Member {
		return nil, sfcp.ErrAdmission
	}
	raw, err := json.Marshal(backendRequests{Schema: 1, Backends: asks})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, pauseAsk)
	defer cancel()
	reply, err := cluster.CallManagement(ctx, r.Mesh, r.Identity, r.controlPolicy.Cluster, peer, cluster.ManagementRequest{Method: methodBackendRequests, Input: raw})
	if err != nil {
		return nil, err
	}
	got, err := schema.Decode[backendLoads](reply.Data)
	if err != nil {
		return nil, err
	}
	return got.Backends, nil
}

// nodeReadBackendRequests answers a server about its own tasks' backends.
func (r *Runtime) nodeReadBackendRequests(ctx context.Context, method, key string, input []byte, v cluster.View) (json.RawMessage, error) {
	caller, err := identity.ParseKey(key)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	q, err := schema.Decode[backendRequests](input)
	if err != nil || q.Schema != 1 || len(q.Backends) > ingress.MaxBackendAsks || r.ingress == nil {
		return nil, sfcp.ErrAdmission
	}
	p, err := r.controlPolicy.BorrowedProjection(v.State)
	if err != nil {
		return nil, err
	}
	for _, a := range q.Backends {
		if p.Goals[a.Task].Goal.Owner != caller {
			return nil, sfcp.ErrAdmission
		}
	}
	return json.Marshal(backendLoads{Schema: 1, Backends: r.ingress.BackendLoad(q.Backends, ownTask(p, caller))})
}
