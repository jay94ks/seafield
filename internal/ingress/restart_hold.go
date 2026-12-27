// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// While a node restarts its sfcd (a package upgrade, a service restart) there
// is no path to the containers on it, although they run. A node that stops on
// purpose says so ("shutdown") when its connection ends; from then on, for
// restartHold, a new request whose service has no healthy backend waits for
// the backend instead of answering 503, and a request that failed before a
// byte went to the container waits once. The wait ends when the backend
// answers again (the health verdict wakes it), when the hold is over, when the
// route's time is up or when the client leaves. A node that dies without
// saying so, the drain, a maintenance mode and a disabled slot answer as
// before.

// restartHold is the longest a request waits for a node that said it shuts
// down (a variable only for tests).
var restartHold = 10 * time.Second

// restartGrace is how long a request that a node refused or could not be
// reached waits for that node's word that it shuts down: a node stops handing
// out access before it closes its connections.
const restartGrace = time.Second

// restartRelease spreads the waiting requests over this long once the backend
// is back, in the order they arrived, so the restarted container is not hit by
// all of them at once.
const restartRelease = 400 * time.Millisecond

// restartWindow is one node's hold: when it ends and what it held.
type restartWindow struct {
	until   time.Time
	held    int
	refused int
}

// restartBook is the nodes that said they shut down, under its own lock.
type restartBook struct {
	mu    sync.Mutex
	nodes map[string]*restartWindow
}

// NodeShutdown notes that node said it shuts down: its backends hold new
// requests for restartHold. A second word inside the hold does not extend it.
func (m *Manager) NodeShutdown(node string) {
	if node == "" {
		return
	}
	now := time.Now()
	m.restarts.mu.Lock()
	if m.restarts.nodes == nil {
		m.restarts.nodes = map[string]*restartWindow{}
	}
	if w := m.restarts.nodes[node]; w != nil && now.Before(w.until) {
		m.restarts.mu.Unlock()
		return
	}
	m.restarts.nodes[node] = &restartWindow{until: now.Add(restartHold)}
	m.restarts.mu.Unlock()
	time.AfterFunc(restartHold, func() { m.endRestart(node) })
	// A request that was refused by this node just before its word came is
	// waiting for it (restartGrace): it looks again now.
	m.mu.Lock()
	instances := make([]*instance, 0, len(m.instances))
	for _, i := range m.instances {
		instances = append(instances, i)
	}
	m.mu.Unlock()
	for _, i := range instances {
		// Under i.mu, so that a request between the question whether a node
		// restarts and its place in the line either sees the window or is
		// woken.
		i.mu.Lock()
		i.restart.wake()
		i.mu.Unlock()
	}
}

// endRestart ends the hold of node with one line when it held or refused.
func (m *Manager) endRestart(node string) {
	m.restarts.mu.Lock()
	w := m.restarts.nodes[node]
	if w == nil || time.Now().Before(w.until) {
		m.restarts.mu.Unlock()
		return
	}
	delete(m.restarts.nodes, node)
	held, refused := w.held, w.refused
	m.restarts.mu.Unlock()
	if held != 0 || refused != 0 {
		logsub.WaitExit(logsub.Ingress, "restart-hold/"+node, "ingress: the hold for node %s ended: %d request(s) were held, %d refused over the queue limit", node, held, refused)
	}
}

// restartDeadline is when the hold of node ends, if it is on now.
func (m *Manager) restartDeadline(node string) (time.Time, bool) {
	m.restarts.mu.Lock()
	defer m.restarts.mu.Unlock()
	if w := m.restarts.nodes[node]; w != nil && time.Now().Before(w.until) {
		return w.until, true
	}
	return time.Time{}, false
}

// count adds one held or refused request to node's hold; the first held one
// writes the line that the hold started.
func (m *Manager) countRestart(node string, refused bool) {
	m.restarts.mu.Lock()
	w := m.restarts.nodes[node]
	first := false
	if w != nil {
		if refused {
			w.refused++
		} else {
			w.held++
			first = w.held == 1
		}
	}
	m.restarts.mu.Unlock()
	if first {
		logsub.WaitEnter(logsub.Ingress, "restart-hold/"+node, "ingress: node %s said it shuts down: new requests to its backends are held for up to %s", node, restartHold)
	}
}

// restartHolds are one ingress's waiting requests in the order they arrived.
type restartHolds struct {
	mu      sync.Mutex
	seq     uint64
	tickets []uint64
	// turned and stops are, per ticket, what the tree has done to the route
	// of the request and the channel that ends its wait.
	turned map[uint64]func() int
	stops  map[uint64]chan struct{}
	ch     atomic.Pointer[chan struct{}]
}

func (h *restartHolds) channel() chan struct{} {
	for {
		if p := h.ch.Load(); p != nil {
			return *p
		}
		c := make(chan struct{})
		if h.ch.CompareAndSwap(nil, &c) {
			return c
		}
	}
}

// wake lets every waiting request look again.
func (h *restartHolds) wake() {
	h.mu.Lock()
	n := len(h.tickets)
	h.mu.Unlock()
	if n == 0 {
		return
	}
	if old := h.ch.Swap(nil); old != nil {
		close(*old)
	}
}

