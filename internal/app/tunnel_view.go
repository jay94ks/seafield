// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/desired"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
)

type tunnelBudget struct {
	Consumers int
	Packets   network.PacketLimits
}

// tunnelView is an owned routing projection of one committed logical network.
// Native Bridge identity is not rewritten to its packet namespace.
type tunnelView struct {
	Topology network.TunnelTopology
	Owners   map[string][32]byte
	Budgets  map[string]tunnelBudget
	Packets  network.PacketPolicy
	Rows     map[string]state.Object
	// Across are the members of the networks an open virtual bridge links
	// this one to (virtual-bridge.md 6), sorted by network then owner.
	Across []acrossPeer
	// AcrossRefused is why this network's packet policy could not take the
	// networks its open virtual bridges link it to ("" when it did): the
	// bridges then carry nothing on this server.
	AcrossRefused string
}

// acrossPeer is one member of a bridged network: its TUN source and the
// prefixes this network routes to it through its own TUN.
type acrossPeer struct {
	Network, Owner, Key string
	Spec                network.TunnelSpec
	Prefixes            []netip.Prefix
	// Side is the bridge seen from this view's network.
	Side bridgeSide
}

func newTunnelView() tunnelView {
	return tunnelView{Topology: network.TunnelTopology{Tunnels: map[string]network.TunnelSpec{}}, Owners: map[string][32]byte{}, Budgets: map[string]tunnelBudget{}, Rows: map[string]state.Object{}}
}

// tunnelViewMemo is the managed tunnel views of one exact committed state. The
// key is the shared projection (itself keyed by the exact object tree, index,
// module epoch and Policy) plus the tree and index, so a hit is the same pure
// computation. managedTunnelViews walks every object of the state; every
// inbound TUN path check and each managed pass asked for it again (heap
// 2026-12-12: ~20% of vps-1's sfcd allocations). The result is borrowed:
// callers only read it. Failures are never kept.
type tunnelViewMemo struct {
	projection   *control.ResourceProjection
	tree         state.ObjectsID
	index, epoch uint64
	views        map[string]tunnelView
}

var tunnelViewReads atomic.Pointer[tunnelViewMemo]

func (r *Runtime) tunnelViews(s state.State) (map[string]tunnelView, error) {
	// Borrowed: managedTunnelViews only reads the projection. The managed
	// pass asks for these views several times per state; a fresh projection
	// each time was ~3% of vps1's sfcd during an app deploy (2026-12-08).
	projection, err := r.controlPolicy.ReadProjection(s)
	if err != nil {
		return nil, err
	}
	tree, index, epoch := s.ObjectsID(), s.Index(), s.ModuleEpoch()
	if m := tunnelViewReads.Load(); m != nil && m.projection == projection && m.tree == tree && m.index == index && m.epoch == epoch {
		return m.views, nil
	}
	views, err := managedTunnelViews(r.controlPolicy.Cluster, s, *projection)
	if err != nil {
		return nil, err
	}
	tunnelViewReads.Store(&tunnelViewMemo{projection, tree, index, epoch, views})
	return views, nil
}

