// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"golang.org/x/net/http2"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/fdstore"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/rolebudget"
)

type GatewayConfiguration struct {
	External Gateway `yaml:"external"`
	Local    Gateway `yaml:"local"`
}
type Gateway struct {
	Enabled        bool           `yaml:"enabled"`
	Addresses      []netip.Addr   `yaml:"addresses"`
	Ports          []uint16       `yaml:"ports"`
	AllowedSources []netip.Prefix `yaml:"sources,omitempty"`
	Listeners      []Listener     `yaml:"listeners"`
}

// gatewayBinding is the instance and Spec that one tree target resolved to.
type gatewayBinding struct {
	instance *instance
	spec     Spec
}
type sharedGateway struct {
	mu         sync.RWMutex
	manager    *Manager
	kind       string
	definition Listener
	allowed    []netip.Prefix
	listener   net.Listener
	packet     net.PacketConn
	server     *http.Server
	quic       *http3.Server
	workers    sync.WaitGroup
	// fallback takes the connections read for a server name that go to the
	// HTTP server (mu); peeking counts those still being read.
	fallback             *fallbackListener
	peeking              peekCounter
	failure              string
	sourceRejected       atomic.Uint64
	unmatched            atomic.Uint64
	unmatchedLog         atomic.Int64
	connections          atomic.Int64
	rejectionSecond      int64
	rejectionsThisSecond uint64
}

// Validate reports the first problem of c; the error is ErrRoute with the
// gateway and field that is wrong, so a person can fix gateways.yaml.
func (c GatewayConfiguration) Validate() error {
	addresses := map[netip.Addr]bool{}
	listeners := map[string]bool{}
	ports := map[string]bool{}
	for _, side := range []struct {
		name string
		g    Gateway
	}{{"external", c.External}, {"local", c.Local}} {
		g := side.g
		bad := func(format string, args ...any) error {
			return fmt.Errorf("%w: %s: %s", ErrRoute, side.name, fmt.Sprintf(format, args...))
		}
		if len(g.Addresses) > 64 || len(g.Ports) > 64 || len(g.Listeners) > 64 || len(g.AllowedSources) > 256 {
			return bad("at most 64 addresses, 64 ports, 64 listeners and 256 sources")
		}
		local := map[netip.Addr]bool{}
		for _, a := range g.Addresses {
			if !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a.Is4In6() || a.Zone() != "" {
				return bad("address %s is not a usable unicast address", a)
			}
			if addresses[a] {
				return bad("address %s is listed twice (or in both gateways)", a)
			}
			addresses[a] = true
			local[a] = true
		}
		allowedPorts := map[uint16]bool{}
		for _, p := range g.Ports {
			if p == 0 || allowedPorts[p] {
				return bad("port %d is zero or listed twice", p)
			}
			allowedPorts[p] = true
		}
		for _, p := range g.AllowedSources {
			if !p.IsValid() || p != p.Masked() || p.Addr().Is4In6() {
				return bad("source %s is not a network prefix (write it like 10.0.0.0/8)", p)
			}
		}
		for _, l := range g.Listeners {
			a, e := netip.ParseAddrPort(l.Address)
			switch {
			case l.ID == "":
				return bad("a listener has no id")
			case e != nil:
				return bad("listener %s: address %q is not ADDRESS:PORT", l.ID, l.Address)
			case !local[a.Addr()]:
				return bad("listener %s: %s is not one of the gateway's addresses", l.ID, a.Addr())
			case !allowedPorts[a.Port()]:
				return bad("listener %s: port %d is not one of the gateway's ports", l.ID, a.Port())
			case listeners[l.ID]:
				return bad("listener id %s is used twice", l.ID)
			case l.Shared != "":
				return bad("listener %s: shared is not set in gateways.yaml", l.ID)
			case l.HTTP3 && !l.TLS:
				return bad("listener %s: http3 needs tls", l.ID)
			case ports[l.Address]:
				return bad("listener %s: %s is used by another listener", l.ID, l.Address)
			}
			listeners[l.ID] = true
			ports[l.Address] = true
		}
		if g.Enabled {
			switch {
			case len(g.Addresses) == 0:
				return bad("enabled needs addresses")
			case len(g.Ports) == 0:
				return bad("enabled needs ports")
			case len(g.Listeners) == 0:
				return bad("enabled needs listeners")
			}
		}
	}
	return nil
}