// join puts a request last in the line. Its wait ends at once when stop is
// closed: the address it was sent to no longer serves its app (turned says so).
func (h *restartHolds) join(turned func() int) (ticket uint64, waiting int, stop <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	h.tickets = append(h.tickets, h.seq)
	c := make(chan struct{})
	if h.stops == nil {
		h.stops, h.turned = map[uint64]chan struct{}{}, map[uint64]func() int{}
	}
	h.stops[h.seq], h.turned[h.seq] = c, turned
	return h.seq, len(h.tickets), c
}

// dropStopped ends the wait of every request whose address was turned off. The
// instance's loop calls it with its own state, so an address turned off ends
// the requests held for it within the loop's step, not after the hold.
func (h *restartHolds) dropStopped() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for t, turned := range h.turned {
		if turned != nil && turned() == routeStopped {
			close(h.stops[t])
			delete(h.turned, t)
		}
	}
}

// rank is how many requests that arrived earlier still wait.
func (h *restartHolds) rank(ticket uint64) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	for n, t := range h.tickets {
		if t == ticket {
			return n
		}
	}
	return 0
}

func (h *restartHolds) leave(ticket uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.stops, ticket)
	delete(h.turned, ticket)
	for n, t := range h.tickets {
		if t == ticket {
			h.tickets = append(h.tickets[:n], h.tickets[n+1:]...)
			return
		}
	}
}

// restartingLocked is the latest end of the hold of a node that carries a
// backend of service that is down or suspended with its owner lost (a backend
// that is up but full is not waited for); false when none does. i.mu is held.
func (i *instance) restartingLocked(service string, down BackendLease) (time.Time, string, bool) {
	var until time.Time
	var node string
	for _, b := range i.record.Balances[service].Backends {
		declared, exists := backendByID(i.record.Spec, b.Spec.ID, b.Spec.Generation)
		if !exists || b.Spec.Draining || b.Spec.Healthy && !(down.Backend == b.Spec.ID && down.Lease.Generation == b.Spec.Generation) {
			continue
		}
		if end, on := i.manager.restartDeadline(declared.Node); on && end.After(until) {
			until, node = end, declared.Node
		}
	}
	return until, node, node != ""
}

// holdForRestart is called with i.mu held, with no healthy backend for
// service: when a node that carries it said it shuts down, the request waits
// (i.mu is given up meanwhile) and true comes back for it to look again.
// limit is the latest end the route allows; down is the backend the request
// could not reach, if any. False when it does not wait: no
// such node, the queue is full, or the wait ended with nothing to look at.
func (i *instance) holdForRestart(ctx context.Context, service string, limit time.Time, down BackendLease, grace bool, turned func() int) bool {
	// An address that no longer serves its app has nothing to wait for.
	if turned != nil && turned() == routeStopped {
		return false
	}
	until, node, ok := i.restartingLocked(service, down)
	mark := ok
	if !ok {
		// A node that refused the request may be about to say why.
		if !grace || down.Backend == "" {
			return false
		}
		node = i.manager.backendNode(i, down)
		if node == "" {
			return false
		}
		// Its word may have come already, before the backend was marked.
		if end, on := i.manager.restartDeadline(node); on {
			until, mark = end, true
		} else {
			until = time.Now().Add(restartGrace)
		}
	}
	// The backend a request could not reach goes down now, so that the
	// check the node's return starts finds it and wakes the requests.
	if mark {
		i.markDown(service, down)
	}
	if !limit.IsZero() && limit.Before(until) {
		until = limit
	}
	length, _ := i.manager.queueLimits()
	ticket, waiting, stop := i.restart.join(turned)
	if waiting > length {
		i.restart.leave(ticket)
		i.manager.countRestart(node, true)
		return false
	}
	i.manager.countRestart(node, false)
	ch := i.restart.channel()
	i.mu.Unlock()
	timer := time.NewTimer(time.Until(until))
	woken := false
	select {
	case <-ch:
		woken = true
	case <-timer.C:
	case <-stop:
	case <-ctx.Done():
	}
	timer.Stop()
	if !woken {
		// The hold or the route's time is over, or the client left.
		i.restart.leave(ticket)
		i.mu.Lock()
		return false
	}
	if ctx.Err() == nil {
		// Back: leave in the order of arrival over a few hundred ms.
		step := restartRelease / time.Duration(max(length, 1))
		spread := time.NewTimer(time.Duration(i.restart.rank(ticket)) * step)
		select {
		case <-spread.C:
		case <-ctx.Done():
		}
		spread.Stop()
	}
	i.restart.leave(ticket)
	i.mu.Lock()
	return ctx.Err() == nil
}

// backendNode is the node a leased backend is on, "" when it is unknown.
// i.mu is held.
func (m *Manager) backendNode(i *instance, lease BackendLease) string {
	b, ok := backendByID(i.record.Spec, lease.Backend, lease.Lease.Generation)
	if !ok {
		return ""
	}
	return b.Node
}

// grantRecheck is how often a request refused by its task node tries again.
const grantRecheck = 500 * time.Millisecond

