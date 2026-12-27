// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/errorpage"
)

type activeFlow struct {
	target RequestTarget
	cancel context.CancelFunc
	// at is the backend the request is pinned to.
	at       pinnedTo
	started  time.Time
	realtime bool       // the response is long lived
	turned   func() int // what the tree has done to its route since
	// halted is when the address was first seen stopped, zero while it serves.
	halted   time.Time
	leaving  time.Time // when at was first seen leaving, zero while it stays
	stopping time.Time // when at was first seen being stopped, zero otherwise
	// cut ends the request because its backend is leaving; nil once used.
	cut func()
}
type metricResponse struct {
	http.ResponseWriter
	status int
	sent   uint64
	idle   *idleWatch
	clock  *routeClock
	// upgraded is set once the response switched protocols: its bytes no
	// longer pass through Write or the request body.
	upgraded *upgradedBody
}

// upgradedBody is the backend side of an upgraded connection. A byte moved
// either way resets the idle watch and is counted.
type upgradedBody struct {
	io.ReadWriteCloser
	idle           *idleWatch
	sent, received atomic.Uint64
	// lost is the node connection failing under the backend's bytes.
	lost atomic.Pointer[error]
}

// watchUpgrade wraps resp's body, the backend connection of a 101.
func watchUpgrade(resp *http.Response, idle *idleWatch) *upgradedBody {
	conn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		return nil
	}
	u := &upgradedBody{ReadWriteCloser: conn, idle: idle}
	resp.Body = u
	return u
}

func (u *upgradedBody) Read(p []byte) (int, error) {
	n, err := u.ReadWriteCloser.Read(p)
	if n > 0 {
		u.sent.Add(uint64(n))
		u.idle.touch()
	}
	if err != nil && err != io.EOF && nodeConnectionLost(err) {
		u.lost.Store(&err)
	}
	return n, err
}

func (u *upgradedBody) Write(p []byte) (int, error) {
	n, err := u.ReadWriteCloser.Write(p)
	if n > 0 {
		u.received.Add(uint64(n))
		u.idle.touch()
	}
	return n, err
}

// CloseWrite passes a half close on. A backend that cannot half close is
// treated as the proxy treats one without the method: the copy ends.
func (u *upgradedBody) CloseWrite() error {
	if c, ok := u.ReadWriteCloser.(interface{ CloseWrite() error }); ok {
		return c.CloseWrite()
	}
	return errNoHalfClose
}

var errNoHalfClose = errors.New("ingress: the upgraded backend connection cannot half close")

