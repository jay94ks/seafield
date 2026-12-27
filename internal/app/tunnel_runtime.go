// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/desired"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/nodearchive"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/moby/moby/client"
)

// One journal/FD owner, one isolated path/packet plane per logical network.
type tunnelRuntime struct {
	r         *Runtime
	manager   *network.TunnelManager
	mu        sync.Mutex
	instances map[[16]byte]*tunnelInstance
	routes    map[[32]byte]*tunnelInstance
	closed    bool
	// refusals is the last path refusal reason logged for each peer.
	refusals map[sfcp.Identity]pathRefusal
	// viewErr is the last TUN view error logged; planes keep their last
	// plan while the view cannot be built.
	viewErr string
}

func journalTunnelNetwork(record reconcile.Record) (string, bool, error) {
	resources := []reconcile.Resource{record.State.Desired.Resource, record.State.Applied}
	if record.State.Pending != nil {
		resources = append(resources, record.State.Pending.Target)
	}
	name := ""
	for _, r := range resources {
		if !r.Present {
			continue
		}
		spec, err := network.DecodeTunnel(r.Spec)
		if err != nil || name != "" && name != spec.Network {
			return "", false, network.ErrPolicy
		}
		name = spec.Network
	}
	if name == "" && len(record.Consumers) > 0 {
		return "", false, reconcile.ErrLease
	}
	return name, name != "", nil
}

func openTunnelRuntime(r *Runtime, path string) (*tunnelRuntime, error) {
	var m *network.TunnelManager
	var err error

	m, err = network.OpenTunnelManagerWithAdmission(path, r.owner, r.network)

	if err != nil {
		return nil, err
	}
	t := &tunnelRuntime{r: r, manager: m, instances: map[[16]byte]*tunnelInstance{}}
	if !r.historicalOwner {
		if notes, err := m.ForeignDevices(); err == nil && len(notes) != 0 {
			logsub.Infof(logsub.Network, "this server has sfc TUN devices that this node's journal did not make: %s. If they are left from an earlier cluster, remove them with ip link del", strings.Join(notes, ", "))
		}
	}
	// Retained native journals share the current transport. Their serving
	// planes are selected by this transport's single exact-owner dispatcher.
	if r.historicalOwner {
		return t, nil
	}
	if err = r.Mesh.OnPath(t.authorize, t.acceptPath); err != nil {
		_ = m.Close()
		return nil, err
	}
	if err = r.Mesh.OnPacket(func(s *sfcp.Session, f sfcp.Frame) error {
		r.life.RLock()
		defer r.life.RUnlock()
		if r.closed || r.ctx.Err() != nil || len(f.Fields) < 2 || len(f.Fields[1].Value) != 16 {
			return sfcp.ErrAdmission
		}
		var selected *tunnelInstance
		for _, owner := range r.physicalOwners() {
			candidate := t
			if owner != r {
				candidate = owner.tunnel
			}
			if candidate == nil {
				continue
			}
			for _, instance := range candidate.packetInstances() {
				plane := instance.serving.Load()
				if plane == nil || !plane.Accepts(s, f) {
					continue
				}
				if selected != nil {
					return sfcp.ErrAdmission
				}
				selected = instance
			}
		}
		if selected == nil {
			return errTunnelPending
		}
		return selected.receive(s, f)
	}); err != nil {
		_ = m.Close()
		return nil, err
	}
	return t, nil
}
func (t *tunnelRuntime) instance(name string) (*tunnelInstance, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errTunnelPending
	}
	id := network.NetworkID(t.r.policy.Cluster, name)
	for _, route := range t.routes {
		if network.NetworkID(t.r.policy.Cluster, route.network) == id {
			return nil, network.ErrPolicy
		}
	}
	i := t.instances[id]
	if i == nil {
		i = &tunnelInstance{r: t.r, manager: t.manager, network: name, paths: map[pathKey]tunnelPath{}}
		t.instances[id] = i
	} else if i.network != name {
		return nil, network.ErrPolicy
	}
	return i, nil
}
func (t *tunnelRuntime) scoped(v cluster.View, scope []byte) (string, tunnelView, error) {
	var empty tunnelView
	decoded, err := schema.Decode[tunnelScope](scope)
	if err != nil {
		return "", empty, err
	}
	views, err := t.r.tunnelViews(v.State)
	if err != nil {
		return "", empty, err
	}
	if decoded.Across != "" {
		// A path across an open virtual bridge names both networks: it is
		// this server's in the one it has a TUN in. A server in both opens
		// no such path (its two Bridges are local).
		selected := ""
		for name, view := range views {
			id := network.NetworkID(t.r.policy.Cluster, name)
			hexID := hex.EncodeToString(id[:])
			if hexID != decoded.Network && hexID != decoded.Across {
				continue
			}
			if _, _, member := tunnelFor(view.Topology.Tunnels, t.r.owner); !member {
				continue
			}
			if selected != "" {
				return "", empty, errTunnelPending
			}
			selected = name
		}
		if selected == "" {
			return "", empty, errTunnelPending
		}
		return selected, views[selected], nil
	}
	for name, view := range views {
		id := network.NetworkID(t.r.policy.Cluster, name)
		if decoded.Network == hex.EncodeToString(id[:]) {
			return name, view, nil
		}
	}
	return "", empty, errTunnelPending
}

