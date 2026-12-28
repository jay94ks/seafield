// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/idna"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/quic-go/quic-go"
)

type completedRequest struct {
	service string
	pin     BackendLease
}
type instance struct {
	// queue holds the requests waiting for a free slot (limits.go).
	queue slotQueue
	// restart holds the requests waiting for a node that said it shuts
	// down (restart_hold.go).
	restart restartHolds
	// refusals are the backends that are refusing the grant, under
	// refusalMu.
	refusalMu sync.Mutex
	refusals  map[string]refusal
	// grantSeen is what each granted backend generation has said, under
	// refusalMu (restart_hold.go).
	grantSeen       map[string]grantSeen
	controlDraining atomic.Bool
	// startingUntil ends the time after the gateway's own start in which a
	// request waits for a backend instead of failing (set once, in Open).
	startingUntil time.Time
	// treeSince is when each dropped service began to stay for the tree
	// (tree_needs.go); under mu.
	treeSince map[string]time.Time
	// lastRequest is when a request last reached the instance (unix ns):
	// a backend still down after its recheck waits for one (health()).
	lastRequest atomic.Int64
	// downs are backends a request could not reach ("service\x00id\x00
	// generation" → when); health() starts their recheck.
	downs                map[string]time.Time
	controlBackendDrains map[string]ControlDrain
	controlDrain         ControlDrain
	controlTimers        []*time.Timer
	mu                   sync.Mutex
	manager              *Manager
	key                  string
	record               instanceRecord
	ctx                  context.Context
	cancel               context.CancelFunc
	started, closing     bool
	failed               error
	returns              map[string]completedRequest
	routeRequests        map[string]int // concurrent requests per route with Limits
	routeRealtime        map[string]int // open realtime connections per route
	realtime             int            // open realtime connections
	realtimeFull         bool           // the last one asking was refused
	workers, handlers    sync.WaitGroup
	connections          atomic.Int64
	transport            *backendTransports
	buffer               *copyPool
	proxyFailures        uint64
	lastProxyFailure     string
	lastProxyFailureMS   int64
	// proxyFailureLog paces the per-request failure lines.
	proxyFailureLog   failureLog
	healthFailures    uint64
	lastHealthFailure string
	// lastHealthFailureAsk is what the failed check asked, as checkAsk
	// writes it.
	lastHealthFailureAsk string
	saves                uint64 // record writes, for tests that check an idle instance stays idle
	lastHealthFailureMS  int64
	lastHealthFailureOn  string // the backend of that check
	flows                map[uint64]activeFlow
	flowSequence         uint64
	leaving              map[pinnedTo]*leavingNote
	cutNoted             map[pinnedTo]bool // leaving backends whose cut is logged
	availability         map[string]bool
	certificateFailures  map[string]string
	// acquired and unacquired are backends (backendKey) this instance has
	// acquired, and ones it has not yet: those are held unhealthy
	// (backend_acquire.go).
	acquired, unacquired map[string]bool
}

func newInstance(m *Manager, key string, r instanceRecord) *instance {
	i := &instance{manager: m, key: key, record: r, returns: map[string]completedRequest{}}
	i.applyRuntimeControlsLocked()
	return i
}
func (i *instance) copyRecord() instanceRecord {
	b, _ := json.Marshal(i.record)
	var r instanceRecord
	_ = json.Unmarshal(b, &r)
	return r
}
func (i *instance) save(r instanceRecord) error {
	b, err := json.Marshal(r)
	if err == nil {
		err = i.manager.db.Write(map[string][]byte{"instance/" + i.key: b})
	}
	if err == nil {
		i.record = r
		i.saves++
	}
	return err
}

// keepLeases records a request lease change in memory only. Open releases
// every pin a restart left (the exclusive module DB and process-owned
// listeners prove those requests are gone), so a lease never needed its own
// disk write; the next durable save carries the current pins. Writing each
// lease cost two synchronous commits per request under the instance lock,
// and on vps1 during a deploy's Raft burst that made every request wait
// 1-2s (lab 2026-12-08, x8app redeploys).
func (i *instance) keepLeases(r instanceRecord) { i.record = r }

// acquireLocked takes a lease for service from its balancer; kind names the
// step that failed. i.mu is held.
func (i *instance) acquireLocked(service string, policy Balance, selection Selection, kind *string) (BackendLease, error) {
	candidate := i.copyRecord()
	bal, err := RestoreBalancer(candidate.Balances[service])
	if err != nil {
		return BackendLease{}, err
	}
	*kind = "backends-empty"
	pin, err := bal.AcquireWith(uint64(time.Now().UnixMilli()), policy, selection)
	if err != nil {
		return BackendLease{}, err
	}
	candidate.Balances[service] = bal.Checkpoint()
	i.keepLeases(candidate)
	return pin, nil
}

// busy is the requests that hold a request slot: every pinned one but the
// realtime connections.
func (i *instance) busy() int { return i.requests() - i.realtime }

func (i *instance) requests() int {
	n := 0
	for _, j := range i.record.Balances {
		for _, b := range j.Backends {
			n += len(b.Pins.Active)
		}
	}
	return n
}
func (i *instance) retryReturns() error {
	if len(i.returns) == 0 {
		return nil
	}
	r := i.copyRecord()
	for _, v := range i.returns {
		b, err := RestoreBalancer(r.Balances[v.service])
		if err != nil {
			return err
		}
		if err = b.Release(v.pin); err != nil {
			return err
		}
		r.Balances[v.service] = b.Checkpoint()
	}
	i.keepLeases(r)
	clear(i.returns)
	i.queue.freed()
	return nil
}

type copyPool struct{ buffers sync.Pool }

func (p *copyPool) Get() []byte {
	if v := p.buffers.Get(); v != nil {
		return v.([]byte)
	}
	return make([]byte, copyBufferBytes)
}
func (p *copyPool) Put(b []byte) {
	if cap(b) == copyBufferBytes {
		p.buffers.Put(b[:copyBufferBytes])
	}
}

