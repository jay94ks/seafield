// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/enginedns"
	"github.com/jay94ks/seafield/internal/engineops"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// Cluster app containers (sfc-web, on the system network) resolve outside
// names through the engine's embedded DNS. sfcd gives that DNS the
// cluster's upstream list (devel/design/upstream-dns-levels.md, the
// cluster level alone, denials applied, "server" expanded to this server's
// resolvers) over engine purpose 39 set-upstreams: after create and before
// every start, and again on a running container when the list changes or
// the engine connects again. sfcd never sends mode default; an empty list
// is mode none. Before the first set-upstreams the engine uses
// HostConfig.Dns or the host's resolv.conf, which is also what a container
// gets on an engine without the Seafield session (plain Docker in tests).
//
// When the web's own egress allow list names a domain, the list is instead
// sfcd's resolver on the sfc-system Bridge gateway (routeClusterAppDNS,
// cluster_app_resolver.go), which forwards to the same upstreams and lets
// the egress domain cache see each answer.
//
// A failed send never holds a start: an engine from before purpose 39 (the
// lab before #1058) would otherwise never run sfc-web. A refusal waits for
// the next list or engine session; any other failure is tried again on the
// next passes, at most clusterAppDNSTries times for one list.

// clusterAppDNS is the list sfcd last computed and what each running
// container was last given. It is this daemon's memory only.
type clusterAppDNS struct {
	mu      sync.Mutex
	known   bool
	servers []string
	// sent is the list (joined) each container ID last accepted.
	sent map[string]string
	// stale: the list changed or the engine connected again since every
	// running container last had it. Only then does a pass look at the
	// running containers (no Engine call on an idle pass).
	stale bool
	// failures counts failed sends since the list or the engine session
	// last changed; refused: the engine answered not-applied.
	failures int
	refused  bool
}

// clusterAppDNSTries is how many failed sends one list gets before sfcd
// waits for a new list or engine session.
const clusterAppDNSTries = 3

func (d *clusterAppDNS) want() ([]string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.servers, d.known
}

func (d *clusterAppDNS) update(servers []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.known || strings.Join(d.servers, ",") != strings.Join(servers, ",") {
		d.stale, d.failures, d.refused = true, 0, false
	}
	d.servers, d.known = servers, true
}

// take reports whether a refresh is due and clears it; failed sets it
// again after a send that failed, unless the engine refused or the list
// used its tries.
func (d *clusterAppDNS) take() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	due := d.stale
	d.stale = false
	return due
}

func (d *clusterAppDNS) failed(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failures++
	d.refused = d.refused || errors.Is(err, errEngineRefused)
	d.stale = !d.refused && d.failures < clusterAppDNSTries
}

func (d *clusterAppDNS) accepted(container string, servers []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sent == nil {
		d.sent = map[string]string{}
	}
	d.sent[container] = strings.Join(servers, ",")
}

func (d *clusterAppDNS) current(container string, servers []string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	got, ok := d.sent[container]
	return ok && got == strings.Join(servers, ",")
}

// forget drops what every container was given: a new engine session may be
// a new engine.
func (d *clusterAppDNS) forget() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent, d.stale, d.failures, d.refused = nil, true, 0, false
}

// clusterAppUpstreams is the cluster level's list on this server, whose
// own resolvers are host: at most enginedns.MaxServers, in order.
func (r *Runtime) clusterAppUpstreams(v cluster.View, host []netip.AddrPort) ([]string, error) {
	eff, err := r.controlPolicy.EffectiveDNSUpstreams(v.State, netpolicy.Scope{})
	if err != nil {
		return nil, err
	}
	list := eff.Resolve(host)
	if len(list) > enginedns.MaxServers {
		list = list[:enginedns.MaxServers]
	}
	out := make([]string, 0, len(list))
	for _, ap := range list {
		out = append(out, ap.String())
	}
	return out, nil
}

// errEngineRefused: the engine answered set-upstreams with not-applied (an
// engine without purpose 39 answers unknown-op).
var errEngineRefused = errors.New("engine refused set-upstreams")

// startClusterAppDNS runs before each start of a cluster app container
// (Owner.SetDNS). A failure is logged and the container starts anyway on
// the engine's own resolvers.
func (r *Runtime) startClusterAppDNS(ctx context.Context, app, container string) error {
	if err := r.setClusterAppDNS(ctx, app, container); err != nil && ctx.Err() == nil {
		r.clusterAppDNS.failed(err)
		logsub.For(logsub.Engine).Warn("engine: could not set a cluster app's DNS upstreams; it starts on the engine's own resolvers", "app", app, "err", err)
	}
	return ctx.Err()
}

// setClusterAppDNS gives container the list sfcd last computed. With no
// engine session (plain Docker) or no list yet it does nothing.
func (r *Runtime) setClusterAppDNS(ctx context.Context, app, container string) error {
	servers, known := r.clusterAppDNS.want()
	if !known || r.Mesh == nil {
		return nil
	}
	s, ok := r.Mesh.Engine()
	if !ok {
		return nil
	}
	if err := r.sendEngineUpstreams(ctx, s, container, servers); err != nil {
		return err
	}
	r.clusterAppDNS.accepted(container, servers)
	return nil
}