// A shared transport routes by the exact original scope/packet owner. A
// network ID alone is insufficient after several installed-key generations.
func (t *tunnelRuntime) packetInstances() []*tunnelInstance {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	out := make([]*tunnelInstance, 0, len(t.instances)+len(t.routes))
	for _, i := range t.instances {
		out = append(out, i)
	}
	for _, i := range t.routes {
		out = append(out, i)
	}
	return out
}
func (t *tunnelRuntime) pathOwner(v cluster.View, s *sfcp.Session, scope []byte, mtu int) (*tunnelRuntime, error) {
	var selected *tunnelRuntime
	var refused error = pathRefused("no local owner has a TUN runtime")
	for _, owner := range t.r.physicalOwners() {
		candidate := t
		if owner != t.r {
			candidate = owner.tunnel
		}
		if candidate == nil {
			continue
		}
		if err := candidate.authorizeLocal(v, s, scope, mtu); err != nil {
			refused = err
			continue
		}
		if selected != nil {
			return nil, sfcp.ErrAdmission
		}
		selected = candidate
	}
	if selected == nil {
		t.logRefusal(s.Peer().Key, refused)
		return nil, refused
	}
	t.mu.Lock()
	delete(t.refusals, s.Peer().Key)
	t.mu.Unlock()
	return selected, nil
}

// pathRefusal is why this server refused a peer's TUN path control. It is
// still sfcp.ErrAdmission to the peer; the reason is a fixed local string
// for this server's log.
type pathRefusal string

func pathRefused(reason string) error      { return pathRefusal(reason) }
func (p pathRefusal) Error() string        { return "managed TUN path refused: " + string(p) }
func (p pathRefusal) Is(target error) bool { return target == sfcp.ErrAdmission }

// logRefusal logs a refusal reason once per peer until it changes.
func (t *tunnelRuntime) logRefusal(peer sfcp.Identity, err error) {
	var reason pathRefusal
	if !errors.As(err, &reason) {
		return
	}
	t.mu.Lock()
	if t.refusals == nil {
		t.refusals = map[sfcp.Identity]pathRefusal{}
	}
	same := t.refusals[peer] == reason
	t.refusals[peer] = reason
	t.mu.Unlock()
	if !same {
		logsub.Warnf(logsub.Network, "managed TUN path from peer=%s refused: %s", hex.EncodeToString(peer[:]), reason)
	}
}
func (t *tunnelRuntime) authorize(ctx context.Context, s *sfcp.Session, scope []byte, mtu int) error {
	v, err := t.r.Engine().Read(ctx, false)
	if err != nil {
		return err
	}
	_, err = t.pathOwner(v, s, scope, mtu)
	return err
}