// ConfigureGateways is installation configuration, not an app-created socket.
// A caller must configure before reconciling apps. Runtime rule changes use the
// same sockets through attachShared and do not restart another tenant's server.
func (m *Manager) ConfigureGateways(c GatewayConfiguration, clusterAddresses []netip.Addr) error {
	if c.Validate() != nil {
		return ErrRoute
	}
	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	if len(m.gateways) != 0 {
		return ErrRoute
	}
	if m.gateways == nil {
		m.gateways = map[string]*sharedGateway{}
	}
	m.gatewayConfiguration = c
	m.gatewayClusterAddresses = append([]netip.Addr(nil), clusterAddresses...)
	m.gatewayClasses = map[netip.Addr]string{}
	for _, address := range c.External.Addresses {
		m.gatewayClasses[address] = "external"
	}
	for _, address := range c.Local.Addresses {
		m.gatewayClasses[address] = "local"
	}
	for _, pair := range []struct {
		kind    string
		gateway Gateway
	}{{"external", c.External}, {"local", c.Local}} {
		g := pair.gateway
		if !g.Enabled {
			continue
		}
		sources := append([]netip.Prefix(nil), g.AllowedSources...)
		if pair.kind == "local" && len(sources) == 0 {
			for _, p := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"} {
				sources = append(sources, netip.MustParsePrefix(p))
			}
			for _, a := range clusterAddresses {
				if a.IsValid() {
					sources = append(sources, netip.PrefixFrom(a, a.BitLen()))
				}
			}
		}
		for _, l := range g.Listeners {
			m.gateways[l.ID] = &sharedGateway{manager: m, kind: pair.kind, definition: l, allowed: sources}
		}
	}
	// Sockets an earlier sfcd kept stay until the configuration this node
	// serves is known (settleGatewaySocketsLocked): node.yaml may name no
	// gateway while the cluster's record for this node names them.
	return nil
}

// SettleGateways drops the sockets an earlier sfcd kept for listeners
// this node does not have, for a node the cluster has no gateway record
// for (node.yaml decides). UpdateGateways does the same for the cluster's.
func (m *Manager) SettleGateways() {
	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	m.settleGatewaySocketsLocked()
}

// settleGatewaySocketsLocked drops every kept gateway socket the current
// gateways do not name: it would queue connections nobody accepts. It
// runs once the configuration this node serves is known, never at Open:
// there, before the cluster's record was applied, it dropped the sockets
// the record was about to listen on, which closed them and reset the
// connections that waited through the restart (lab 2026-12-06 13:42 KST).
func (m *Manager) settleGatewaySocketsLocked() {
	wanted := map[string]bool{}
	for _, g := range m.gateways {
		for _, name := range g.storeNames() {
			wanted[name] = true
		}
	}
	for _, g := range m.gatewayRetirements {
		for _, name := range g.storeNames() {
			wanted[name] = true
		}
	}
	fdstore.ForgetUnused(gatewayStorePrefix, wanted)
}

// gatewayStorePrefix names the gateway sockets in the service manager's
// store (internal/fdstore).
const gatewayStorePrefix = "sfc-ingress"

func (g *sharedGateway) family() string {
	if a, _ := netip.ParseAddrPort(g.definition.Address); a.Addr().Is6() {
		return "6"
	}
	return "4"
}

func (g *sharedGateway) storeName(network string) string {
	return fdstore.ListenName(gatewayStorePrefix, network, g.listenAddress())
}