// start opens the instance's backend pool: its transports and health
// checks. An instance owns no socket; the ingress tree routes the shared
// gateways' requests to it (tree_router.go).
func (i *instance) start() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.started {
		return i.failed
	}
	if i.manager.ctx.Err() != nil || i.record.Gone || i.record.Spec.Lifecycle.Drain {
		return ErrRoute
	}
	s := i.record.Spec
	i.ctx, i.cancel = context.WithCancel(i.manager.ctx)
	i.closing = false
	i.failed = nil
	i.transport = i.newBackendTransports(s)
	i.buffer = &copyPool{}
	i.started = true
	i.workers.Add(1)
	go func() { defer i.workers.Done(); i.health() }()
	return nil
}
func (i *instance) serveError(err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err != nil && !i.closing && !errors.Is(err, http.ErrServerClosed) {
		i.failed = err
	}
}
func (i *instance) stop() error {
	i.mu.Lock()
	for _, timer := range i.controlTimers {
		timer.Stop()
	}
	i.controlTimers = nil
	if i.cancel == nil {
		i.mu.Unlock()
		return nil
	}
	i.closing = true
	i.started = false
	i.cancel()
	i.mu.Unlock()
	i.workers.Wait()
	i.handlers.Wait()
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.transport != nil {
		i.transport.close()
	}
	i.cancel = nil
	return i.retryReturns()
}

// healthProbeParallel bounds one instance's probes in flight.
const healthProbeParallel = 16

// probeBackend checks one backend once. It reports whether the backend
// answered healthy (a timeout is a failure), and known false when the
// instance stopped under it.
func (i *instance) probeBackend(s Spec, b BackendSpec) (healthy, known bool) {
	// The transport waits as long as any route may: the probe has its
	// own header bound.
	limit := time.Duration(s.DialTimeoutMS+s.ResponseHeaderTimeoutMS) * time.Millisecond
	if b.Grant != nil {
		limit += grantNewWindow // the waits for a node that is behind
	}
	ctx, cancel := context.WithTimeoutCause(i.ctx, limit, errDefaultResponseTimeout)
	defer cancel()
	u := backendURL(b)
	u.Path = b.HealthPath
	req, _ := http.NewRequestWithContext(withBackendServer(ctx, b), http.MethodGet, u.String(), nil)
	started := time.Now()
	res, err := i.transport.RoundTrip(req)
	// A generation that never answered may be denied only because its node
	// has not caught up with the goal that names it: that is no verdict yet,
	// so the check is made again for a short while and the backend keeps what
	// it had.
	for pause := grantNewRetry; err != nil; pause *= 2 {
		left := i.grantDenial(b.ID, b.Generation, err, time.Now())
		if left <= 0 {
			break
		}
		select {
		case <-time.After(min(pause, left)):
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		res, err = i.transport.RoundTrip(req)
	}
	if err == nil && b.Grant != nil {
		i.grantAnswered(b.ID, b.Generation)
	}
	ok := err == nil && res.StatusCode >= 200 && res.StatusCode < 400
	reason := ""
	if !ok {
		if err != nil {
			reason = proxyFailureKind(ctx, err)
		} else {
			reason = "http-" + strconv.Itoa(res.StatusCode)
		}
	}
	if res != nil {
		_ = res.Body.Close()
	}
	if i.ctx.Err() != nil {
		return false, false
	}
	if !ok {
		i.mu.Lock()
		if i.healthFailures != ^uint64(0) {
			i.healthFailures++
		}
		changed := i.lastHealthFailure != reason
		i.lastHealthFailure, i.lastHealthFailureMS = reason, time.Since(started).Milliseconds()
		i.lastHealthFailureOn = b.ID + " " + net.JoinHostPort(b.where(), strconv.Itoa(int(b.Port)))
		i.lastHealthFailureAsk = checkAsk(s, b)
		i.mu.Unlock()
		if changed {
			// A failed check of a backend that is down already changes no
			// state and logged nothing; name the cause once per change.
			logsub.Infof(logsub.Ingress, "ingress: %s/%s check of backend %s %s:%d failed: %s%s", s.Tenant, s.App, b.ID, b.where(), b.Port, reason, probeErrorText(err))
		}
	}
	return ok, true
}

// recordHealth writes a verdict into the backend's service balancer,
// unless the backend was replaced meanwhile.
func (i *instance) recordHealth(svc Service, b BackendSpec, result healthResult) {
	i.mu.Lock()
	defer i.mu.Unlock()
	r := i.copyRecord()
	current, exists := backendByID(r.Spec, b.ID, b.Generation)
	if !exists || !sameBackend(current, b) {
		return // an old verdict cannot update its replacement
	}
	healthy, why := result.healthy, "health check"
	if result.request {
		why = "a request could not reach it"
	}
	if healthy && current.Suspended {
		healthy, why = false, "its owner is lost"
	} else if i.heldUnacquiredLocked(svc.ID, current) {
		healthy, why = false, "its address is not acquired yet"
	}
	bal, e := RestoreBalancer(r.Balances[svc.ID])
	was, draining := false, backendDraining(r, current)
	if e == nil {
		if prior, ok := bal.entry(b.ID, b.Generation); ok {
			draining = draining || prior.spec.Draining
			// Never observed counts as healthy: a first failed check is
			// news, a first good one is not.
			was = prior.spec.Healthy || prior.spec.ObservedAt == 0
		}
		e = bal.ObserveHealth(Backend{ID: b.ID, Generation: b.Generation, Weight: b.Weight, Capacity: b.Capacity, Healthy: healthy, Draining: draining, ObservedAt: uint64(time.Now().UnixMilli())}, true)
	}
	if e == nil {
		r.Balances[svc.ID] = bal.Checkpoint()
		e = i.save(r)
	}
	if e != nil {
		i.failed = e
		return
	}
	i.healthEvent(r.Spec, current, why, was, healthy)
	if healthy {
		i.restart.wake()
	}
}

// heldDownAgainstHub says whether the balancer holds a backend unhealthy
// although the hub still counts its target healthy and nothing else holds it
// down. That happens when the backend was suspended (its owner lost) and came
// back, or was listed again under a changed source: no failed request or
// check marks the hub's row down, and the same verdict is not newer than the
// one already applied. It only reads the journal.
func (i *instance) heldDownAgainstHub(svc Service, b BackendSpec) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	held := false
	for _, j := range i.record.Balances[svc.ID].Backends {
		if j.Spec.ID == b.ID && j.Spec.Generation == b.Generation {
			held = !j.Spec.Healthy
		}
	}
	if !held {
		return false
	}
	current, exists := backendByID(i.record.Spec, b.ID, b.Generation)
	return exists && sameBackend(current, b) && !current.Suspended && !i.heldUnacquiredLocked(svc.ID, current)
}