// scopedRemote is the member whose current work key is peer and that has a
// path to this server with exactly scope and mtu, computed again from the
// committed view (never the peer's word): across open virtual bridges, one
// for each bridged network it is a member of. across is that path's network
// ("" in one network).
func (t *tunnelRuntime) scopedRemote(v cluster.View, view tunnelView, scope []byte, mtu int, peer [32]byte) (string, pathKey, error) {
	var selected string
	var key pathKey
	for remote, owner := range view.Owners {
		wire, err := t.r.tunnelWireKey(v.State, owner)
		if err != nil || wire != peer || remote == t.r.owner {
			continue
		}
		scopes, err := pathScopes(t.r.policy.Cluster, v, view, t.r.owner, remote)
		if err != nil {
			continue
		}
		for _, p := range scopes {
			if p.mtu != mtu || !bytes.Equal(p.scope, scope) {
				continue
			}
			if selected != "" {
				return "", pathKey{}, sfcp.ErrAdmission
			}
			selected, key = remote, pathKey{owner: owner, across: p.across}
		}
	}
	if selected == "" {
		return "", key, sfcp.ErrAdmission
	}
	return selected, key, nil
}
func (t *tunnelRuntime) authorizeLocal(v cluster.View, s *sfcp.Session, scope []byte, mtu int) error {
	r := t.r
	peer := [32]byte(s.Peer().Key)
	wire, err := r.localTunnelWireKey(v)
	if err != nil {
		return pathRefused("this server's key is not its current work key")
	}
	if r.ctx.Err() != nil {
		return sfcp.ErrAdmission
	}
	if bytes.Compare(peer[:], wire[:]) >= 0 {
		return pathRefused("the peer key does not sort before this server's key (the other side starts the path)")
	}
	if work, found, err := t.routePathWork(v, scope); found || err != nil {
		if err != nil {
			return err
		}
		peerWire, keyErr := r.tunnelWireKey(v.State, work.Peer.Local.Owner)
		want, required, err := routePathScope(work)
		if err != nil || keyErr != nil || peerWire != peer || required != mtu || !bytes.Equal(want, scope) {
			return pathRefused("route path scope, MTU or peer key differs")
		}
		_, err = currentRoute(s, work.Tunnel, mtu)
		return err
	}
	_, view, err := t.scoped(v, scope)
	if err != nil {
		return pathRefused("no managed TUN network on this server matches the path scope")
	}
	if _, _, err = t.scopedRemote(v, view, scope, mtu, peer); err != nil {
		return pathRefused("no member of the network has the peer's current work key with the same scope and MTU")
	}
	_, spec, _ := tunnelFor(view.Topology.Tunnels, r.owner)
	_, err = currentRoute(s, spec, mtu)
	return err
}
func (t *tunnelRuntime) acceptPath(s *sfcp.Session, pair sfcp.PathPair) (err error) {
	if logsub.DebugOn(logsub.Network) {
		defer func() {
			logsub.Debugf(logsub.Network, "TUN path offer: peer=%s mtu=%d result=%s", s.Peer().ID, pair.MTU(), debugResult(err))
		}()
	}
	local, _ := pair.Samples()
	ctx, cancel := context.WithTimeout(t.r.ctx, 5*time.Second)
	defer cancel()
	v, err := t.r.Engine().Read(ctx, false)
	if err != nil {
		return err
	}
	selected, err := t.pathOwner(v, s, local.Scope, pair.MTU())
	if err != nil {
		return err
	}
	return selected.acceptPathLocal(v, s, pair)
}
func (t *tunnelRuntime) acceptPathLocal(v cluster.View, s *sfcp.Session, p sfcp.PathPair) error {
	local, other := p.Samples()
	var i *tunnelInstance
	var original pathKey
	var spec network.TunnelSpec
	if work, found, err := t.routePathWork(v, local.Scope); found || err != nil {
		if err != nil {
			return err
		}
		original, spec = pathKey{owner: work.Peer.Local.Owner}, work.Tunnel
		i, err = t.routeInstance(work.Reference.ID, spec.Network)
		if err != nil {
			return err
		}
	} else {
		name, view, err := t.scoped(v, local.Scope)
		if err != nil {
			return err
		}
		_, original, err = t.scopedRemote(v, view, local.Scope, p.MTU(), [32]byte(s.Peer().Key))
		if err != nil {
			return err
		}
		_, spec, _ = tunnelFor(view.Topology.Tunnels, t.r.owner)
		i, err = t.instance(name)
		if err != nil {
			return err
		}
	}
	route, err := currentRoute(s, spec, p.MTU())
	if err != nil {
		return err
	}
	if err = admitPair(p, local, other); err != nil {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || t.r.ctx.Err() != nil {
		return sfcp.ErrAdmission
	}
	prior, exists := i.paths[original]
	oldLocal, oldRemote := prior.Path.Samples()
	path := tunnelPath{PacketPeer: network.PacketPeer{WireKey: [32]byte(s.Peer().Key), Session: s, Path: p}, route: route, scope: string(local.Scope)}
	if i.plane != nil && (!exists || prior.Session != s || prior.route != route || prior.scope != string(local.Scope) || oldLocal.Budget != local.Budget || oldRemote.Budget != other.Budget || prior.Path.MTU() != p.MTU()) {
		// One peer's path opening or changing (a server that restarted)
		// swaps only that peer in the serving plane: the paths to every
		// other server keep carrying packets (Jay 2026-12-03). Only a plane
		// that cannot retarget is stopped, as before.
		paths := maps.Clone(i.paths)
		paths[original] = path
		peer, _ := peerPaths(t.r.policy.Cluster, paths, original.owner)
		if !i.retargetPeer(spec, original.owner, peer) {
			if err = i.stopPlane(); err != nil {
				return err
			}
		}
	}
	i.paths[original] = path
	// The next pass binds the opened path at once, not at the next safety
	// pass: the peer that waited for this path wakes now.
	t.r.waits.Notify(wait.Contact, s.Peer().ID)
	// Only a serving plane carries the check's packets; with none, the
	// pass that starts the plane checks (tunnelInstance.Reconcile).
	if i.plane != nil && (!exists || prior.Session != s) {
		go t.r.pathOpened(s.Peer().ID)
	}
	return nil
}

// peerReturned checks at once the backends this server's ingress holds down
// on node, when a connection with node starts: its sfcd may have restarted
// while its containers and the paths to them did not change.
func (r *Runtime) peerReturned(node string) {
	if r.ingress == nil || node == "" {
		return
	}
	if n := r.ingress.Returned(node); n > 0 {
		logsub.Infof(logsub.Network, "node %s connected again: checking %d down ingress backend(s) there now", node, n)
	}
}

// pathOpened checks at once the backends this server's ingress holds down
// on node: the TUN path to node just opened (it restarted), so they need
// not wait out their recheck (Jay 2026-12-03). One still down follows the
// usual rule.
func (r *Runtime) pathOpened(node string) {
	if r.ingress == nil || node == "" {
		return
	}
	if n := r.ingress.CheckDownOn(node); n > 0 {
		logsub.Infof(logsub.Network, "TUN path to %s opened: checking %d down ingress backend(s) there now", node, n)
	}
}

// retargetPeer puts peer as owner's path into the serving plane's plan,
// keeping every other peer. False when the plane cannot retarget.
func (i *tunnelInstance) retargetPeer(spec network.TunnelSpec, owner [32]byte, peer network.PacketPeer) bool {
	if !i.plane.Retargetable() {
		return false
	}
	plan := i.plan
	plan.Peers = maps.Clone(i.plan.Peers)
	if plan.Peers == nil {
		plan.Peers = map[[32]byte]network.PacketPeer{}
	}
	plan.Peers[owner] = peer
	if i.plane.Retarget(spec, plan) != nil {
		return false
	}
	i.plan = plan
	// The plan changed under the reconcile's source: its next pass
	// retargets again from what it computes.
	i.source = [32]byte{}
	return true
}
func (t *tunnelRuntime) reconcile(v cluster.View, views map[string]tunnelView) error {
	for _, key := range t.manager.Keys() {
		record, err := t.manager.View(key)
		if err != nil {
			return err
		}
		name, held, err := journalTunnelNetwork(record)
		if err != nil {
			return err
		}
		if held {
			view, ok := views[name]
			if !ok {
				return fmt.Errorf("unbound native TUN journal %s", key)
			}
			if _, ok = view.Topology.Tunnels[key]; !ok {
				return fmt.Errorf("unbound native TUN source %s", key)
			}
		}
	}
	var failed error
	for _, name := range desired.Sorted(views) {
		view := views[name]
		_, _, local := tunnelFor(view.Topology.Tunnels, t.r.owner)
		if !local {
			continue
		}
		i, err := t.instance(name)
		if err != nil {
			return err
		}
		if err = i.Reconcile(v, view); err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", name, err))
		}
	}
	return failed
}
func (t *tunnelRuntime) ReconcileManaged(v cluster.View) (err error) {
	views, err := t.r.tunnelViews(v.State)
	t.noteViewError(err)
	if err != nil {
		return err
	}
	if logsub.DebugOn(logsub.Network) {
		started := time.Now()
		defer func() {
			logsub.Debugf(logsub.Network, "TUN reconcile: networks=%d journals=%d took=%s result=%s",
				len(views), len(t.manager.Keys()), time.Since(started).Round(time.Microsecond), debugResult(err))
		}()
	}
	return t.reconcile(v, views)
}