// listenAddress is the address the gateway's sockets open. It is the
// listener's own address, except for an external listener whose address is
// not on this node (a NAT public IP, Jay 2026-12-10): that one opens the
// node's bind address (node.yaml bind, else listen) on the listener's port,
// or the wildcard of its family when that bind address does not fit.
func (g *sharedGateway) listenAddress() string {
	a, err := netip.ParseAddrPort(g.definition.Address)
	if err != nil || g.kind != "external" {
		return g.definition.Address
	}
	if local, e := localInterfaceAddress(a.Addr()); e != nil || local {
		return g.definition.Address
	}
	host := netip.IPv4Unspecified()
	if a.Addr().Is6() {
		host = netip.IPv6Unspecified()
	}
	if b := g.manager.nodeBindHost(); b.IsValid() && b.Is4() == host.Is4() {
		if b.IsUnspecified() {
			host = b
		} else if local, e := localInterfaceAddress(b); e == nil && local {
			host = b
		}
	}
	return netip.AddrPortFrom(host, a.Port()).String()
}

// storeNames are the store names of the gateway's sockets: TCP, and UDP
// with HTTP/3.
func (g *sharedGateway) storeNames() []string {
	out := []string{g.storeName("tcp" + g.family())}
	if g.definition.HTTP3 {
		out = append(out, g.storeName("udp"+g.family()))
	}
	return out
}

// forgetSockets drops the gateway's stored sockets: it is closed for good,
// not for an sfcd restart.
func (g *sharedGateway) forgetSockets() {
	for _, name := range g.storeNames() {
		fdstore.Forget(name)
	}
}

// ServerName is the Server header of every ingress response, the ingress
// server's watermark (Jay 2026-11-30). It replaces a backend's own.
const ServerName = "seafield"

// serverHeaderWriter sets Server on the response head, after a proxy has
// copied the backend's headers. Unwrap keeps flush, hijack and deadlines
// reachable through http.ResponseController.
type serverHeaderWriter struct{ http.ResponseWriter }

func (s serverHeaderWriter) WriteHeader(code int) {
	s.Header().Set("Server", ServerName)
	s.ResponseWriter.WriteHeader(code)
}

func (s serverHeaderWriter) Write(b []byte) (int, error) {
	s.Header().Set("Server", ServerName)
	return s.ResponseWriter.Write(b)
}

