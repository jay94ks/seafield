// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/jay94ks/seafield/internal/logsub"
)

// A cluster app with domains on its own egress allow list asks sfcd, not
// the cluster's upstreams: sfcd sends the engine set-upstreams with this
// resolver (on the sfc-system Bridge gateway, port 53), forwards each
// query to the cluster level's upstreams in order and lets the egress
// domain cache see the answer before the app does
// (devel/proposals/app-egress.md, Jay 2026-11-29 00:12 KST). The engine's
// embedded DNS dials from inside the container's namespace, so the source
// is the container's own address. Only sources in the system Bridge pools
// are answered.
type clusterAppResolver struct {
	mu        sync.Mutex
	listen    netip.AddrPort
	pools     []netip.Prefix
	upstreams []netip.AddrPort
	servers   []*dns.Server
	closed    bool
	// observe sees every answer before it is sent (egressDomains.Observe).
	observe func(source netip.Addr, response *dns.Msg)
	// exchange asks one upstream (services.ExchangeDNSUpstream).
	exchange func(ctx context.Context, peer netip.AddrPort, request *dns.Msg, tcp bool, limit int) (*dns.Msg, error)
}

// clusterAppResolverTimeout bounds one upstream's answer; the engine's
// embedded DNS gives up after a few seconds itself.
const clusterAppResolverTimeout = 2 * time.Second

// set listens on listen (invalid: stop) for sources in pools and forwards
// to upstreams. It reports whether the resolver is listening on listen.
// c.mu is never held while servers stop: a query in progress takes c.mu
// in answer, and a stop waits for it.
func (c *clusterAppResolver) set(listen netip.AddrPort, pools []netip.Prefix, upstreams []netip.AddrPort) bool {
	c.mu.Lock()
	c.pools, c.upstreams = slices.Clone(pools), slices.Clone(upstreams)
	if c.closed || listen == c.listen && (len(c.servers) != 0) == listen.IsValid() {
		on := !c.closed && listen.IsValid()
		c.mu.Unlock()
		return on
	}
	old, was := c.servers, c.listen
	c.servers, c.listen = nil, netip.AddrPort{}
	c.mu.Unlock()
	stopResolverServers(old)
	if len(old) != 0 {
		logsub.For(logsub.Engine).Info("cluster app resolver: stopped", "listen", was)
	}
	if !listen.IsValid() {
		return false
	}
	udp, err := net.ListenPacket("udp", listen.String())
	if err != nil {
		logsub.For(logsub.Engine).Warn("cluster app resolver: could not listen; cluster apps ask the upstreams directly", "listen", listen, "err", err)
		return false
	}
	tcp, err := net.Listen("tcp", listen.String())
	if err != nil {
		_ = udp.Close()
		logsub.For(logsub.Engine).Warn("cluster app resolver: could not listen; cluster apps ask the upstreams directly", "listen", listen, "err", err)
		return false
	}
	servers := []*dns.Server{{PacketConn: udp, Handler: dns.HandlerFunc(c.serve)}, {Listener: tcp, Handler: dns.HandlerFunc(c.serve)}}
	c.mu.Lock()
	if c.closed || len(c.servers) != 0 {
		// closed, or another set won meanwhile
		c.mu.Unlock()
		stopResolverServers(servers)
		return false
	}
	c.servers, c.listen = servers, listen
	c.mu.Unlock()
	logsub.For(logsub.Engine).Info("cluster app resolver: listening", "listen", listen)
	for _, s := range servers {
		go func() { _ = s.ActivateAndServe() }()
	}
	return true
}

// clusterAppResolverStop bounds how long a stop waits for queries in
// progress; their answers are dropped after that.
const clusterAppResolverStop = 200 * time.Millisecond

// stopResolverServers closes the sockets first (no new query, and a
// server that never started ends too), then waits a little for handlers.
func stopResolverServers(servers []*dns.Server) {
	for _, s := range servers {
		if s.PacketConn != nil {
			_ = s.PacketConn.Close()
		}
		if s.Listener != nil {
			_ = s.Listener.Close()
		}
	}
	for _, s := range servers {
		ctx, cancel := context.WithTimeout(context.Background(), clusterAppResolverStop)
		_ = s.ShutdownContext(ctx)
		cancel()
	}
}

func (c *clusterAppResolver) close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	old := c.servers
	c.servers, c.listen, c.closed = nil, netip.AddrPort{}, true
	c.mu.Unlock()
	stopResolverServers(old)
}

func remoteAddr(a net.Addr) netip.Addr {
	switch a := a.(type) {
	case *net.UDPAddr:
		return a.AddrPort().Addr().Unmap()
	case *net.TCPAddr:
		return a.AddrPort().Addr().Unmap()
	}
	return netip.Addr{}
}

func (c *clusterAppResolver) serve(w dns.ResponseWriter, q *dns.Msg) {
	_, tcp := w.RemoteAddr().(*net.TCPAddr)
	reply := c.answer(context.Background(), remoteAddr(w.RemoteAddr()), q, tcp)
	if reply != nil {
		_ = w.WriteMsg(reply)
	}
}

// answer is the reply to q from source: REFUSED from outside the pools,
// SERVFAIL when no upstream answers, else the first upstream's answer
// after the domain cache saw it.
func (c *clusterAppResolver) answer(ctx context.Context, source netip.Addr, q *dns.Msg, tcp bool) *dns.Msg {
	c.mu.Lock()
	pools, upstreams := c.pools, c.upstreams
	c.mu.Unlock()
	fail := func(code int) *dns.Msg {
		m := new(dns.Msg)
		m.SetRcode(q, code)
		return m
	}
	if q == nil || q.Response || len(q.Question) != 1 {
		return nil
	}
	if !slices.ContainsFunc(pools, func(p netip.Prefix) bool { return p.Contains(source) }) {
		return fail(dns.RcodeRefused)
	}
	limit := dns.MinMsgSize
	if tcp {
		limit = dns.MaxMsgSize
	} else if opt := q.IsEdns0(); opt != nil && int(opt.UDPSize()) > limit {
		limit = int(opt.UDPSize())
	}
	var errs []error
	for _, up := range upstreams {
		qctx, cancel := context.WithTimeout(ctx, clusterAppResolverTimeout)
		r, err := c.exchange(qctx, up, q.Copy(), tcp, limit)
		cancel()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		r.Id = q.Id
		if c.observe != nil {
			c.observe(source, r)
		}
		if !tcp {
			r.Truncate(limit)
		}
		return r
	}
	if len(errs) != 0 {
		logsub.For(logsub.Engine).Debug("cluster app resolver: no upstream answered", "name", q.Question[0].Name, "err", errors.Join(errs...))
	}
	return fail(dns.RcodeServerFailure)
}

// address is where the resolver listens; invalid while it does not.
func (c *clusterAppResolver) address() netip.Addr {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listen.Addr()
}