// ReconcileSystem reconciles only sfc-system's TUN: what the managed pass
// still does when an earlier step (the tenants' isolation) failed, so the
// cluster's own network does not wait on the tenants.
func (t *tunnelRuntime) ReconcileSystem(v cluster.View) error {
	views, err := t.r.tunnelViews(v.State)
	if err != nil {
		return fmt.Errorf("sfc-system TUN: %w", err)
	}
	return reconcileSystemView(views, t.r.owner, func(name string, view tunnelView) error {
		i, err := t.instance(name)
		if err != nil {
			return err
		}
		return i.Reconcile(v, view)
	})
}

// reconcileSystemView runs reconcile on sfc-system's view alone, when this
// server has a TUN there; no tenant network's.
func reconcileSystemView(views map[string]tunnelView, owner string, reconcile func(name string, view tunnelView) error) error {
	name := tenancy.PacketNamespace("", tenancy.SystemNetwork)
	view, ok := views[name]
	if !ok {
		return nil
	}
	if _, _, local := tunnelFor(view.Topology.Tunnels, owner); !local {
		return nil
	}
	if err := reconcile(name, view); err != nil {
		return fmt.Errorf("sfc-system TUN: %w", err)
	}
	return nil
}

func (t *tunnelRuntime) Close() error {
	t.mu.Lock()
	t.closed = true
	instances := make([]*tunnelInstance, 0, len(t.instances))
	for _, i := range t.instances {
		instances = append(instances, i)
	}
	for _, i := range t.routes {
		instances = append(instances, i)
	}
	t.mu.Unlock()
	var failed error
	for _, i := range instances {
		i.mu.Lock()
		i.closed = true
		failed = errors.Join(failed, i.stopPlane())
		i.mu.Unlock()
	}
	return errors.Join(failed, t.manager.Close())
}
func (t *tunnelRuntime) Observe(key string) (TunnelObservation, error) {
	t.mu.Lock()
	instances := make([]*tunnelInstance, 0, len(t.instances))
	for _, i := range t.instances {
		instances = append(instances, i)
	}
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return TunnelObservation{}, errTunnelPending
	}
	for _, i := range instances {
		i.mu.Lock()
		matches := i.key == key
		i.mu.Unlock()
		if matches {
			return i.Observe(key)
		}
	}
	return TunnelObservation{Connections: map[string][32]byte{}}, fmt.Errorf("%w: no TUN on this server holds %s", errTunnelPending, key)
}
func (t *tunnelRuntime) Ready(key string) error { _, err := t.Observe(key); return err }