func (s serverHeaderWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (g *sharedGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Server", ServerName)
	w = serverHeaderWriter{w}
	if addr, err := netip.ParseAddrPort(r.RemoteAddr); err == nil && !g.sourceAllowed(net.TCPAddrFromAddrPort(addr)) {
		g.rejectSource()
		blockResponse(w, r, Block{Response: "reset"})
		return
	}
	name, e := requestHost(r)
	if e != nil {
		errorpage.Error(w, r, "invalid authority", 400)
		return
	}
	// /.seafield/ is Seafield's own path on every host: the error pages'
	// pictures, never passed to an app.
	if errorpage.ServeAsset(w, r) {
		return
	}
	g.manager.waitTreeReady(r.Context())
	if g.serveTree(w, r, name) {
		return
	}
	// The ingress tree is the only route: a host it does not know here
	// has none.
	g.unmatched.Add(1)
	g.logUnmatched(name)
	errorpage.Error(w, r, "404 page not found", http.StatusNotFound)
}

func gatewayIncludes(rule, kind string) bool {
	return rule == "both" || rule == kind || rule == "" && kind == "local"
}

type gatewayRequestKey struct{}
type gatewayRequest struct {
	Gateway, Route string
	// Tree is the route the ingress tree chose (tree_router.go); the
	// instance serves it without matching its own table.
	Tree *Route
	// Failure, when set, receives the instance's own failure kind before
	// it answers (event.Failure), for the tree's error rules.
	Failure *string
	// Turned reports what the tree has since done to the slot and entry that
	// chose this route.
	Turned func() int
}

func (g *sharedGateway) startLocked() error {
	family := g.family()
	// The sockets outlive an sfcd restart in the service manager's store,
	// so connections wait in the kernel instead of being refused while sfcd
	// is down (근본 수정 2).
	address := g.listenAddress()
	listener, kept, e := fdstore.ListenKept(g.storeName("tcp"+family), "tcp"+family, address)
	if e != nil {
		return e
	}
	// When a restarted sfcd takes connections again (tools/swap-timeline).
	// "kept" shows the restart kept the socket and its queued connections;
	// "new" after a restart means the service manager dropped the store
	// (FileDescriptorStorePreserve needs systemd 254 or later).
	socket := "new socket"
	if kept {
		socket = "kept from the previous sfcd"
	}
	if address != g.definition.Address {
		logsub.Infof(logsub.Ingress, "ingress: gateway %s (announced %s) listening on %s (%s)", g.definition.ID, g.definition.Address, address, socket)
	} else {
		logsub.Infof(logsub.Ingress, "ingress: gateway listening on %s (%s)", g.definition.Address, socket)
	}
	var config *tls.Config
	if g.definition.TLS {
		config = g.manager.dynamicCertificateConfig(func(hello *tls.ClientHelloInfo, name string) error {
			// Right after a restart the tree may not be in yet: wait
			// for it rather than fail the handshake (tree_ready.go).
			g.manager.waitTreeReady(hello.Context())
			if !g.treeKnowsHost(name) {
				g.unmatched.Add(1)
				g.logUnmatched(name)
				if g.registeredApex(name) {
					return errUnroutedDomain
				}
				return errUnknownHost
			}
			return nil
		})
	}
	server := &http.Server{Handler: g, ReadHeaderTimeout: gatewayHandshakeTimeout, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 64 << 10, TLSConfig: config, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return g.manager.ctx }, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		if tlsConn, ok := c.(*tls.Conn); ok {
			c = tlsConn.NetConn()
		}
		if owned, ok := c.(*gatewayConn); ok {
			return context.WithValue(ctx, gatewayConnectionKey{}, owned)
		}
		return ctx
	}}
	if config != nil {
		if e = http2.ConfigureServer(server, &http2.Server{MaxConcurrentStreams: 1024}); e != nil {
			listener.Close()
			return e
		}
	}
	var packet net.PacketConn
	var qs *http3.Server
	if g.definition.HTTP3 {
		packet, e = fdstore.ListenPacket(g.storeName("udp"+family), "udp"+family, address)
		if e != nil {
			listener.Close()
			return e
		}
		qs = &http3.Server{TLSConfig: config.Clone(), Handler: g, MaxHeaderBytes: 64 << 10, IdleTimeout: 30 * time.Second, QUICConfig: &quic.Config{MaxIncomingStreams: 1024, MaxIncomingUniStreams: 16}, ConnContext: g.quicContext}
	}
	g.listener, g.server, g.packet, g.quic = listener, server, packet, qs
	g.failure = ""
	if config != nil {
		// Connections that were read for a server name and are not passed
		// through reach the same server through this second listener.
		g.fallback = newFallbackListener(listener.Addr())
		fallback := g.fallback
		g.workers.Add(1)
		go func() {
			defer g.workers.Done()
			_ = server.ServeTLS(fallback, "", "")
		}()
	}
	g.workers.Add(1)
	go func() {
		defer g.workers.Done()
		limited := &gatewayListener{Listener: listener, gateway: g}
		var err error
		if config != nil {
			err = server.ServeTLS(limited, "", "")
		} else {
			err = server.Serve(limited)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			g.mu.Lock()
			g.failure = "listener-down"
			g.mu.Unlock()
			g.manager.emit(Event{Kind: "ingress-listener-down", Gateway: g.kind})
		}
	}()
	if qs != nil {
		g.workers.Add(1)
		go func() {
			defer g.workers.Done()
			err := qs.Serve(&gatewayPacketConn{PacketConn: packet, gateway: g})
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				g.mu.Lock()
				g.failure = "listener-down"
				g.mu.Unlock()
				g.manager.emit(Event{Kind: "ingress-listener-down", Gateway: g.kind})
			}
		}()
	}
	return nil
}
func (g *sharedGateway) stop() {
	g.mu.Lock()
	server, qs, listener, packet, fallback := g.server, g.quic, g.listener, g.packet, g.fallback
	g.server, g.quic, g.listener, g.packet, g.fallback = nil, nil, nil, nil, nil
	g.mu.Unlock()
	if fallback != nil {
		_ = fallback.Close()
	}
	if server != nil {
		_ = server.Close()
	}
	if qs != nil {
		_ = qs.Close()
	}
	if listener != nil {
		_ = listener.Close()
	}
	if packet != nil {
		_ = packet.Close()
	}
	g.workers.Wait()
	if listener != nil {
		g.manager.emit(Event{Kind: "ingress-listener-down", Gateway: g.kind})
	}
}
func (g *sharedGateway) sourceAllowed(address net.Addr) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.kind != "local" {
		return true
	}
	host, _, e := net.SplitHostPort(address.String())
	if e != nil {
		return false
	}
	ip, e := netip.ParseAddr(host)
	if e != nil {
		return false
	}
	for _, p := range g.allowed {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// gatewayHandshakeTimeout is the server's ReadHeaderTimeout, which also
// bounds the TLS handshake.
var gatewayHandshakeTimeout = 10 * time.Second

type gatewayListener struct {
	net.Listener
	gateway *sharedGateway
}

func (l *gatewayListener) Accept() (net.Conn, error) {
	for {
		c, e := l.Listener.Accept()
		if e != nil {
			return nil, e
		}
		if !l.gateway.sourceAllowed(c.RemoteAddr()) {
			l.gateway.rejectSource()
			c.Close()
			continue
		}
		if l.gateway.connections.Add(1) > 4096 {
			l.gateway.connections.Add(-1)
			c.Close()
			continue
		}
		tuneClient(c)
		gc := &gatewayConn{Conn: c, gateway: l.gateway}
		if l.gateway.readsServerNames() {
			// A passthrough seat sits on this port: the server name decides
			// where the connection goes, read in its own goroutine so that
			// a slow client never holds the accept loop.
			if !l.gateway.peeking.tryAdd(maxPeekingConnections) {
				l.gateway.notePassthrough("too many connections are waiting for their server name: closed")
				gc.Close()
				continue
			}
			go l.gateway.route(gc)
			continue
		}
		return gc, nil
	}
}

type gatewayConnectionKey struct{}
type gatewayConn struct {
	net.Conn
	gateway *sharedGateway
	mu      sync.Mutex
	owners  map[*instance]bool
	// charged is the role budget each owner of this connection took a unit of.
	charged map[*instance]*rolebudget.Budget
	once    sync.Once
	closed  bool
}

func (c *gatewayConn) assign(owner *instance, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if c.owners[owner] {
		return true
	}
	if owner.connections.Add(1) > int64(limit) {
		owner.connections.Add(-1)
		return false
	}
	if rb := owner.manager.roles.Load(); rb != nil {
		if err := rb.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1}); err != nil {
			owner.connections.Add(-1)
			return false
		}
		if c.charged == nil {
			c.charged = map[*instance]*rolebudget.Budget{}
		}
		c.charged[owner] = rb
	}
	if c.owners == nil {
		c.owners = map[*instance]bool{}
	}
	c.owners[owner] = true
	return true
}