func managedTunnelViews(cluster [32]byte, s state.State, p control.ResourceProjection) (map[string]tunnelView, error) {
	views := map[string]tunnelView{}
	objects := s.SharedObjects()
	endpoints := map[string][]network.Endpoint{}
	hosts := p.Resources.Networks.ClusterAppHosts()
	addAt := func(name, key, owner string, pub [32]byte, generation uint64, a netip.Addr) {
		endpoints[name] = append(endpoints[name], network.Endpoint{Owner: pub, Network: network.NetworkID(cluster, name), ID: network.EndpointID(cluster, name, owner, key, generation, a), Address: a})
	}
	add := func(name, key, owner string, pub [32]byte, a netip.Addr) {
		addAt(name, key, owner, pub, s.Object(key).Generation, a)
	}
	for key, source := range p.ManagedSources {
		if source.Closed != nil || source.Tunnel == nil {
			continue
		}
		t := *source.Tunnel
		view, exists := views[t.Network]
		if !exists {
			view = newTunnelView()
		}
		for _, prior := range view.Topology.Tunnels {
			if prior.Owner == t.Owner && !prior.Lifecycle.Released() && !t.Lifecycle.Released() {
				return nil, network.ErrPolicy
			}
		}
		view.Topology.Tunnels[key] = t
		view.Rows[key] = s.Object(key)
		view.Owners[t.Owner] = source.Network.Owner
		global, gok := p.Resources.Quotas.Limit("", source.Network.Node)
		scoped, sok := p.Resources.Quotas.Limit(source.Network.Tenant, source.Network.Node)
		if gok && sok && p.Resources.Quotas.SameOwner(source.Network.Node, global.Owner, source.Network.Owner) && p.Resources.Quotas.SameOwner(source.Network.Node, scoped.Owner, source.Network.Owner) {
			view.Budgets[t.Owner] = tunnelBudget{Consumers: min(global.MaxConsumers, scoped.MaxConsumers), Packets: tenancy.PacketQueueLimits(global, scoped, source.Network.PacketQueue)}
		}
		if !t.Lifecycle.Released() {
			for _, address := range t.Addresses {
				add(t.Network, key, t.Owner, source.Network.Owner, address.Addr())
			}
		}
		for bridgeKey, bridge := range p.ManagedSources {
			if bridge.Closed != nil || bridge.Bridge == nil || bridge.Network.Tenant != source.Network.Tenant || bridge.Network.Logical != source.Network.Logical {
				continue
			}
			if _, present := view.Rows[bridgeKey]; present {
				continue
			}
			view.Rows[bridgeKey] = s.Object(bridgeKey)
			view.Owners[bridge.Bridge.Owner] = bridge.Network.Owner
			if !bridge.Bridge.Lifecycle.Released() {
				for _, pool := range bridge.Bridge.Pools {
					view.Topology.Pools = append(view.Topology.Pools, network.RoutePool{Network: t.Network, Owner: bridge.Bridge.Owner, Prefix: pool.Prefix})
					add(t.Network, bridgeKey, bridge.Bridge.Owner, bridge.Network.Owner, pool.Gateway)
				}
				if bridge.Network.System {
					// the cluster apps this member runs: their cluster-wide
					// addresses are its, like its pool (tenancy ClusterAppHosts)
					for _, a := range hosts[bridge.Network.Node] {
						view.Topology.Pools = append(view.Topology.Pools, network.RoutePool{Network: t.Network, Owner: bridge.Bridge.Owner, Prefix: netip.PrefixFrom(a, 32)})
						add(t.Network, bridgeKey, bridge.Bridge.Owner, bridge.Network.Owner, a)
					}
				}
			}
		}
		views[t.Network] = view
	}
	for key, g := range p.Goals {
		if g.Tunnel == nil {
			continue
		}
		t := *g.Tunnel
		view, ok := views[t.Network]
		if !ok {
			view = newTunnelView()
		}
		for _, prior := range view.Topology.Tunnels {
			if prior.Owner == t.Owner && !prior.Lifecycle.Released() && !t.Lifecycle.Released() {
				return nil, network.ErrPolicy
			}
		}
		view.Topology.Tunnels[key] = t
		view.Rows[key] = s.Object(key)
		view.Owners[t.Owner] = g.Goal.Owner
		global, gok := p.Resources.Quotas.Limit("", g.Goal.Node)
		scoped, sok := p.Resources.Quotas.Limit(g.Goal.Tenant, g.Goal.Node)
		if gok && sok && p.Resources.Quotas.SameOwner(g.Goal.Node, global.Owner, g.Goal.Owner) && p.Resources.Quotas.SameOwner(g.Goal.Node, scoped.Owner, g.Goal.Owner) {
			view.Budgets[t.Owner] = tunnelBudget{Consumers: min(global.MaxConsumers, scoped.MaxConsumers), Packets: tenancy.PacketQueueLimits(global, scoped, nil)}
		}
		if !t.Lifecycle.Released() {
			for _, a := range t.Addresses {
				add(t.Network, key, t.Owner, g.Goal.Owner, a.Addr())
			}
		}
		for _, dep := range g.Goal.Dependencies {
			if _, exists := view.Rows[dep.Key]; exists {
				continue
			}
			bridge, exists := p.Goals[dep.Key]
			if !exists || bridge.Bridge == nil {
				return nil, network.ErrPolicy
			}
			view.Rows[dep.Key] = s.Object(dep.Key)
			view.Owners[bridge.Bridge.Owner] = bridge.Goal.Owner
			if bridge.Bridge.Lifecycle.Released() {
				continue
			}
			for _, pool := range bridge.Bridge.Pools {
				view.Topology.Pools = append(view.Topology.Pools, network.RoutePool{Network: t.Network, Owner: bridge.Bridge.Owner, Prefix: pool.Prefix})
				add(t.Network, dep.Key, bridge.Bridge.Owner, bridge.Goal.Owner, pool.Gateway)
			}
		}
		views[t.Network] = view
	}
	for key, g := range p.Goals {
		if g.Goal.Kind != "task" || g.Goal.Lifecycle != nil && g.Goal.Lifecycle.Released() {
			continue
		}
		var service deployment.ComposeService
		if json.Unmarshal(g.Goal.Config, &service) != nil {
			return nil, network.ErrPolicy
		}
		for alias, attachment := range service.Networks {
			name := g.Goal.Tenant + "/" + g.Goal.App + "/" + alias
			refKey := deployment.ResourceKey("network-ref", g.Goal.Tenant, g.Goal.App, alias+"/"+g.Goal.Node)
			if reference, exists := p.Goals[refKey]; exists {
				var ref deployment.NetworkReference
				if json.Unmarshal(reference.Goal.Config, &ref) != nil {
					return nil, network.ErrPolicy
				}
				if ref.PacketNetwork != "" {
					name = ref.PacketNetwork
				}
			}
			view, exists := views[name]
			if !exists {
				continue
			}
			view.Rows[key] = s.Object(key)
			if _, exists := p.Goals[refKey]; exists {
				view.Rows[refKey] = s.Object(refKey)
			}
			for family, address := range []string{attachment.IPv4, attachment.IPv6} {
				if address != "" {
					a, err := netip.ParseAddr(address)
					if err != nil {
						return nil, err
					}
					material, materialErr := deployment.ResolveRetainedTaskNetwork(cluster, g.Goal, alias, objects)
					packetOwner := material.NativeOwner(cluster)
					endpoint := key + "/" + alias + "/" + strconv.Itoa(family)
					allocation, held := p.Addresses.AllocationOf(endpoint, s.Object(key).Generation)
					pool, pooled := p.Addresses.Pool(allocation.Pool)
					if materialErr != nil || packetOwner == ([32]byte{}) || !held || !pooled || allocation.Owner != hex.EncodeToString(packetOwner[:]) || pool.Owner != allocation.Owner || allocation.Generation != s.Object(key).Generation || allocation.Address != a {
						return nil, network.ErrPolicy
					}
					owner := engine.Owner(cluster, packetOwner)
					view.Owners[owner] = packetOwner
					add(name, key, owner, packetOwner, a)
					// A surged original runs beside its successor until it is
					// retired, and keeps serving: its address stays in the
					// network while the book holds it (x8app 2026-12-08: the
					// original went unreachable over the TUN the moment its
					// successor was committed, and the ingress timed out).
					if older, olderOwner, held := surgedOriginal(p.Addresses, endpoint, s.Object(key).Generation, a); held {
						owner := engine.Owner(cluster, olderOwner)
						view.Owners[owner] = olderOwner
						addAt(name, key, owner, olderOwner, older.Generation, older.Address)
					} else if original, generation, running := runningOriginalAddress(cluster, p, key, alias, family, endpoint, allocation, a); running {
						// The address book holds an original only once its
						// app's DNS group was published; the app's own
						// inventory knows every original that still runs
						// (x8app 2026-12-08, after #1703).
						addAt(name, key, owner, packetOwner, generation, original)
					}
				}
			}
			views[name] = view
		}
	}
	bridged := openBridges(p.Resources.Networks, views)
	across := map[string][]acrossPeer{}
	for name, sides := range bridged {
		for _, side := range sides {
			z := side.Peer
			other := views[z]
			for _, key := range desired.Sorted(other.Topology.Tunnels) {
				t := other.Topology.Tunnels[key]
				if t.Lifecycle.Released() || t.Lifecycle.Drain {
					continue
				}
				peer := acrossPeer{Network: z, Owner: t.Owner, Key: key, Spec: t, Side: side}
				for _, pool := range other.Topology.Pools {
					if pool.Network == z && pool.Owner == t.Owner {
						peer.Prefixes = append(peer.Prefixes, pool.Prefix)
					}
				}
				across[name] = append(across[name], peer)
			}
		}
	}
	for name, peers := range across {
		view := views[name]
		for _, peer := range peers {
			other := views[peer.Network]
			if _, known := view.Owners[peer.Owner]; !known {
				view.Owners[peer.Owner] = other.Owners[peer.Owner]
			}
			view.Rows[peer.Key] = other.Rows[peer.Key]
		}
		view.Across = peers
		views[name] = view
	}
	for name, view := range views {
		packets, err := network.NewPacketPolicy(endpoints[name])
		if err != nil {
			return nil, err
		}
		// An open virtual bridge adds the other network's endpoints. Two
		// bridged networks never overlap (tenancy keeps every network's
		// reservation apart); if their endpoints still collide, this
		// network keeps its own policy and the bridge carries nothing.
		if sides := bridged[name]; len(sides) > 0 {
			all := slices.Clone(endpoints[name])
			pairs := make([]network.BridgedNetworks, 0, len(sides))
			for _, side := range sides {
				all = append(all, acrossEndpoints(all, endpoints[side.Peer])...)
				pairs = append(pairs, network.BridgedNetworks{network.NetworkID(cluster, name), network.NetworkID(cluster, side.Peer)})
			}
			if widened, err := network.NewPacketPolicy(all, pairs...); err == nil {
				packets = widened
			} else {
				view.AcrossRefused = acrossConflict(cluster, views, all)
			}
		}
		view.Packets = packets
		views[name] = view
	}
	return views, nil
}