// ReadyTo is tunnelInstance.ReadyTo for the instance that holds key.
func (t *tunnelRuntime) ReadyTo(key, node string) error {
	return t.withInstance(key, func(i *tunnelInstance) error { return i.ReadyTo(key, node) })
}

// Serving is tunnelInstance.Serving for the instance that holds key.
func (t *tunnelRuntime) Serving(key string) error {
	return t.withInstance(key, func(i *tunnelInstance) error { return i.Serving(key) })
}

func (t *tunnelRuntime) withInstance(key string, f func(*tunnelInstance) error) error {
	t.mu.Lock()
	instances := make([]*tunnelInstance, 0, len(t.instances))
	for _, i := range t.instances {
		instances = append(instances, i)
	}
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return errTunnelPending
	}
	for _, i := range instances {
		i.mu.Lock()
		matches := i.key == key
		i.mu.Unlock()
		if matches {
			return f(i)
		}
	}
	return fmt.Errorf("%w: no TUN on this server holds %s", errTunnelPending, key)
}

// Drain first revokes new borrows, then joins packet IO and returns its exact
// durable pin. Dependency consumers remain until their own positive closure.
func (t *tunnelRuntime) Drain(ctx context.Context, key string, revision, generation uint64, spec network.TunnelSpec) (bool, error) {
	i, err := t.instance(spec.Network)
	if err != nil {
		return false, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.key == key {
		// A confirmed drain must revoke packet serving before any journal I/O.
		// If that I/O fails, retain the original lease/key for reconciliation.
		if err = i.stopPlane(); err != nil {
			return false, err
		}
	}
	row, err := t.manager.View(key)
	if err != nil {
		return false, err
	}
	if err = t.manager.Desired(key, revision, generation, nil, row.Capacity); err != nil {
		return false, err
	}
	if i.key == key {
		i.key = ""
		i.lease = network.TunnelLease{}
	}
	for consumer, pin := range row.Consumers {
		if consumer != "packet-plane" {
			continue
		}
		if pin.Generation != generation {
			return false, reconcile.ErrLease
		}
		if err = t.manager.Return(network.TunnelLease{Key: key, Consumer: consumer, Pin: pin}); err != nil {
			return false, err
		}
	}
	if err = t.manager.Step(ctx, key); err != nil {
		return false, err
	}
	return t.manager.Gone(ctx, key, revision, generation, spec)
}

// Waits reports the managed TUN networks whose path is not open, for the
// node's host observation. Only errTunnelPending reasons are reported; their
// text is produced here (MTU and path state), never by a peer.
func (t *tunnelRuntime) Waits() []observability.TunnelWait {
	t.mu.Lock()
	instances := make([]*tunnelInstance, 0, len(t.instances))
	for _, i := range t.instances {
		instances = append(instances, i)
	}
	t.mu.Unlock()
	var out []observability.TunnelWait
	for _, i := range instances {
		i.mu.Lock()
		name, err := i.network, i.lastError
		i.mu.Unlock()
		tenant, netName, ok := managedTunnelName(name)
		if !ok || err == nil || !errors.Is(err, errTunnelPending) || len(out) == 32 {
			continue
		}
		reason := "waiting for the path to the other servers"
		if text := err.Error(); strings.Contains(text, "underlay MTU=") {
			reason = text[strings.Index(text, "underlay MTU="):]
		}
		if len(reason) > 256 || strings.ContainsAny(reason, "\x00\r\n") {
			reason = "waiting for the path to the other servers"
		}
		out = append(out, observability.TunnelWait{Tenant: tenant, Network: netName, Reason: reason})
	}
	slices.SortFunc(out, func(a, b observability.TunnelWait) int {
		return strings.Compare(a.Tenant+"/"+a.Network, b.Tenant+"/"+b.Network)
	})
	return out
}

// managedTunnelName splits "tenant/T/network/N".
func managedTunnelName(name string) (string, string, bool) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "tenant" || parts[2] != "network" || !lifecycle.ValidID(parts[1]) || !lifecycle.ValidID(parts[3]) {
		return "", "", false
	}
	return parts[1], parts[3], true
}