// healthEvent tells the event log a backend went down or came back, so
// the web shows (and hides) its check button without polling (the log
// notifies TopicReport watchers).
// The change is also an Info line with the time and the backend, so a
// rolling replacement can be laid on one timeline with the web's outage
// (tools/swap-timeline).
func (i *instance) healthEvent(s Spec, b BackendSpec, why string, was, healthy bool) {
	if was == healthy {
		return
	}
	kind, value := "ingress-backend-down", uint64(0)
	if healthy {
		kind, value = "ingress-backend-up", 1
	}
	logsub.Infof(logsub.Ingress, "ingress: %s/%s backend %s %s %s (%s)", s.Tenant, s.App, b.ID, net.JoinHostPort(b.where(), strconv.Itoa(int(b.Port))), strings.TrimPrefix(kind, "ingress-backend-"), why)
	i.manager.emit(Event{Kind: kind, Tenant: s.Tenant, App: s.App, Value: value})
}

// markDown takes a backend a request could not reach down on the node
// (every instance naming its target) and schedules its recheck. i.mu is
// held; the balancers are written by health() rounds, this one at once.
func (i *instance) markDown(service string, pin BackendLease) {
	if pin.Backend == "" {
		return
	}
	r := i.copyRecord()
	current, exists := backendByID(r.Spec, pin.Backend, pin.Lease.Generation)
	if !exists {
		return
	}
	if i.grantUnsettled(current.ID, current.Generation, time.Now()) {
		return // denied, but too new for that to say anything about it
	}
	i.manager.health.down(healthTargetKey(current), time.Now())
	bal, e := RestoreBalancer(r.Balances[service])
	was, draining := false, backendDraining(r, current)
	if e == nil {
		if prior, ok := bal.entry(current.ID, current.Generation); ok {
			draining = draining || prior.spec.Draining
			was = prior.spec.Healthy || prior.spec.ObservedAt == 0
		}
		e = bal.ObserveHealth(Backend{ID: current.ID, Generation: current.Generation, Weight: current.Weight, Capacity: current.Capacity, Healthy: false, Draining: draining, ObservedAt: uint64(time.Now().UnixMilli())}, true)
	}
	if e == nil {
		r.Balances[service] = bal.Checkpoint()
		if i.save(r) == nil {
			i.healthEvent(r.Spec, current, "request could not reach it", was, false)
		}
	}
}

func backendURL(b BackendSpec) *url.URL {
	scheme := "http"
	if b.TLS != nil {
		scheme = "https"
	}
	if b.Grant != nil {
		return &url.URL{Scheme: scheme, Host: net.JoinHostPort(grantHost(b), strconv.Itoa(int(b.Port)))}
	}
	return &url.URL{Scheme: scheme, Host: net.JoinHostPort(b.Address.String(), strconv.Itoa(int(b.Port)))}
}
func (i *instance) health() {
	// Each backend's target is looked up in the node's health hub every
	// round (health_hub.go): its newest verdict is recorded here, and a
	// check the hub hands to this instance runs on its own, never holding
	// the others.
	var probes sync.WaitGroup
	defer probes.Wait()
	defer i.manager.health.forget(i)
	var appliedMu sync.Mutex
	applied := map[string]uint64{}
	fresh := func(key string, r healthResult) bool {
		appliedMu.Lock()
		defer appliedMu.Unlock()
		if r.seq <= applied[key] {
			return false
		}
		applied[key] = r.seq
		return true
	}
	for {
		if i.ctx.Err() != nil {
			return
		}
		i.manager.expireCertificateCache()
		i.mu.Lock()
		i.endLeaving(time.Now())
		i.noteLeaving(time.Now())
		s := i.record.Spec
		i.mu.Unlock()
		now := time.Now()
		last := time.Unix(0, i.lastRequest.Load())
		current, listed := map[string]bool{}, map[string]bool{}
		for _, svc := range s.Services {
			for _, b := range svc.Backends {
				key := backendKey(svc.ID, b)
				current[key] = true
				listed[grantSeenKey(b.ID, b.Generation)] = true
				target := healthTargetKey(b)
				result, check := i.manager.health.round(target, i, i.manager.recheckOf(s), time.Duration(s.HealthIntervalMS)*time.Millisecond, last, now)
				if fresh(key, result) {
					i.recordHealth(svc, b, result)
				} else if result.healthy && result.seq != 0 && i.heldDownAgainstHub(svc, b) {
					// The hub keeps a healthy target as it is and never checks
					// it again, while the balancer set the backend down without
					// a failed request (its owner was lost). That verdict
					// predates the owner's return, so it is not trusted: the
					// target is checked again now (over a grant the check
					// dials the path anew) and the new verdict is applied.
					i.manager.health.stale(target)
				}
				if !check {
					continue
				}
				probes.Add(1)
				go func() {
					defer probes.Done()
					healthy, known := i.probeBackend(s, b)
					if !known {
						// Stopping: the hub is told nothing new.
						i.manager.health.done(target, false, time.Now())
						return
					}
					if r := i.manager.health.done(target, healthy, time.Now()); fresh(key, r) {
						i.recordHealth(svc, b, r)
					}
				}()
			}
		}
		appliedMu.Lock()
		for key := range applied {
			if !current[key] {
				delete(applied, key) // a replaced or removed backend
			}
		}
		appliedMu.Unlock()
		i.forgetGrants(listed)
		for _, route := range i.manager.treeRoutes(s) {
			if i.manager.routeServesTLS(route) {
				_, err := i.manager.certificateVersions(i.ctx, route.Host)
				i.certificateEvent(s, route, err)
			}
		}
		i.availabilityEvents()
		pause := time.NewTimer(max(time.Duration(s.HealthIntervalMS)*time.Millisecond/2, time.Millisecond))
		select {
		case <-i.ctx.Done():
			pause.Stop()
			return
		case <-pause.C:
		}
	}
}