// acrossEndpoints are a bridged network's endpoints this network's policy
// takes: all but the server addresses a member already has here. A server
// uses its one server address for the TUN of every network it is in, so a
// server in this network and the bridged one, or in two networks bridged to
// this one (lab B5, 2026-12-07), has it in both; the policy keeps the first
// and the packets to it stay in that network. Any other address two
// networks share still refuses the widened policy.
func acrossEndpoints(have, other []network.Endpoint) []network.Endpoint {
	var out []network.Endpoint
	for _, e := range other {
		if slices.ContainsFunc(have, func(h network.Endpoint) bool { return h.Address == e.Address && h.Owner == e.Owner }) ||
			slices.ContainsFunc(out, func(h network.Endpoint) bool { return h.Address == e.Address && h.Owner == e.Owner }) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// acrossConflict names the address two endpoints of a widened policy share,
// for the node log and the TUN observation (never a committed reason).
func acrossConflict(cluster [32]byte, views map[string]tunnelView, all []network.Endpoint) string {
	names := map[[16]byte]string{}
	for name := range views {
		names[network.NetworkID(cluster, name)] = name
	}
	seen := map[netip.Addr]network.Endpoint{}
	for _, e := range all {
		if prior, dup := seen[e.Address]; dup {
			return "address conflict: " + e.Address.String() + " is " + hex.EncodeToString(prior.Owner[:4]) + "'s in " + names[prior.Network] + " and " + hex.EncodeToString(e.Owner[:4]) + "'s in " + names[e.Network]
		}
		seen[e.Address] = e
	}
	return "the bridged networks' endpoints are refused"
}

// bridgeSide is an open virtual bridge seen from one of its networks: the
// other network, and what each side may start.
type bridgeSide struct {
	Peer          string
	Start, Accept bool
	Protocol      uint8
	Ports         []network.RoutePortRange
}

// openBridges are, for each packet network with a view, the packet networks
// it reaches through an open virtual bridge, from the committed Resources
// alone (tenancy OpenBridgePackets), in the same order for the same state.
func openBridges[V any](n tenancy.Networks, views map[string]V) map[string][]bridgeSide {
	out := map[string][]bridgeSide{}
	for _, b := range n.OpenBridgePackets() {
		_, ok := views[b.A]
		_, other := views[b.B]
		if !ok || !other {
			continue
		}
		var ports []network.RoutePortRange
		for _, p := range b.Ports {
			ports = append(ports, network.RoutePortRange{First: p.First, Last: p.Last})
		}
		aStarts := b.Direction == tenancy.BridgeBoth || b.Direction == tenancy.BridgeAToB
		bStarts := b.Direction == tenancy.BridgeBoth || b.Direction == tenancy.BridgeBToA
		out[b.A] = append(out[b.A], bridgeSide{Peer: b.B, Start: aStarts, Accept: bStarts, Protocol: b.Protocol, Ports: ports})
		out[b.B] = append(out[b.B], bridgeSide{Peer: b.A, Start: bStarts, Accept: aStarts, Protocol: b.Protocol, Ports: slices.Clone(ports)})
	}
	return out
}

// Transport admission remains a cheap check over already-validated committed
// Goals. Exact refs, bilateral scope, endpoint and native budgets are checked
// again by the path/packet owner. A pair in different networks grants nothing
// unless an open virtual bridge links the two networks.
func managedTunnelGrant(s state.State, local, remote [32]byte, policies ...control.Policy) bool {
	current := func(original [32]byte) [32]byte {
		if len(policies) == 1 {
			return policies[0].ResourceWorkKey(s, original)
		}
		return original
	}
	if local == remote {
		return false
	}
	networks := map[string]uint8{}
	for key, o := range s.Objects(tenancy.ManagedNetworkSourcePrefix + "tun/") {
		if !o.Present {
			continue
		}
		source, identityErr := tenancy.ParseSourceIdentity(key)
		t, err := network.DecodeTunnel(o.Value)
		owner := strings.Split(t.Owner, "/")
		if err != nil || identityErr != nil || source.Kind != "tun" || len(owner) != 2 || len(owner[0]) != 64 || t.Network != tenancy.PacketNamespace(source.Tenant, source.Network) || t.Lifecycle.Drain {
			continue
		}
		bit := uint8(0)
		original, decodeErr := hex.DecodeString(owner[1])
		if decodeErr != nil || len(original) != 32 {
			continue
		}
		wire := current([32]byte(original))
		if wire == local {
			bit = 1
		} else if wire == remote {
			bit = 2
		}
		name := owner[0] + "/" + t.Network
		networks[name] |= bit
		if networks[name] == 3 {
			return true
		}
	}
	for key, o := range s.Objects("network/tun/") {
		if !o.Present {
			continue
		}
		parts := strings.Split(key, "/")
		var g deployment.GoalCommand
		if len(parts) != 6 || json.Unmarshal([]byte(o.Value), &g) != nil || g.Kind != "tunnel" || g.Tenant != parts[2] || g.App != parts[3] || g.Node != parts[5] || g.Lifecycle != nil && g.Lifecycle.Drain {
			continue
		}
		name := strings.Join(parts[2:5], "/")
		bit := uint8(0)
		if current(g.Owner) == local {
			bit = 1
		} else if current(g.Owner) == remote {
			bit = 2
		}
		networks[name] |= bit
		if networks[name] == 3 {
			return true
		}
	}
	// Across an open virtual bridge: this server has a TUN in one network and
	// the peer one in the other (virtual-bridge.md 6).
	if len(policies) != 1 {
		return false
	}
	resources, err := policies[0].Resources(s)
	if err != nil {
		return false
	}
	byNetwork := map[string]uint8{}
	for name, bits := range networks {
		if _, ns, ok := strings.Cut(name, "/"); ok {
			byNetwork[ns] |= bits
		}
	}
	for a, sides := range openBridges(resources.Networks, byNetwork) {
		for _, side := range sides {
			if byNetwork[a]&1 != 0 && byNetwork[side.Peer]&2 != 0 {
				return true
			}
		}
	}
	return false
}

// surgedOriginal is the older generation's allocation the book still holds
// for endpoint (a surged original running beside its successor, whose
// address is current), with its packet owner. One in another network than
// the successor's, or unreadable, is left out: it never stops the others.
func surgedOriginal(book network.Book, endpoint string, generation uint64, current netip.Addr) (network.Allocation, [32]byte, bool) {
	older, held := book.Older(endpoint, generation)
	if !held {
		return older, [32]byte{}, false
	}
	successor, _ := book.AllocationOf(endpoint, generation)
	pool, pooled := book.Pool(older.Pool)
	now, nowPooled := book.Pool(successor.Pool)
	raw, err := hex.DecodeString(older.Owner)
	if !pooled || !nowPooled || pool.Network != now.Network || pool.Owner != older.Owner || err != nil || len(raw) != 32 || older.Address == current {
		return older, [32]byte{}, false
	}
	return older, [32]byte(raw), true
}

// runningOriginalAddress is the address of family on alias of the Task
// original that still runs next to key's current generation
// (ResourceProjection.RunningOriginals): in the same pool as the current
// allocation, so the same server and owner, and held by no other endpoint.
func runningOriginalAddress(cluster [32]byte, p control.ResourceProjection, key, alias string, family int, endpoint string, current network.Allocation, now netip.Addr) (netip.Addr, uint64, bool) {
	o, running := p.RunningOriginals[key]
	if !running {
		return netip.Addr{}, 0, false
	}
	// The original was committed through the same checks; only its
	// attachments are read here.
	var g deployment.GoalCommand
	var service deployment.ComposeService
	if json.Unmarshal([]byte(o.Value), &g) != nil || g.Cluster != cluster || g.Kind != "task" || json.Unmarshal(g.Config, &service) != nil {
		return netip.Addr{}, 0, false
	}
	attachment, attached := service.Networks[alias]
	raw := attachment.IPv4
	if family == 1 {
		raw = attachment.IPv6
	}
	a, err := netip.ParseAddr(raw)
	pool, pooled := p.Addresses.Pool(current.Pool)
	if !attached || err != nil || a == now || !pooled || !pool.Prefix.Contains(a) || pool.Owner != current.Owner {
		return netip.Addr{}, 0, false
	}
	if held, taken := p.Addresses.AllocationAt(a); taken && held.Endpoint != endpoint {
		return netip.Addr{}, 0, false
	}
	return a, o.Generation, true
}