// warnForeignBridges logs once at start the sfc bridges on this server that
// no journal of this node made (network.Manager.ForeignBridges), as the TUN
// check does for TUNs. After a re-init the earlier cluster's bridges stay
// in the kernel, and one with the same subnet takes this cluster's routes.
func (r *Runtime) warnForeignBridges() {
	if r.historicalOwner || r.network == nil {
		return
	}
	notes, err := r.network.ForeignBridges()
	if err != nil || len(notes) == 0 {
		return
	}
	logsub.Infof(logsub.Network, "this server has sfc bridges that this node's journal did not make: %s. If they are left from an earlier cluster, remove them with ip link del (a bridge with the same subnet as one of this cluster takes its traffic)", strings.Join(notes, ", "))
}

// ownDeviceNames names the TUN and bridge devices of every owner's journals,
// read when it is called.
func ownDeviceNames(owners []*Runtime) func() map[string]bool {
	return func() map[string]bool {
		own := map[string]bool{}
		for _, o := range owners {
			for _, name := range o.tunnel.manager.OwnDevices() {
				own[name] = true
			}
			for _, name := range o.network.OwnBridges() {
				own[name] = true
			}
		}
		return own
	}
}

// removeOldTunnels runs while the cutover is switched and not closed: it
// removes the idle sfc TUN devices no journal of this sfcd names, which are
// the old cluster's. Their addresses and routes would stop this cluster's
// TUNs from being made. It runs ahead of the managed TUNs in each pass until
// none is left; a TUN the old sfcd still holds is kept and looked at again.
// What each removed device held is recorded in the state folder first.
func (r *Runtime) removeOldTunnels() {
	if r.oldTunnelsRemoved {
		return
	}
	owners := r.physicalOwners()
	for _, o := range owners {
		if o.tunnel == nil || o.tunnel.manager == nil || o.network == nil {
			logsub.Changed(logsub.Network, "cutover/old-tunnels", "no TUN of the old cluster is removed: a network journal of this sfcd is not open")
			return
		}
	}
	removed, kept, err := network.RemoveIdleForeignDevices(ownDeviceNames(owners), true, func(d network.RemovedDevice) error {
		return nodearchive.RecordCutoverTunnel(r.stateDir, nodearchive.CutoverTunnel(d))
	})
	if len(removed) != 0 {
		logsub.Infof(logsub.Network, "removed the old cluster's TUNs %s", strings.Join(removed, ", "))
	}
	switch {
	case err != nil:
		logsub.Changed(logsub.Network, "cutover/old-tunnels", "the old cluster's TUNs cannot be removed: %v", err)
	case len(kept) != 0:
		logsub.Changed(logsub.Network, "cutover/old-tunnels", "the old sfcd still holds %s: stop it", strings.Join(kept, ", "))
	default:
		r.oldTunnelsRemoved = true
		logsub.Infof(logsub.Network, "no TUN of the old cluster is left")
		logsub.ClearChanged(logsub.Network, "cutover/old-tunnels")
	}
}

