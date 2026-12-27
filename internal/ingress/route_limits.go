// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// RouteLimits are one route's own request budgets (app.yaml route
// `limits`, a registry's ingress route). A route without them uses the
// listener's Spec values and has no idle limit. Every value is set (the
// declaration fills its defaults) and stays within the ingress caps below;
// tenant quotas are checked where the route is declared.
type RouteLimits struct {
	// TimeoutMS bounds the whole request, from the first byte to the last. Time
	// spent waiting for the client to take the answer is added, up to clientGrace.
	TimeoutMS int64
	// IdleMS ends a request when no byte moved either way for this long.
	IdleMS int64
	// ResponseMS bounds the wait for the backend's response header.
	ResponseMS int64
	// BodyBytes bounds the request body.
	BodyBytes int64
	// Requests bounds this route's concurrent requests on the listener; it
	// cannot exceed the Spec's MaxRequests.
	Requests int
	// RequestsWritten: the app.yaml line writes Requests. The listener holds
	// such a line to it, and a request over it waits in the queue. A line
	// without it has the listener's own bound.
	RequestsWritten bool `json:",omitempty"`
	// RequestsGiven: the text these limits were read from writes Requests.
	// It is not stored; a plan keeps it as RequestsWritten when it may.
	RequestsGiven bool `json:"-"`
}

// Ingress caps for RouteLimits.
const (
	MaxRouteTimeoutMS  = 24 * 3600 * 1000
	MaxRouteIdleMS     = 3600 * 1000
	MaxRouteResponseMS = 600 * 1000
	MaxRouteBodyBytes  = 64 << 30
)

// Validate checks l against the ingress caps and the listener's request
// budget. IdleMS may not be shorter than ResponseMS: no byte moves while
// the backend prepares its header, so a shorter idle limit would cut the
// wait before the response limit is reached.
func (l RouteLimits) Validate(maxRequests int) error {
	if l.TimeoutMS < 1 || l.TimeoutMS > MaxRouteTimeoutMS || l.IdleMS < 1000 || l.IdleMS > MaxRouteIdleMS || l.ResponseMS < 1 || l.ResponseMS > MaxRouteResponseMS || l.BodyBytes < 1 || l.BodyBytes > MaxRouteBodyBytes || l.Requests < 1 || l.Requests > maxRequests || l.IdleMS < l.ResponseMS {
		return ErrRoute
	}
	return nil
}

// RegistryBlobPath reports whether path is a registry blob transfer: an
// upload under /v2/<name>/blobs/uploads/ or a blob read /v2/<name>/blobs/
// <algorithm>:<hex>. The repository name sits in the middle, so no prefix
// can pick these out.
func RegistryBlobPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/v2/")
	if !ok {
		return false
	}
	if at := strings.Index(rest, "/blobs/uploads"); at > 0 {
		tail := rest[at+len("/blobs/uploads"):]
		return tail == "" || strings.HasPrefix(tail, "/")
	}
	at := strings.LastIndex(rest, "/blobs/")
	if at <= 0 {
		return false
	}
	algorithm, digest, ok := strings.Cut(rest[at+len("/blobs/"):], ":")
	return ok && algorithm != "" && digest != "" && !strings.Contains(digest, "/")
}

// limitsFor picks the route's budgets for one request path.
func limitsFor(r Route, path string) (*RouteLimits, string) {
	if r.BlobLimits != nil && RegistryBlobPath(path) {
		return r.BlobLimits, r.ID + "\x00blob"
	}
	return r.Limits, r.ID
}

// routeBudget is the effective budget of one request on route r.
type routeBudget struct {
	timeout, idle, response time.Duration
	body                    int64
	requests                int
}

func budgetFor(s Spec, l *RouteLimits) routeBudget {
	if l != nil {
		return routeBudget{timeout: time.Duration(l.TimeoutMS) * time.Millisecond, idle: time.Duration(l.IdleMS) * time.Millisecond, response: time.Duration(l.ResponseMS) * time.Millisecond, body: l.BodyBytes, requests: l.Requests}
	}
	return routeBudget{timeout: time.Duration(s.RequestTimeoutMS) * time.Millisecond, response: time.Duration(s.ResponseHeaderTimeoutMS) * time.Millisecond, body: s.MaxBodyBytes, requests: s.MaxRequests}
}

// longestResponse is the transport-wide response header bound. Tree slots
// carry their own Limits, so the transport waits as long as any route may
// (MaxRouteResponseMS) and each request is cut at its own budget.
func longestResponse(s Spec) time.Duration {
	return max(time.Duration(s.ResponseHeaderTimeoutMS), MaxRouteResponseMS) * time.Millisecond
}

var (
	errIdleTimeout            = errors.New("ingress: no bytes moved within the route's idle limit")
	errResponseTimeout        = errors.New("ingress: backend response header exceeded the route's limit")
	errDefaultResponseTimeout = errors.New("ingress: backend response header exceeded the default limit")
)

// idleWatch cancels a request when touch is not called for d.
type idleWatch struct {
	mu    sync.Mutex
	timer *time.Timer
	d     time.Duration
	done  bool
}

func newIdleWatch(d time.Duration, cancel context.CancelCauseFunc) *idleWatch {
	if d <= 0 {
		return nil
	}
	w := &idleWatch{d: d}
	w.timer = time.AfterFunc(d, func() { cancel(errIdleTimeout) })
	return w
}

func (w *idleWatch) touch() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if !w.done {
		w.timer.Reset(w.d)
	}
	w.mu.Unlock()
}

func (w *idleWatch) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.done = true
	w.timer.Stop()
	w.mu.Unlock()
}