// sendEngineUpstreams sends one set-upstreams.
func (r *Runtime) sendEngineUpstreams(ctx context.Context, s *sfcp.EngineSession, container string, servers []string) error {
	ctx, cancel := context.WithTimeout(ctx, engineDebugTimeout)
	defer cancel()
	q := enginedns.SetUpstreams{Request: engineRequest("set-upstreams"), Container: container, Mode: enginedns.Servers, Servers: servers}
	if len(servers) == 0 {
		q.Mode, q.Servers = enginedns.None, []string{}
	}
	if _, err := q.Validate(); err != nil {
		return err
	}
	f, _, err := engineRequestFrame(sfcp.EngineDNS, q)
	if err != nil {
		return err
	}
	reply, err := s.Call(ctx, f, sfcp.CallOptions{CloseWrite: true})
	if err != nil {
		return err
	}
	if len(reply.Fields) != 1 {
		return errors.New("engine set-upstreams: bad answer")
	}
	var a enginedns.UpstreamsSet
	if err = json.Unmarshal(reply.Fields[0].Value, &a); err != nil {
		return err
	}
	if a.Schema == 1 && a.OpID == q.OpID && a.Result == engineops.NotApplied {
		return fmt.Errorf("%w: %s", errEngineRefused, a.Reason)
	}
	return checkEngineReply(a.Reply, q.OpID)
}

// reconcileClusterAppDNS computes the list from v and gives it to every
// running cluster app container that does not have it yet. A failure is
// logged and tried again on the next pass.
func (r *Runtime) reconcileClusterAppDNS(ctx context.Context, v cluster.View) error {
	if r.clusterApps == nil {
		return nil
	}
	servers, err := r.clusterAppUpstreams(v, hostResolvers())
	if err != nil {
		return err
	}
	servers = r.routeClusterAppDNS(v, servers)
	r.clusterAppDNS.update(servers)
	r.refreshClusterAppDNS(ctx)
	return nil
}

// refreshClusterAppDNS sends the list to each running container that has
// not accepted it, when the list or the engine changed. A container that
// starts later gets it before its start (Owner.SetDNS).
func (r *Runtime) refreshClusterAppDNS(ctx context.Context) {
	servers, known := r.clusterAppDNS.want()
	if !known || r.clusterApps == nil || !r.clusterAppDNS.take() {
		return
	}
	for _, app := range r.clusterApps.Apps() {
		id, ok := r.clusterApps.Running(ctx, app)
		if !ok || r.clusterAppDNS.current(id, servers) {
			continue
		}
		if err := r.setClusterAppDNS(ctx, app, id); err != nil {
			r.clusterAppDNS.failed(err)
			if ctx.Err() == nil {
				logsub.For(logsub.Engine).Warn("engine: could not set a cluster app's DNS upstreams", "app", app, "err", err)
			}
		}
	}
}

// clusterAppDNSOnEngine makes the next pass send every running container
// its list again: a new engine session may be a new engine.
func (r *Runtime) clusterAppDNSOnEngine() {
	r.clusterAppDNS.forget()
	r.wakeModules()
}

// routeClusterAppDNS is the list the engine gets: sfcd's own resolver on
// this server's sfc-system Bridge gateway when the web's egress allow list
// has a domain (so the domain cache sees what the web resolves), else the
// upstreams themselves. If the resolver cannot listen the web asks the
// upstreams; a domain then opens only what sfcd's own lookups found.
func (r *Runtime) routeClusterAppDNS(v cluster.View, servers []string) []string {
	if r.clusterAppResolver == nil {
		return servers
	}
	listen, pools := r.systemBridgeResolver(v)
	var ups []netip.AddrPort
	for _, s := range servers {
		if ap, err := enginedns.ParseServer(s); err == nil {
			ups = append(ups, ap)
		}
	}
	if !listen.IsValid() || len(ups) == 0 || !r.clusterAppHasDomains(v) {
		r.clusterAppResolver.set(netip.AddrPort{}, nil, nil)
		return servers
	}
	if !r.clusterAppResolver.set(listen, pools, ups) {
		return servers
	}
	return []string{listen.String()}
}

// clusterAppHasDomains: the web's own egress list names a domain.
func (r *Runtime) clusterAppHasDomains(v cluster.View) bool {
	eff, set, err := r.controlPolicy.ClusterAppEgress(v.State, clusterapp.Web)
	return err == nil && set && slices.ContainsFunc(eff.Entries, func(s netpolicy.Sourced) bool { return s.Entry.Kind == netpolicy.Domain })
}

// systemBridgeResolver is where the resolver listens (the first IPv4 pool
// gateway of this server's sfc-system Bridge, port 53) and the pools it
// answers; invalid while the Bridge is not there.
func (r *Runtime) systemBridgeResolver(v cluster.View) (netip.AddrPort, []netip.Prefix) {
	if r.installation == nil {
		return netip.AddrPort{}, nil
	}
	key := tenancy.SourceIdentity{Kind: "bridge", Network: tenancy.SystemNetwork, Node: r.installation.record.Root.Self.ID}.Key()
	o := v.State.Object(key)
	if !o.Present {
		return netip.AddrPort{}, nil
	}
	b, err := network.DecodeBridge(o.Value)
	if err != nil || b.Lifecycle.Drain {
		return netip.AddrPort{}, nil
	}
	var listen netip.AddrPort
	var pools []netip.Prefix
	for _, p := range b.Pools {
		if !p.Prefix.Addr().Is4() || !p.Gateway.IsValid() {
			continue
		}
		pools = append(pools, p.Prefix)
		if !listen.IsValid() {
			listen = netip.AddrPortFrom(p.Gateway, 53)
		}
	}
	return listen, pools
}