func (w *metricResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *metricResponse) WriteHeader(status int) {
	// Informational responses precede the final response and must still reach
	// the client. A 101 switches protocols and is itself the final response.
	if w.status == 0 && (status < 100 || status >= 200 || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *metricResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	n, e := w.clock.write(func() (int, error) { return w.ResponseWriter.Write(p) })
	w.sent += uint64(n)
	if n > 0 {
		w.idle.touch()
	}
	return n, e
}
func (w *metricResponse) Flush() {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	_, _ = w.clock.write(func() (int, error) { return 0, http.NewResponseController(w.ResponseWriter).Flush() })
}

type metricBody struct {
	io.ReadCloser
	read uint64
	idle *idleWatch
}

func (r *metricBody) Read(p []byte) (int, error) {
	if r.ReadCloser == nil {
		return 0, io.EOF
	}
	n, e := r.ReadCloser.Read(p)
	r.read += uint64(n)
	if n > 0 {
		r.idle.touch()
	}
	return n, e
}
func (r *metricBody) Close() error {
	if r.ReadCloser == nil {
		return nil
	}
	return r.ReadCloser.Close()
}

// A reset closes the stream without an HTTP response code. The caller records
// that fact separately from ordinary implicit or explicit HTTP responses.
func blockResponse(w http.ResponseWriter, r *http.Request, b Block) (reset bool) {
	if b.Response == "reset" {
		controller := http.NewResponseController(w)
		conn, _, e := controller.Hijack()
		if e == nil {
			_ = conn.Close()
			return true
		}
		if http.NewResponseController(w).SetWriteDeadline(time.Now()) == nil {
			return true
		}
	}
	status := 503
	if b.Response == "403" {
		status = 403
	}
	if status == http.StatusServiceUnavailable {
		retry := uint64(1)
		now := uint64(time.Now().Unix())
		if b.ExpiresAt > now {
			retry = b.ExpiresAt - now
		}
		w.Header().Set("Retry-After", strconv.FormatUint(retry, 10))
	}
	errorpage.Error(w, r, http.StatusText(status), status)
	return false
}

func (m *Manager) SetBlocks(revision uint64, node string, blocks []Block, now uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.management == nil {
		m.management = NewManagement()
	}
	if err := m.management.UpdateBlocks(revision, node, blocks, now); err != nil {
		return err
	}
	if m.node == "" {
		m.node = node
		m.self.Store(&node)
	} else if m.node != node {
		return ErrRoute
	}
	for _, block := range blocks {
		applied := false
		code := "TARGET_MISSING"
		if block.Node != "" && block.Node != node {
			m.management.ReportApplication(block.ID, false, now, "NODE_NOT_TARGET")
			continue
		}
		if block.Scope == "node" {
			applied = true
		}
		if block.Scope == "gateway" {
			m.gatewayMu.Lock()
			for _, g := range m.gateways {
				applied = applied || block.Gateway == "both" || block.Gateway == g.kind
			}
			m.gatewayMu.Unlock()
		}
		for _, instance := range m.instances {
			instance.mu.Lock()
			s := instance.record.Spec
			gone := instance.record.Gone
			instance.mu.Unlock()
			if gone {
				continue
			}
			gateways := map[string]bool{}
			m.gatewayMu.Lock()
			for _, g := range m.gateways {
				gateways[g.kind] = true
			}
			m.gatewayMu.Unlock()
			for _, route := range m.treeRoutes(s) {
				for _, service := range s.Services {
					if service.ID != route.Service {
						continue
					}
					backends := service.Backends
					if len(backends) == 0 {
						backends = []BackendSpec{{}}
					}
					for _, backend := range backends {
						target := RequestTarget{Tenant: s.Tenant, App: s.App, Node: node, Key: instance.key, Route: route, Service: service.ID, Backend: backend.ID}
						if block.Scope == "source" {
							if prefix, err := netip.ParsePrefix(block.Source); err == nil {
								target.Source = prefix.Addr()
							}
						}
						// "both" is a route declaration, never a request gateway.
						// Use the same concrete listener kind as live request matching.
						for kind := range gateways {
							if gatewayIncludes(route.Gateway, kind) {
								target.Gateway = kind
								applied = applied || block.Matches(target, max(now, block.CreatedAt))
							}
						}
					}
				}
			}
		}
		if applied {
			code = ""
		}
		m.management.ReportApplication(block.ID, applied, now, code)
	}
	for _, i := range m.instances {
		i.mu.Lock()
		for _, flow := range i.flows {
			if b, ok := m.management.Match(flow.target, now); ok && b.CutExisting {
				flow.cancel()
			}
		}
		i.mu.Unlock()
	}
	return nil
}
func (m *Manager) Metrics(key string, nowMS uint64) Metrics {
	if m.management == nil {
		return Metrics{WindowSeconds: 60}
	}
	return m.management.Snapshot(key, nowMS)
}
func (m *Manager) BlockApplications() []BlockApplication {
	if m.management == nil {
		return nil
	}
	return m.management.Applications()
}
func (m *Manager) Snapshot(key string, nowMS uint64) (InstanceSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.instances[key]
	if i == nil || m.closed {
		return InstanceSnapshot{}, false
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	r := i.record
	out := InstanceSnapshot{ControlRevision: m.controlRevision, Generation: r.Generation, Revision: r.Revision, ObservedAt: nowMS, Ready: i.started && !i.closing && i.failed == nil && !r.Spec.Lifecycle.Drain, Draining: r.Spec.Lifecycle.Drain, Connections: int(i.connections.Load()), Requests: i.requests()}
	out.Draining = out.Draining || i.controlDraining.Load()
	out.Ready = out.Ready && !out.Draining
	out.DrainRevision, out.DrainStartedAt, out.DrainDeadline = i.controlDrain.Revision, i.controlDrain.StartedAt, i.controlDrain.Deadline
	out.Certificates = m.certificateObservations(r.Spec)
	if i.failed != nil {
		out.Error = "ingress-failed"
	}
	for _, service := range r.Spec.Services {
		j := r.Balances[service.ID]
		for _, b := range service.Backends {
			row := BackendSnapshot{ID: b.ID, Task: b.Task, Node: b.Node, Network: b.Network, Address: b.where(), Port: b.Port, Weight: b.Weight, Generation: b.Generation, Draining: b.Draining}
			for _, v := range j.Backends {
				if v.Spec.ID == b.ID {
					row.Healthy = v.Spec.Healthy && !v.Spec.Draining
					row.ObservedAt = v.Spec.ObservedAt
				}
			}
			out.Backends = append(out.Backends, row)
		}
	}
	if m.management != nil {
		out.Metrics = m.management.Snapshot(key, nowMS)
		out.BlockRevision, out.Blocks = m.management.BlockSnapshot()
	}
	return out, true
}

// Event contains only public identities and codes, never request headers,
// bodies, query strings or a transport error's arbitrary text.
type Event struct {
	Kind, Node, Gateway, Tenant, App, RouteID, Host, Prefix string
	Value                                                   uint64
	ObservedAt                                              uint64
}

func (m *Manager) SetEventSink(sink func(Event)) {
	m.eventMu.Lock()
	m.eventSink = sink
	m.eventMu.Unlock()
}
func (m *Manager) emit(event Event) {
	m.eventMu.Lock()
	sink := m.eventSink
	m.eventMu.Unlock()
	if sink != nil {
		event.Node = m.node
		event.ObservedAt = uint64(time.Now().UnixMilli())
		sink(event)
	}
}

type upstreamTargetKey struct{}
type upstreamTarget struct{ key, route, backend string }
type observedBackendConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *observedBackendConn) Close() error { err := c.Conn.Close(); c.once.Do(c.release); return err }

// NetConn is the dialed connection, for what it is carried by.
func (c *observedBackendConn) NetConn() net.Conn { return c.Conn }

// observed counts conn as an open connection of the request that dialed it,
// until it is closed.
func (i *instance) observed(ctx context.Context, conn net.Conn) net.Conn {
	target, ok := ctx.Value(upstreamTargetKey{}).(upstreamTarget)
	if !ok || i.manager.management == nil {
		return conn
	}
	release := i.manager.management.ConnectionOpened(target.key, target.route, target.backend)
	return &observedBackendConn{Conn: conn, release: release}
}
func (i *instance) dialBackend(s Spec) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: time.Duration(s.DialTimeoutMS) * time.Millisecond, KeepAlive: -1}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if isGrantHost(address) {
			conn, err := i.dialGranted(ctx, s)
			if err != nil {
				return nil, err
			}
			return i.observed(ctx, conn), nil
		}
		conn, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return i.observed(ctx, conn), nil
	}
}