func requestHost(r *http.Request) (string, error) {
	h := r.Host
	if strings.Contains(h, ":") {
		var err error
		h, _, err = net.SplitHostPort(h)
		if err != nil {
			return "", ErrRoute
		}
	}
	h, err := idna.Lookup.ToASCII(h)
	if err != nil {
		return "", err
	}
	h, ok := host(h)
	if !ok {
		return "", ErrRoute
	}
	return h, nil
}
func (i *instance) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	i.lastRequest.Store(started.UnixNano())
	event := RequestEvent{At: uint64(started.UnixMilli()), Method: r.Method, Host: r.Host, Path: r.URL.Path}
	if addr, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		event.Source, _ = netip.ParseAddr(addr)
	}
	observed := &metricResponse{ResponseWriter: w}
	w = observed
	body := &metricBody{ReadCloser: r.Body}
	r.Body = body
	defer func() {
		event.Status = observed.status
		if event.Status == 0 && event.Failure == "" {
			event.Status = 200
		}
		event.DurationMS = uint64(time.Since(started).Milliseconds())
		event.SentBytes = observed.sent
		event.ReceivedBytes = body.read
		if u := observed.upgraded; u != nil {
			event.SentBytes += u.sent.Load()
			event.ReceivedBytes += u.received.Load()
		}
		if i.manager.management != nil {
			i.manager.management.Record(i.key, event)
		}
	}()
	h, err := requestHost(r)
	escaped := strings.ToLower(r.URL.EscapedPath())
	if err != nil || r.URL.IsAbs() || strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") {
		errorpage.Error(w, r, "invalid authority or path", http.StatusBadRequest)
		return
	}
	i.mu.Lock()
	s := i.record.Spec
	if !i.started || i.closing || i.failed != nil || s.Lifecycle.Drain || i.controlDraining.Load() {
		i.mu.Unlock()
		unavailable(w, r, "ingress unavailable")
		return
	}
	var waited time.Duration
	if limit := i.manager.maxRequests(s); i.busy() >= limit {
		// Full: wait for a slot (the node's queue), then look again.
		i.mu.Unlock()
		slowFrom(r.Context()).enter(phaseQueue)
		asked := time.Now()
		ok, why := i.waitSlot(r.Context(), 0, func() bool {
			i.mu.Lock()
			if i.started && !i.closing && i.failed == nil && !i.record.Spec.Lifecycle.Drain && !i.controlDraining.Load() && i.busy() < i.manager.maxRequests(i.record.Spec) {
				return true
			}
			i.mu.Unlock()
			return false
		})
		if !ok {
			if why != "canceled" {
				i.logFull(why, limit)
				unavailable(w, r, "ingress unavailable")
			}
			return
		}
		waited = time.Since(asked)
		s = i.record.Spec
		slowFrom(r.Context()).enter(phaseRouting)
	}
	i.acceptsAgain()
	// Only the ingress tree sends requests here, with the route it chose
	// (tree_router.go).
	shared, ok := r.Context().Value(gatewayRequestKey{}).(gatewayRequest)
	if !ok || shared.Tree == nil {
		i.mu.Unlock()
		errorpage.Error(w, r, "404 page not found", http.StatusNotFound)
		return
	}
	gateway := shared.Gateway
	event.Gateway = gateway
	failure := shared.Failure
	failed := func(kind string) {
		event.Failure = kind
		if failure != nil {
			*failure = kind
		}
	}
	if acme, ok := i.manager.acmeChallenge(r, h); ok {
		// No app route is chosen, so only route-free blocks apply
		// (node, gateway, tenant, instance, host, source).
		event.Route = "acme-challenge"
		target := RequestTarget{Tenant: s.Tenant, App: s.App, Key: i.key, Route: Route{Host: h}, Source: event.Source, Node: i.manager.node, Gateway: gateway}
		if i.blocked(w, r, target, &event) {
			return
		}
		if headerBytes(r) > s.MaxHeaderBytes {
			i.mu.Unlock()
			errorpage.Error(w, r, "request headers too large", http.StatusRequestHeaderFieldsTooLarge)
			return
		}
		i.mu.Unlock()
		acme.serve(w, r)
		return
	}
	route := *shared.Tree
	event.Route = route.ID
	slowFrom(r.Context()).name(route.ID, route.Service)
	target := RequestTarget{Tenant: s.Tenant, App: s.App, Key: i.key, Route: route, Service: route.Service, Source: event.Source, Node: i.manager.node, Gateway: gateway}
	if i.blocked(w, r, target, &event) {
		return
	}
	if headerBytes(r) > s.MaxHeaderBytes {
		i.mu.Unlock()
		errorpage.Error(w, r, "request headers too large", http.StatusRequestHeaderFieldsTooLarge)
		return
	}
	limits, counter := limitsFor(route, r.URL.Path)
	budget := budgetFor(s, limits)
	if r.ContentLength > budget.body {
		i.mu.Unlock()
		failed("request-body-limit")
		errorpage.Error(w, r, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if limits != nil && i.routeRequests[counter] >= budget.requests {
		if !limits.RequestsWritten {
			failed("route-requests-limit")
			i.mu.Unlock()
			errorpage.Error(w, r, "ingress unavailable", http.StatusServiceUnavailable)
			return
		}
		// The app line's own `requests`: wait in the instance's queue for a
		// place on the route and on the instance.
		i.mu.Unlock()
		slowFrom(r.Context()).enter(phaseQueue)
		ok, why := i.waitSlot(r.Context(), waited, func() bool {
			i.mu.Lock()
			if i.started && !i.closing && i.failed == nil && !i.record.Spec.Lifecycle.Drain && !i.controlDraining.Load() && i.busy() < i.manager.maxRequests(i.record.Spec) && i.routeRequests[counter] < budget.requests {
				return true
			}
			i.mu.Unlock()
			return false
		})
		if !ok {
			if why != "canceled" {
				failed("route-requests-" + why)
				logsub.WarnEvery(logsub.Ingress, "route-full/"+i.key+"/"+counter, time.Minute, "ingress %s refuses requests of route %s: %s (limit %d requests at once)", i.key, counter, why, budget.requests)
				unavailable(w, r, "ingress unavailable")
			}
			return
		}
		s = i.record.Spec
		slowFrom(r.Context()).enter(phaseRouting)
	}
	policy := Balance{}
	selection := requestSelection(r, s)
	selection.Node = i.manager.node
	selection.Exclude = map[string]bool{}
	for id, b := range selection.Backends {
		if i.backendControl(b.Node).Draining {
			selection.Exclude[id] = true
		}
	}
	i.manager.holdSelection(&selection)
	if i.manager.management != nil {
		for id := range selection.Backends {
			candidate := target
			candidate.Backend = id
			if _, blocked := i.manager.management.Match(candidate, uint64(time.Now().Unix())); blocked {
				selection.Exclude[id] = true
			}
		}
	}
	for _, service := range s.Services {
		if service.ID == route.Service && service.Balance != nil {
			policy = *service.Balance
		}
	}
	if route.Balance != nil {
		policy = *route.Balance
	}
	selection.Group, selection.Condition = policy.Select(selection)
	event.Gateway, event.Condition = gateway, selection.Condition
	// Each step names its own failure: a balance journal that does not
	// restore, no backend to take the request, a lease that is not saved.
	var pin BackendLease
	kind := "balance-restore"
	for {
		kind = "balance-restore"
		pin, err = i.acquireLocked(route.Service, policy, selection, &kind)
		// A node that said it shuts down is back within seconds: the request
		// waits for it instead of answering 503 (restart_hold.go).
		if err != nil && kind == "backends-empty" && i.holdForRestart(r.Context(), route.Service, started.Add(budget.timeout), BackendLease{}, false, shared.Turned) {
			continue
		}
		// The gateway has just started and has not heard from its backends.
		if err != nil && kind == "backends-empty" && i.holdForGrant(r.Context(), i.startWait(started, budget.timeout), shared.Turned) {
			continue
		}
		break
	}
	if err != nil {
		failed(kind)
		i.mu.Unlock()
		unavailable(w, r, "backend unavailable")
		return
	}
	event.Backend = pin.Backend
	var selected BackendSpec
	for _, svc := range s.Services {
		if svc.ID == route.Service {
			for _, b := range svc.Backends {
				if b.ID == pin.Backend && b.Generation == pin.Lease.Generation {
					selected = b
				}
			}
		}
	}
	if i.routeRequests == nil {
		i.routeRequests = map[string]int{}
	}
	i.routeRequests[counter]++
	i.handlers.Add(1)
	// realtime is set once the response turns out to be long lived: the
	// request has then given its slot back.
	realtime := false
	parent := i.ctx
	transport := i.transport
	buffers := i.buffer
	i.mu.Unlock()
	defer i.handlers.Done()
	defer func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		if realtime {
			i.leaveRealtime(counter)
		} else if i.routeRequests[counter]--; i.routeRequests[counter] <= 0 {
			delete(i.routeRequests, counter)
		}
		// The route has a place again: a request that waits for it looks
		// now, also when this one holds no backend to give back.
		i.queue.freed()
		if pin.Backend == "" {
			return
		}
		id := fmt.Sprintf("%s/%s/%d", route.Service, pin.Backend, pin.Lease.Token)
		i.returns[id] = completedRequest{route.Service, pin}
		if e := i.retryReturns(); e != nil {
			i.failed = e
		}
	}()
	client := r.Context()
	ctx, cancelCause := context.WithCancelCause(client)
	cancel := func() { cancelCause(nil) }
	defer cancel()
	clock := newRouteClock(budget.timeout, cancelCause)
	defer clock.stop()
	observed.clock = clock
	idle := newIdleWatch(budget.idle, cancelCause)
	defer idle.stop()
	observed.idle, body.idle = idle, idle
	i.mu.Lock()
	if i.flows == nil {
		i.flows = map[uint64]activeFlow{}
	}
	i.flowSequence++
	flowID := i.flowSequence
	target.Backend = pin.Backend
	// cut ends a request of a leaving backend and leaves the answer writable;
	// reading an upload that is still coming ends with it.
	hasBody := r.ContentLength != 0
	cut := func() {
		cancelCause(errLeaveLimit)
		if hasBody {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		}
	}
	i.flows[flowID] = activeFlow{turned: shared.Turned, cut: cut, target: target, at: pinnedTo{route.Service, pin.Backend, pin.Lease.Generation}, started: started, cancel: func() { cancel(); _ = http.NewResponseController(w).SetWriteDeadline(time.Now()) }}
	if i.controlDrain.Draining && uint64(time.Now().Unix()) >= i.controlDrain.Deadline || i.backendControlExpired(target.Backend, uint64(time.Now().Unix())) {
		i.flows[flowID].cancel()
	}
	i.mu.Unlock()
	defer func() { i.mu.Lock(); delete(i.flows, flowID); i.mu.Unlock() }()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	backendConn := &connClass{}
	r = r.WithContext(withBackendServer(context.WithValue(backendConn.trace(ctx), upstreamTargetKey{}, upstreamTarget{key: i.key, route: route.ID, backend: pin.Backend}), selected))
	r.Body = http.MaxBytesReader(w, r.Body, budget.body)
	var timed http.RoundTripper = transport
	if budget.response < longestResponse(s) {
		// The transport waits as long as any route may; each request waits
		// its own budget. The Spec default answers as a transport header
		// timeout did (502), a route's own limit as 504.
		base := transport
		cause := errDefaultResponseTimeout
		if limits != nil {
			cause = errResponseTimeout
		}
		timed = roundTripFunc(func(request *http.Request) (*http.Response, error) {
			timer := time.AfterFunc(budget.response, func() { cancelCause(cause) })
			response, err := base.RoundTrip(request)
			timer.Stop()
			return response, err
		})
	}
	// A GET or HEAD whose connection fails is sent again as often as the
	// route's policy says. A request whose grant is refused, or whose
	// connection is never made, reached no backend: it is sent once to another
	// one, whatever its method, unless its body was read. The backend that was
	// not reached goes down when another takes the request.
	dialRetries := 0
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.ContentLength == 0 {
		dialRetries = policy.Retry
	}
	excluded := selection.Exclude
	// lost names the backend a request last went to when no other could take
	// it over: its lease is returned, the failure log still says which, and it
	// goes down when the dial to it failed.
	var lost BackendLease
	proxyTransport := http.RoundTripper(roundTripFunc(func(request *http.Request) (*http.Response, error) {
		var body *unreadBody
		if request.Body != nil && request.Body != http.NoBody {
			body = &unreadBody{ReadCloser: request.Body}
			request.Body = body
		}
		moved, heldOnce := false, false
		// grantUntil ends the wait for a task node that refuses the grant.
		var grantUntil time.Time
		// waited are the backends whose grant was refused for the moment.
		waited := map[string]bool{}
		for attempt := 0; ; attempt++ {
			response, err := timed.RoundTrip(request)
			if err == nil || ctx.Err() != nil {
				if err == nil {
					i.answered(pin)
				}
				return response, err
			}
			var operation *net.OpError
			var grant *GrantError
			refused := errors.As(err, &grant)
			i.grantDenial(pin.Backend, pin.Lease.Generation, err, time.Now())
			unconnected := errors.As(err, &operation) && operation.Op == "dial"
			retried := unconnected && attempt < dialRetries
			// A refusal that passes is tried on even after a move: the other
			// backend may be on the same node.
			// Just after the gateway's start an unreachable task node is one
			// it has not connected to yet.
			passing := refused && (grant.passing() || grant.Code == "unreachable" && time.Now().Before(i.startingUntil))
			// A backend that has refused for the whole hold is not coming
			// back soon: its requests are answered at once until it does.
			var holdUntil time.Time
			if passing {
				holdUntil = i.refusingSince(pin, time.Now()).Add(restartHold)
				passing = time.Now().Before(holdUntil)
			}
			once := !retried && (!moved || heldOnce || passing) && (refused || unconnected) && (body == nil || !body.read.Load())
			if !retried && !once {
				return response, err
			}
			i.mu.Lock()
			last := pin
			id := fmt.Sprintf("%s/%s/%d", route.Service, pin.Backend, pin.Lease.Token)
			i.returns[id] = completedRequest{route.Service, pin}
			if releaseErr := i.retryReturns(); releaseErr != nil {
				i.failed = releaseErr
				i.mu.Unlock()
				return nil, releaseErr
			}
			if excluded == nil {
				excluded = map[string]bool{}
			}
			excluded[pin.Backend] = true
			if passing {
				waited[pin.Backend] = true
			}
			pin = BackendLease{}
			candidate := i.copyRecord()
			next, e := RestoreBalancer(candidate.Balances[route.Service])
			selection.Exclude = excluded
			if e == nil {
				pin, e = next.AcquireWith(uint64(time.Now().UnixMilli()), policy, selection)
			}
			if e == nil {
				candidate.Balances[route.Service] = next.Checkpoint()
				i.keepLeases(candidate)
			}
			if e != nil && (refused || unconnected) && (body == nil || !body.read.Load()) {
				// Nothing else can take it and it reached no backend: when
				// the node said it shuts down, or is about to say so, wait
				// for the backend. A grant that was denied or is off is an
				// answer of the cluster, not a node going away: it is not
				// waited for here; a dial the owner could not make, or an
				// owner that could not be reached, is.
				delete(excluded, last.Backend)
				for e != nil && i.holdForRestart(ctx, route.Service, started.Add(budget.timeout), last, refusalMayBeRestart(err), shared.Turned) {
					heldOnce = true
					var held string
					pin, e = i.acquireLocked(route.Service, policy, selection, &held)
				}
				if e != nil && passing {
					if grantUntil.IsZero() {
						grantUntil = holdUntil
						// The last try must still fit in the route's time.
						if limit := started.Add(budget.timeout - grantRecheck); budget.timeout > 0 && limit.Before(grantUntil) {
							grantUntil = limit
						}
					}
					for e != nil && i.holdForGrant(ctx, grantUntil, shared.Turned) {
						heldOnce = true
						// Whichever of them is back first takes it.
						for id := range waited {
							delete(excluded, id)
						}
						var held string
						pin, e = i.acquireLocked(route.Service, policy, selection, &held)
					}
				}
				if e != nil {
					excluded[last.Backend] = true
				}
			}
			if e != nil {
				pin, lost = BackendLease{}, last
				i.mu.Unlock()
				if once {
					return response, err
				}
				return nil, e
			}
			if heldOnce && pin.Backend == last.Backend && pin.Lease.Generation == last.Lease.Generation {
				// It waited for the same backend, which answers again.
				moved = true
			} else if once {
				moved = true
				reason := "was not reached"
				if refused {
					reason = "refused the request's connection (grant-" + grant.Code + ")"
				}
				if line, suppressed := i.proxyFailureLog.allow(time.Now()); line {
					logsub.Infof(logsub.Ingress, "ingress: %s/%s backend %s generation %d %s, sent to %s instead%s", s.Tenant, s.App, last.Backend, last.Lease.Generation, reason, pin.Backend, suppressed)
				}
				i.markDown(route.Service, last)
			}
			selected = selection.Backends[pin.Backend]
			event.Backend = pin.Backend
			if flow, ok := i.flows[flowID]; ok {
				flow.target.Backend = pin.Backend
				flow.at = pinnedTo{route.Service, pin.Backend, pin.Lease.Generation}
				i.flows[flowID] = flow
			}
			i.mu.Unlock()
			copy := request.Clone(withBackendServer(context.WithValue(request.Context(), upstreamTargetKey{}, upstreamTarget{key: i.key, route: route.ID, backend: pin.Backend}), selected))
			url := *request.URL
			upstream := backendURL(selected)
			url.Scheme, url.Host = upstream.Scheme, upstream.Host
			copy.URL = &url
			request = copy
		}
	}))
	proxyStarted := time.Now()
	// A response that breaks off after its headers reaches no ErrorHandler:
	// the proxy aborts the handler. The body is watched so the cut is logged.
	var upstream *cutBody
	unblock := func() {}
	defer func() { unblock() }()
	responseCopy := &responseBuffers{large: buffers}
	proxy := &httputil.ReverseProxy{Transport: proxyTransport, BufferPool: responseCopy, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0), Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(backendURL(selected))
		p.Out.URL.Path = p.In.URL.Path
		p.Out.URL.RawPath = ""
		p.Out.Host = r.Host
		p.SetXForwarded()
	}, ModifyResponse: func(resp *http.Response) error {
		// An upgraded connection's body must stay a ReadWriteCloser.
		responseCopy.realtime = eventStream(resp)
		if responseCopy.realtime || resp.StatusCode == http.StatusSwitchingProtocols {
			// A line's written `requests` bounds ordinary requests only: its
			// long-lived connections have the listener's bound.
			routeLimit := 0
			if limits != nil {
				routeLimit = budget.requests
				if limits.RequestsWritten {
					routeLimit = 0
				}
			}
			if err := i.enterRealtime(counter, routeLimit, pin); err != nil {
				return err
			}
			realtime = true
			i.mu.Lock()
			if flow, ok := i.flows[flowID]; ok {
				flow.realtime = true
				i.flows[flowID] = flow
			}
			i.mu.Unlock()
			backendConn.realtime()
			// One HTTP/1 connection carries only this until it ends.
			if conn, ok := r.Context().Value(gatewayConnectionKey{}).(*gatewayConn); ok && r.ProtoMajor == 1 {
				conn.leave(i)
			}
		}
		if realtime {
			clock.hold()
			if conn, ok := resp.Body.(io.ReadWriteCloser); ok && resp.StatusCode == http.StatusSwitchingProtocols {
				resp.Body = spoolUpgrade(i.spoolConn(), conn)
			} else if resp.StatusCode != http.StatusSwitchingProtocols {
				resp.Body = spoolBody(i.spoolConn(), resp.Body)
			}
		}
		// However the request ends (idle limit, time limit, drain), a write
		// blocked on a receiver that takes nothing ends with it.
		var hijacked net.Conn
		if conn, ok := r.Context().Value(gatewayConnectionKey{}).(*gatewayConn); ok && resp.StatusCode == http.StatusSwitchingProtocols && r.ProtoMajor == 1 {
			hijacked = conn
		}
		unblock = unblockWrites(ctx, w, hijacked)
		if resp.StatusCode != http.StatusSwitchingProtocols {
			upstream = &cutBody{ReadCloser: resp.Body}
			resp.Body = upstream
		} else {
			observed.upgraded = watchUpgrade(resp, idle)
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		// No slot for a long-lived response is this node's limit, not a
		// failure of the backend.
		if errors.Is(err, errRealtimeFull) {
			i.mu.Lock()
			failed("realtime-limit")
			i.mu.Unlock()
			unavailable(w, r, "ingress unavailable")
			return
		}
		i.mu.Lock()
		if i.proxyFailures != ^uint64(0) {
			i.proxyFailures++
		}
		i.lastProxyFailure = proxyFailureKind(ctx, err)
		failed(i.lastProxyFailure)
		i.lastProxyFailureMS = time.Since(proxyStarted).Milliseconds()
		dial := i.lastProxyFailure == "upstream-dial" || i.lastProxyFailure == "upstream-dial-timeout"
		// One line per failed request names the backend generation it went
		// to, so a replacement's hangs and 503s can be laid on its timeline
		// (lab 2026-12-08: x8app surge, five 10s hangs nobody could place).
		if line, suppressed := i.proxyFailureLog.allow(time.Now()); line {
			tried := pin
			if tried.Backend == "" {
				tried = lost
			}
			logsub.Infof(logsub.Ingress, "ingress: %s/%s request to backend %s generation %d %s failed after %dms: %s%s", s.Tenant, s.App, tried.Backend, tried.Lease.Generation, net.JoinHostPort(selected.where(), strconv.Itoa(int(selected.Port))), i.lastProxyFailureMS, i.lastProxyFailure, suppressed)
		}
		if dial {
			// The backend cannot be reached: down now, 503, and its
			// recheck starts (health()).
			down := pin
			if down.Backend == "" {
				down = lost
			}
			i.markDown(route.Service, down)
		}
		i.mu.Unlock()
		if errors.Is(context.Cause(ctx), errLeaveLimit) {
			unavailable(w, r, "ingress unavailable")
			return
		}
		code := http.StatusBadGateway
		if dial {
			code = http.StatusServiceUnavailable
		}
		// A refused grant reached no container: the request can be sent again.
		var grant *GrantError
		if context.Cause(ctx) == nil && errors.As(err, &grant) {
			unavailable(w, r, http.StatusText(http.StatusServiceUnavailable))
			return
		}
		var max *http.MaxBytesError
		if cause := context.Cause(ctx); errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, errIdleTimeout) || errors.Is(cause, errResponseTimeout) {
			code = http.StatusGatewayTimeout
		} else if errors.As(err, &max) {
			code = http.StatusRequestEntityTooLarge
		}
		errorpage.Error(w, r, http.StatusText(code), code)
	}}
	defer func() {
		aborted := recover()
		// An upgraded connection the gateway or the node connection ended
		// is a cut too; either side closing it is not.
		var cut bool
		var cause error
		if upstream != nil && (aborted != nil || upstream.failed != nil) {
			cut, cause = true, upstream.failed
		} else if u := observed.upgraded; u != nil {
			if lost := u.lost.Load(); lost != nil {
				cause = *lost
			}
			cut = cause != nil || ctx.Err() != nil
		}
		if cut {
			kind := cutKind(ctx, client, cause)
			i.mu.Lock()
			event.Failure = kind
			// A client that leaves is not a failure: counted, not logged.
			if kind != cutClientGone {
				if line, suppressed := i.proxyFailureLog.allow(time.Now()); line {
					logsub.Infof(logsub.Ingress, "ingress: %s/%s route %s response from backend %s generation %d cut after %dms: %s%s", s.Tenant, s.App, route.ID, pin.Backend, pin.Lease.Generation, time.Since(proxyStarted).Milliseconds(), kind, suppressed)
				}
			}
			i.mu.Unlock()
		}
		if aborted != nil {
			panic(aborted)
		}
	}()
	proxy.ServeHTTP(w, r)
}