// holdForGrant is called with i.mu held: it waits one recheck (i.mu is given
// up meanwhile) and reports whether the request should look again.
func (i *instance) holdForGrant(ctx context.Context, until time.Time, turned func() int) bool {
	if turned != nil && turned() == routeStopped || !time.Now().Before(until) {
		return false
	}
	i.mu.Unlock()
	timer := time.NewTimer(min(grantRecheck, time.Until(until)))
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()
	i.mu.Lock()
	return ctx.Err() == nil && !i.closing
}

// startWait is when a request that arrived at started stops waiting for the
// backends of a gateway that has just started. The last try still fits in the
// route's time.
func (i *instance) startWait(started time.Time, timeout time.Duration) time.Time {
	until := i.startingUntil
	if limit := started.Add(timeout - grantRecheck); timeout > 0 && limit.Before(until) {
		until = limit
	}
	return until
}

// refusal is how long one backend has gone on refusing the grant.
type refusal struct{ first, last time.Time }

// refusingSince notes that b refused the grant and returns when it began to.
// Refusals with no more than restartHold between them count as one.
func (i *instance) refusingSince(b BackendLease, now time.Time) time.Time {
	key := fmt.Sprintf("%s/%d", b.Backend, b.Lease.Generation)
	i.refusalMu.Lock()
	defer i.refusalMu.Unlock()
	r, ok := i.refusals[key]
	if !ok || now.Sub(r.last) > restartHold {
		r.first = now
	}
	r.last = now
	if i.refusals == nil {
		i.refusals = map[string]refusal{}
	}
	i.refusals[key] = r
	return r.first
}

// grantNewWindow is how long a denial of a backend generation that has never
// answered this instance is not held against it: the gateway can have a new
// goal before the node of its task has. grantNewRetry is the first pause
// before the check is made again; each next one is twice as long.
const (
	grantNewWindow = 2 * time.Second
	grantNewRetry  = 100 * time.Millisecond
)

// grantSeen is one granted backend generation: whether it has answered, and
// when it was first denied.
type grantSeen struct {
	answered bool
	denied   time.Time
}

func grantSeenKey(backend string, generation uint64) string {
	return fmt.Sprintf("%s/%d", backend, generation)
}

// grantDenial notes a failed dial and returns how long it still must not count
// against the generation: zero unless the failure is the owner's denial of a
// generation that never answered, within grantNewWindow of its first one. A
// generation that answered before and is denied now lost its permit.
func (i *instance) grantDenial(backend string, generation uint64, err error, now time.Time) time.Duration {
	var grant *GrantError
	if !errors.As(err, &grant) || grant.Code != grantDenied {
		return 0
	}
	i.refusalMu.Lock()
	defer i.refusalMu.Unlock()
	key := grantSeenKey(backend, generation)
	seen := i.grantSeen[key]
	if seen.answered {
		return 0
	}
	if seen.denied.IsZero() {
		seen.denied = now
		if i.grantSeen == nil {
			i.grantSeen = map[string]grantSeen{}
		}
		i.grantSeen[key] = seen
	}
	return max(seen.denied.Add(grantNewWindow).Sub(now), 0)
}

// grantUnsettled reports a generation inside the window grantDenial opened.
func (i *instance) grantUnsettled(backend string, generation uint64, now time.Time) bool {
	i.refusalMu.Lock()
	defer i.refusalMu.Unlock()
	seen := i.grantSeen[grantSeenKey(backend, generation)]
	return !seen.answered && !seen.denied.IsZero() && now.Before(seen.denied.Add(grantNewWindow))
}

func (i *instance) grantAnswered(backend string, generation uint64) {
	i.refusalMu.Lock()
	defer i.refusalMu.Unlock()
	if i.grantSeen == nil {
		i.grantSeen = map[string]grantSeen{}
	}
	i.grantSeen[grantSeenKey(backend, generation)] = grantSeen{answered: true}
}

// forgetGrants drops the generations that are no longer listed.
func (i *instance) forgetGrants(listed map[string]bool) {
	i.refusalMu.Lock()
	defer i.refusalMu.Unlock()
	for key := range i.grantSeen {
		if !listed[key] {
			delete(i.grantSeen, key)
		}
	}
}

// answered forgets that b refused the grant and notes that it answers.
func (i *instance) answered(b BackendLease) {
	i.grantAnswered(b.Backend, b.Lease.Generation)
	i.refusalMu.Lock()
	defer i.refusalMu.Unlock()
	if len(i.refusals) != 0 {
		delete(i.refusals, fmt.Sprintf("%s/%d", b.Backend, b.Lease.Generation))
	}
}

// refusalMayBeRestart says whether a refusal by the backend's owner node may
// be that node going away, so the request waits a moment for its word (a node
// that restarts drops its connections before it says so): every failure of a
// granted dial except the owner's own answer, denied or off, which is the
// cluster's decision and never waited for.
func refusalMayBeRestart(err error) bool {
	var grant *GrantError
	return errors.As(err, &grant) && grant.Code != grantDenied && grant.Code != grantOff
}