// CloseWrite passes a half-close through where the connection has one (the
// L4 engine half-closes a passed-through connection).
func (c *gatewayConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

// leave stops counting the connection against owner's connection limit.
func (c *gatewayConn) leave(owner *instance) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed && c.owners[owner] {
		delete(c.owners, owner)
		owner.connections.Add(-1)
	}
}
func (c *gatewayConn) Close() error {
	err := c.Conn.Close()
	c.release()
	return err
}

// release returns every selected instance exactly once. TCP calls it after
// closing its native connection; QUIC calls it from that connection's context,
// never from a request/stream context or a completed response.
func (c *gatewayConn) release() {
	c.once.Do(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.closed = true
		if c.gateway != nil {
			c.gateway.connections.Add(-1)
		}
		for owner := range c.owners {
			owner.connections.Add(-1)
			if rb := c.charged[owner]; rb != nil {
				rb.Release(rolebudget.Ingress, rolebudget.Cost{Conns: 1})
			}
		}
	})
}

func quicOwnerContext(ctx context.Context, c *quic.Conn, owner *instance, limit int) context.Context {
	// The embedded net.Conn is only the TCP close adapter. QUIC shares the
	// assignment state and uses its own actual connection termination below.
	owned := &gatewayConn{}
	ctx = context.WithValue(ctx, gatewayConnectionKey{}, owned)
	if !owned.assign(owner, limit) {
		owned.release()
		_ = c.CloseWithError(0, "ingress connection capacity")
		return ctx
	}
	context.AfterFunc(c.Context(), owned.release)
	return ctx
}