// unreadBody is a request body that survives a refused connection: the
// transport's Close leaves it for the next attempt (the server closes the
// original when the handler ends), and read says whether any of it was taken.
type unreadBody struct {
	io.ReadCloser
	read atomic.Bool
}

func (b *unreadBody) Read(p []byte) (int, error) {
	b.read.Store(true)
	return b.ReadCloser.Read(p)
}

func (b *unreadBody) Close() error { return nil }

// cutBody keeps the error that broke off a backend's response body.
type cutBody struct {
	io.ReadCloser
	failed error
}

func (b *cutBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.failed = err
	}
	return n, err
}

const cutClientGone = "client-gone"

// nodeConnectionLost reports whether err is the connection to the backend's
// node ending, rather than the backend.
func nodeConnectionLost(err error) bool {
	var app *quic.ApplicationError
	var idle *quic.IdleTimeoutError
	var transport *quic.TransportError
	var reset *quic.StatelessResetError
	return errors.As(err, &app) || errors.As(err, &idle) || errors.As(err, &transport) || errors.As(err, &reset)
}

// cutKind says why a response stopped after its headers. upstream is the
// error reading the backend's body, nil when the write to the client failed.
func cutKind(ctx, client context.Context, upstream error) string {
	switch {
	case errors.Is(context.Cause(ctx), errLeaveLimit):
		return "leave-limit"
	case errors.Is(context.Cause(ctx), errIdleTimeout):
		return "response-idle"
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		return "route-timeout"
	case client.Err() != nil:
		return cutClientGone
	case ctx.Err() != nil:
		// A drain, a block or the listener closing.
		return "closed-by-gateway"
	case nodeConnectionLost(upstream):
		return "node-connection-lost"
	case upstream != nil:
		return "backend-closed"
	}
	return cutClientGone
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func requestSelection(r *http.Request, s Spec) Selection {
	q := Selection{Method: r.Method, Headers: map[string]string{}, Cookies: map[string]string{}, Query: map[string]string{}, Backends: map[string]BackendSpec{}}
	if addr, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		q.Source, _ = netip.ParseAddr(addr)
	}
	for key, values := range r.Header {
		if len(values) > 0 {
			q.Headers[http.CanonicalHeaderKey(key)] = values[0]
		}
	}
	for _, cookie := range r.Cookies() {
		if _, exists := q.Cookies[cookie.Name]; !exists {
			q.Cookies[cookie.Name] = cookie.Value
		}
	}
	for key, values := range r.URL.Query() {
		if len(values) > 0 {
			q.Query[key] = values[0]
		}
	}
	for _, service := range s.Services {
		for _, backend := range service.Backends {
			// The newest generation of an ID is the one that can be selected.
			if prior, listed := q.Backends[backend.ID]; !listed || prior.Generation < backend.Generation {
				q.Backends[backend.ID] = backend
			}
		}
	}
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err == nil {
		q.Entropy = binary.BigEndian.Uint64(entropy[:])
	}
	return q
}

