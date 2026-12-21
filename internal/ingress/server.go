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
)

type completedRequest struct {
	service string
	pin     BackendLease
}
type instance struct {
	// queue holds the requests waiting for a free slot (limits.go).
	queue           slotQueue
	controlDraining atomic.Bool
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
	workers, handlers    sync.WaitGroup
	connections          atomic.Int64
	transport            *backendTransports
	buffer               *copyPool
	proxyFailures        uint64
	lastProxyFailure     string
	lastProxyFailureMS   int64
	// proxyFailureLog paces the per-request failure lines.
	proxyFailureLog     failureLog
	healthFailures      uint64
	lastHealthFailure   string
	saves               uint64 // record writes, for tests that check an idle instance stays idle
	lastHealthFailureMS int64
	flows               map[uint64]activeFlow
	flowSequence        uint64
	availability        map[string]bool
	certificateFailures map[string]string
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
	return make([]byte, 32<<10)
}
func (p *copyPool) Put(b []byte) {
	if cap(b) == 32<<10 {
		p.buffers.Put(b[:32<<10])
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
	ctx, cancel := context.WithTimeoutCause(i.ctx, time.Duration(s.DialTimeoutMS+s.ResponseHeaderTimeoutMS)*time.Millisecond, errDefaultResponseTimeout)
	defer cancel()
	u := backendURL(b)
	u.Path = b.HealthPath
	req, _ := http.NewRequestWithContext(withBackendServer(ctx, b), http.MethodGet, u.String(), nil)
	started := time.Now()
	res, err := i.transport.RoundTrip(req)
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
func (i *instance) recordHealth(svc Service, b BackendSpec, healthy bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	r := i.copyRecord()
	current, exists := backendByID(r.Spec, b.ID, b.Generation)
	if !exists || !sameBackend(current, b) {
		return // an old verdict cannot update its replacement
	}
	if current.Suspended || i.heldUnacquiredLocked(svc.ID, current) {
		healthy = false
	}
	bal, e := RestoreBalancer(r.Balances[svc.ID])
	was := false
	if e == nil {
		if prior, ok := bal.entry(b.ID, b.Generation); ok {
			// Never observed counts as healthy: a first failed check is
			// news, a first good one is not.
			was = prior.spec.Healthy || prior.spec.ObservedAt == 0
		}
		e = bal.ObserveHealth(Backend{ID: b.ID, Generation: b.Generation, Weight: b.Weight, Capacity: b.Capacity, Healthy: healthy, Draining: backendDraining(r, current), ObservedAt: uint64(time.Now().UnixMilli())}, true)
	}
	if e == nil {
		r.Balances[svc.ID] = bal.Checkpoint()
		e = i.save(r)
	}
	if e != nil {
		i.failed = e
		return
	}
	i.healthEvent(r.Spec, current, "health check", was, healthy)
}

// heldDownAgainstHub says whether the balancer holds a backend unhealthy
// although the hub still counts its target healthy and nothing else holds it
// down. That happens when the backend was suspended (its owner lost) and came
// back: nothing sends a request to a suspended backend, so no failed request
// or check ever marks the hub's row down, and the same verdict is not newer
// than the one already applied. It only reads the journal.
func (i *instance) heldDownAgainstHub(svc Service, b BackendSpec) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	held := false
	for _, j := range i.record.Balances[svc.ID].Backends {
		if j.Spec.ID == b.ID && j.Spec.Generation == b.Generation {
			held = !j.Spec.Healthy && j.Spec.ObservedAt != 0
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
	i.manager.health.down(healthTargetKey(current), time.Now())
	bal, e := RestoreBalancer(r.Balances[service])
	was := false
	if e == nil {
		if prior, ok := bal.entry(current.ID, current.Generation); ok {
			was = prior.spec.Healthy || prior.spec.ObservedAt == 0
		}
		e = bal.ObserveHealth(Backend{ID: current.ID, Generation: current.Generation, Weight: current.Weight, Capacity: current.Capacity, Healthy: false, Draining: backendDraining(r, current), ObservedAt: uint64(time.Now().UnixMilli())}, true)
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
		s := i.record.Spec
		i.mu.Unlock()
		now := time.Now()
		last := time.Unix(0, i.lastRequest.Load())
		current := map[string]bool{}
		for _, svc := range s.Services {
			for _, b := range svc.Backends {
				key := backendKey(svc.ID, b)
				current[key] = true
				target := healthTargetKey(b)
				result, check := i.manager.health.round(target, i, i.manager.recheckOf(s), time.Duration(s.HealthIntervalMS)*time.Millisecond, last, now)
				if fresh(key, result) {
					i.recordHealth(svc, b, result.healthy)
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
						i.recordHealth(svc, b, r.healthy)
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
	if limit := i.manager.maxRequests(s); i.requests() >= limit {
		// Full: wait for a slot (the node's queue), then look again.
		i.mu.Unlock()
		ok, why := i.waitSlot(r.Context(), func() bool {
			i.mu.Lock()
			if i.started && !i.closing && i.failed == nil && !i.record.Spec.Lifecycle.Drain && !i.controlDraining.Load() && i.requests() < i.manager.maxRequests(i.record.Spec) {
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
		s = i.record.Spec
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
	if enroll, ok := i.manager.nodeEnroll(r); ok {
		event.Route = "node-enroll"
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
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		enroll(w, r, event.Source)
		return
	}
	route := *shared.Tree
	event.Route = route.ID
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
		failed("route-requests-limit")
		i.mu.Unlock()
		errorpage.Error(w, r, "ingress unavailable", http.StatusServiceUnavailable)
		return
	}
	candidate := i.copyRecord()
	bal, err := RestoreBalancer(candidate.Balances[route.Service])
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
	if err == nil {
		kind = "backends-empty"
		pin, err = bal.AcquireWith(uint64(time.Now().UnixMilli()), policy, selection)
	}
	if err == nil {
		candidate.Balances[route.Service] = bal.Checkpoint()
		i.keepLeases(candidate)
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
	parent := i.ctx
	transport := i.transport
	buffers := i.buffer
	i.mu.Unlock()
	defer i.handlers.Done()
	defer func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.routeRequests[counter]--; i.routeRequests[counter] <= 0 {
			delete(i.routeRequests, counter)
		}
		if pin.Backend == "" {
			return
		}
		id := fmt.Sprintf("%s/%s/%d", route.Service, pin.Backend, pin.Lease.Token)
		i.returns[id] = completedRequest{route.Service, pin}
		if e := i.retryReturns(); e != nil {
			i.failed = e
		}
	}()
	deadline, cancelDeadline := context.WithTimeout(r.Context(), budget.timeout)
	defer cancelDeadline()
	ctx, cancelCause := context.WithCancelCause(deadline)
	cancel := func() { cancelCause(nil) }
	defer cancel()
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
	i.flows[flowID] = activeFlow{target: target, cancel: func() { cancel(); _ = http.NewResponseController(w).SetWriteDeadline(time.Now()) }}
	if i.controlDrain.Draining && uint64(time.Now().Unix()) >= i.controlDrain.Deadline || i.backendControlExpired(target.Backend, uint64(time.Now().Unix())) {
		i.flows[flowID].cancel()
	}
	i.mu.Unlock()
	defer func() { i.mu.Lock(); delete(i.flows, flowID); i.mu.Unlock() }()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	r = r.WithContext(withBackendServer(context.WithValue(ctx, upstreamTargetKey{}, upstreamTarget{key: i.key, route: route.ID, backend: pin.Backend}), selected))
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
	var proxyTransport http.RoundTripper = timed
	if policy.Retry > 0 && (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.ContentLength == 0 {
		excluded := selection.Exclude
		proxyTransport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
			for attempt := 0; ; attempt++ {
				response, err := timed.RoundTrip(request)
				var operation *net.OpError
				if err == nil || attempt >= policy.Retry || !errors.As(err, &operation) || operation.Op != "dial" || ctx.Err() != nil {
					return response, err
				}
				i.mu.Lock()
				id := fmt.Sprintf("%s/%s/%d", route.Service, pin.Backend, pin.Lease.Token)
				i.returns[id] = completedRequest{route.Service, pin}
				if releaseErr := i.retryReturns(); releaseErr != nil {
					i.failed = releaseErr
					i.mu.Unlock()
					return nil, releaseErr
				}
				excluded[pin.Backend] = true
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
				if e != nil {
					pin = BackendLease{}
					i.mu.Unlock()
					return nil, e
				}
				selected = selection.Backends[pin.Backend]
				event.Backend = pin.Backend
				if flow, ok := i.flows[flowID]; ok {
					flow.target.Backend = pin.Backend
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
		})
	}
	proxyStarted := time.Now()
	proxy := &httputil.ReverseProxy{Transport: proxyTransport, BufferPool: buffers, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0), Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(backendURL(selected))
		p.Out.URL.Path = p.In.URL.Path
		p.Out.URL.RawPath = ""
		p.Out.Host = r.Host
		p.SetXForwarded()
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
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
			logsub.Infof(logsub.Ingress, "ingress: %s/%s request to backend %s generation %d %s failed after %dms: %s%s", s.Tenant, s.App, pin.Backend, pin.Lease.Generation, net.JoinHostPort(selected.where(), strconv.Itoa(int(selected.Port))), i.lastProxyFailureMS, i.lastProxyFailure, suppressed)
		}
		if dial {
			// The backend cannot be reached: down now, 503, and its
			// recheck starts (health()).
			i.markDown(route.Service, pin)
		}
		i.mu.Unlock()
		code := http.StatusBadGateway
		if dial {
			code = http.StatusServiceUnavailable
		}
		var max *http.MaxBytesError
		if cause := context.Cause(ctx); errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(cause, errIdleTimeout) || errors.Is(cause, errResponseTimeout) {
			code = http.StatusGatewayTimeout
		} else if errors.As(err, &max) {
			code = http.StatusRequestEntityTooLarge
		}
		errorpage.Error(w, r, http.StatusText(code), code)
	}}
	proxy.ServeHTTP(w, r)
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
	case errors.Is(cause, errIdleTimeout):
		return "request-idle"
	case errors.Is(cause, errResponseTimeout), errors.Is(cause, errDefaultResponseTimeout):
		return "upstream-timeout"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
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