// sweepForeignDevices removes once, in the current owner's first owner pass,
// the idle sfc TUN and bridge devices that no journal of this sfcd names
// (network.RemoveIdleForeignDevices). By then every earlier key this sfcd
// retains is open, so their devices are named and kept: a key rotation keeps
// its old TUNs and bridges, a removed node's earlier identity does not. A
// device still in use is only logged, with the command that removes it.
func (r *Runtime) sweepForeignDevices() {
	if r.historicalOwner || r.foreignDevicesSwept {
		return
	}
	if cutoverOpen(r.stateDir) {
		r.removeOldTunnels()
		logsub.Changed(logsub.Network, "sweep/cutover", "the sweep of idle sfc devices and engine networks waits: this node's cutover is not closed (sfcd cutover close removes the marker after the old cluster's networks, volumes and apps are adopted)")
		return
	}
	logsub.ClearChanged(logsub.Network, "sweep/cutover")
	owners := r.physicalOwners()
	for _, o := range owners {
		if o.tunnel == nil || o.tunnel.manager == nil || o.network == nil {
			return // Without every journal a device cannot be judged foreign.
		}
	}
	r.sweepStaleEngineNetworks()
	removed, kept, err := network.RemoveIdleForeignDevices(ownDeviceNames(owners), false, nil)
	if len(removed) != 0 {
		logsub.Warnf(logsub.Network, "removed idle sfc devices that no journal of this server names (left by an earlier identity of this server or an earlier cluster): %s", strings.Join(removed, ", "))
	}
	if len(kept) != 0 {
		logsub.Warnf(logsub.Network, "sfc devices that no journal of this server names are still in use, so they stay: %s. If they are left from an earlier identity of this server or an earlier cluster, remove them with ip link del", strings.Join(kept, ", "))
	}
	if err != nil {
		logsub.Warnf(logsub.Network, "sfc device sweep: %v", err)
		return
	}
	r.foreignDevicesSwept = true
}

// debugResult is a debug line's result word: ok, refused (admission) or
// failed. Never the error text, which can carry peer-supplied or secret
// values (diagnostics design S5).
func debugResult(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, sfcp.ErrAdmission):
		return "refused"
	default:
		return "failed"
	}
}