// Bounded node-local diagnostics; never expose a transport error's URL, body,
// credentials or message. This does not mutate durable readiness or pins.
func proxyFailureKind(ctx context.Context, err error) string {
	var max *http.MaxBytesError
	var timeout net.Error
	var op *net.OpError
	var grant *GrantError
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errLeaveLimit):
		return "leave-limit"
	case errors.Is(cause, errIdleTimeout):
		return "request-idle"
	case errors.Is(cause, errResponseTimeout), errors.Is(cause, errDefaultResponseTimeout):
		return "upstream-timeout"
	case errors.Is(cause, context.DeadlineExceeded):
		return "request-deadline"
	case errors.Is(ctx.Err(), context.Canceled):
		return "request-canceled"
	case errors.As(err, &grant):
		return "grant-" + grant.Code
	case errors.As(err, &max):
		return "request-body-limit"
	case errors.Is(err, errBackendCertificate):
		return "backend-certificate"
	case errors.As(err, &timeout) && timeout.Timeout():
		if errors.As(err, &op) && op.Op == "dial" {
			return "upstream-dial-timeout"
		}
		return "upstream-timeout"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "upstream-closed"
	case errors.As(err, &op) && op.Op == "dial":
		return "upstream-dial"
	default:
		return "upstream-transport"
	}
}