type gatewayPacketConn struct {
	net.PacketConn
	gateway *sharedGateway
}

func (c *gatewayPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, a, e := c.PacketConn.ReadFrom(p)
		if e != nil {
			return n, a, e
		}
		if !c.gateway.sourceAllowed(a) {
			c.gateway.rejectSource()
			continue
		}
		return n, a, nil
	}
}
func (g *sharedGateway) rejectSource() {
	g.sourceRejected.Add(1)
	now := time.Now().Unix()
	g.mu.Lock()
	if g.rejectionSecond != now {
		g.rejectionSecond = now
		g.rejectionsThisSecond = 0
	}
	g.rejectionsThisSecond++
	spike := g.rejectionsThisSecond == 100
	g.mu.Unlock()
	if spike {
		g.manager.emit(Event{Kind: "ingress-source-rejected-spike", Gateway: g.kind, Value: 100})
	}
}

type SharedGatewayObservation struct {
	ID, Gateway, Address, Error string
	HTTP3                       bool
	Ready                       bool
	SourceRejected              uint64
	Unmatched                   uint64
	// Hosts is no longer filled: the ingress tree read lists the hosts.
	Hosts []SharedHostObservation
}
type SharedHostObservation struct{ Host, Prefix, Tenant, App string }

func (m *Manager) Gateways() []SharedGatewayObservation {
	m.gatewayMu.Lock()
	defer m.gatewayMu.Unlock()
	out := []SharedGatewayObservation{}
	for _, g := range m.gateways {
		g.mu.RLock()
		row := SharedGatewayObservation{ID: g.definition.ID, Gateway: g.kind, Address: g.definition.Address, HTTP3: g.definition.HTTP3, Error: g.failure, SourceRejected: g.sourceRejected.Load(), Unmatched: g.unmatched.Load(), Ready: g.listener != nil && g.failure == ""}
		g.mu.RUnlock()
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// quicContext admits a QUIC connection from an allowed source. Its
// instances are assigned per request, as on TCP.
func (g *sharedGateway) quicContext(ctx context.Context, c *quic.Conn) context.Context {
	if !g.sourceAllowed(c.RemoteAddr()) {
		g.rejectSource()
		c.CloseWithError(0, "source rejected")
		return ctx
	}
	if !g.treeKnowsHost(c.ConnectionState().TLS.ServerName) {
		c.CloseWithError(0, "unknown ingress authority")
		return ctx
	}
	owned := &gatewayConn{}
	context.AfterFunc(c.Context(), owned.release)
	return context.WithValue(ctx, gatewayConnectionKey{}, owned)
}