// NetworkDevices names the sfc TUN and bridge devices this node's network
// journals made. A test fixture reads it before Close to remove what a node
// in the test's own namespace left in the kernel; sfcd itself keeps them.
func (r *Runtime) NetworkDevices() []string {
	var out []string
	if r.tunnel != nil && r.tunnel.manager != nil {
		out = append(out, r.tunnel.manager.OwnDevices()...)
	}
	if r.network != nil {
		out = append(out, r.network.OwnBridges()...)
	}
	return out
}

// sweepStaleEngineNetworks removes the empty sfc bridge networks of the
// Engine that none of this server's keys made: they are left by an earlier
// identity of this server (the node was removed and added again) or an
// earlier cluster, and their pool blocks the same pool of a new Bridge
// ("Pool overlaps with other one on this address space"). It also removes
// an empty one of this server's own owner that no record of its journals
// names: on an Engine restart its pool can take the place of the current
// Bridge's same pool, which is then left with none and takes no container
// (lab jay4 2026-12-07: "cannot find address pool for 198.19.51.0/28"). A network with
// containers stays and is named in the log. Removing the network removes its
// device through the Engine's driver.
func (r *Runtime) sweepStaleEngineNetworks() {
	if r.docker == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	listed, err := r.docker.NetworkList(ctx, client.NetworkListOptions{Filters: client.Filters{}.Add("label", "org.sfc.kind=bridge")})
	if err != nil {
		logsub.Warnf(logsub.Network, "engine network sweep: %v", err)
		return
	}
	// The networks this server's own journals and taken-over records name.
	// Without all of them no network is judged: a taken-over one carries
	// another owner and only those records say that it is in use.
	own := map[string]bool{}
	for _, o := range r.physicalOwners() {
		if o.network == nil {
			logsub.Warnf(logsub.Network, "engine network sweep: no network is judged: an identity of this server has no network journal open")
			return
		}
		names, err := o.network.OwnEngineNetworks()
		if err != nil {
			logsub.Warnf(logsub.Network, "engine network sweep: no network is judged: %v", err)
			return
		}
		maps.Copy(own, names)
	}
	var removed, kept []string
	for _, n := range listed.Items {
		owner := n.Labels["org.sfc.owner"]
		if owner == "" || own[n.Name] {
			continue
		}
		got, err := r.docker.NetworkInspect(ctx, n.ID)
		if err != nil {
			continue
		}
		subnets := []string{}
		for _, c := range got.Network.IPAM.Config {
			subnets = append(subnets, c.Subnet.String())
		}
		name := fmt.Sprintf("%s [%s]", n.Name, strings.Join(subnets, " "))
		if r.localEngineOwner(owner) {
			name += fmt.Sprintf(" (%s generation %s, no record of it)", n.Labels["org.sfc.key"], n.Labels["org.sfc.generation"])
		}
		if len(got.Network.Containers) != 0 {
			kept = append(kept, name)
			continue
		}
		if err := r.docker.NetworkRemove(ctx, n.ID); err != nil {
			logsub.Warnf(logsub.Network, "engine network sweep: remove %s: %v", name, err)
			continue
		}
		removed = append(removed, name)
	}
	if len(removed) != 0 {
		logsub.Warnf(logsub.Network, "removed empty engine networks that no record of this server names (left by an earlier identity of this server, an earlier cluster or a lost record): %s", strings.Join(removed, ", "))
	}
	if len(kept) != 0 {
		logsub.Warnf(logsub.Network, "engine networks that no key of this server made still have containers, so they stay: %s", strings.Join(kept, ", "))
	}
}

// noteViewError logs a TUN view error once each time it changes, and when
// the view builds again: every plane keeps its last plan meanwhile.
func (t *tunnelRuntime) noteViewError(err error) {
	text := ""
	if err != nil {
		text = err.Error()
	}
	t.mu.Lock()
	changed := t.viewErr != text
	t.viewErr = text
	t.mu.Unlock()
	switch {
	case !changed:
	case err != nil:
		logsub.Infof(logsub.Network, "TUN view cannot be built; every packet plane keeps its last plan: %v", err)
	default:
		logsub.Infof(logsub.Network, "TUN view builds again")
	}
}