// blocked answers a request an emergency block matches; it unlocks i.mu
// when it does.
func (i *instance) blocked(w http.ResponseWriter, r *http.Request, target RequestTarget, event *RequestEvent) bool {
	if i.manager.management == nil {
		return false
	}
	block, blocked := i.manager.management.Match(target, uint64(time.Now().Unix()))
	if !blocked {
		return false
	}
	i.manager.management.CountBlock(block.ID)
	event.Block = block.ID
	i.mu.Unlock()
	if blockResponse(w, r, block) {
		event.Failure = "blocked-reset"
	}
	return true
}

func headerBytes(r *http.Request) int {
	n := len(r.Method) + len(r.RequestURI) + len(r.Proto) + len(r.Host)
	for name, values := range r.Header {
		for _, value := range values {
			n += len(name) + len(value) + 4
		}
	}
	return n
}

// failureLog lets at most failureLogBurst lines through per minute and
// counts the rest into the next line.
type failureLog struct {
	window     time.Time
	lines      int
	suppressed uint64
}

const failureLogBurst = 30

func (l *failureLog) allow(now time.Time) (bool, string) {
	if now.Sub(l.window) >= time.Minute {
		l.window, l.lines = now, 0
	}
	if l.lines >= failureLogBurst {
		l.suppressed++
		return false, ""
	}
	l.lines++
	note := ""
	if l.suppressed != 0 {
		note = fmt.Sprintf(" (%d earlier failures not logged)", l.suppressed)
		l.suppressed = 0
	}
	return true, note
}

// probeErrorText is the transport error behind a failed check, after the
// failure kind, when there is one (a grant refusal names its code).
func probeErrorText(err error) string {
	if err == nil {
		return ""
	}
	return " (" + err.Error() + ")"
}
