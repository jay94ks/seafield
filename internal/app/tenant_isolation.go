// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/tenancy"
)

type isolationRecord struct {
	Schema uint8
	Owner  string
	Boot   [32]byte
	Source [32]byte
	State  reconcile.State
}

func isolationRecordKey(boot [32]byte) string {
	return "network-isolation/" + hex.EncodeToString(boot[:])
}

func decodeIsolationRecord(raw []byte, owner string, boot [32]byte) (isolationRecord, error) {
	r, err := schema.Decode[isolationRecord](raw)
	if err != nil || r.Schema != 1 || r.Owner != owner || r.Boot != boot || boot == ([32]byte{}) || r.Source == ([32]byte{}) || reconcile.Validate(r.State) != nil {
		return r, errors.New("invalid original node isolation record")
	}
	resources := []reconcile.Resource{r.State.Desired.Resource, r.State.Applied}
	if r.State.Pending != nil {
		resources = append(resources, r.State.Pending.Target)
	}
	for _, resource := range resources {
		if !resource.Present {
			continue
		}
		spec, err := network.DecodeIsolation(resource.Spec)
		if err != nil || spec.Owner != owner {
			return r, errors.New("node isolation source/owner changed")
		}
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(raw, canonical) {
		return r, errors.New("noncanonical node isolation record")
	}
	return r, nil
}

func (r *Runtime) saveIsolation(record isolationRecord) error {
	if r.reports == nil || r.isolationFailed {
		return errors.New("original isolation store requires reopening")
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if _, err := decodeIsolationRecord(raw, r.owner, record.Boot); err != nil {
		return err
	}
	if err := r.reports.Write(map[string][]byte{isolationRecordKey(record.Boot): raw}); err != nil {
		r.isolationFailed = true
		return err
	}
	return nil
}

func (r *Runtime) isolationSpec(v cluster.View, projection control.ResourceProjection) (network.IsolationSpec, error) {
	return r.buildIsolationSpec(v, projection, true)
}

func (r *Runtime) isolationSharedHash(v cluster.View, projection control.ResourceProjection) ([32]byte, error) {
	spec, err := r.buildIsolationSpec(v, projection, false)
	if err != nil {
		return [32]byte{}, err
	}
	raw, _ := json.Marshal(spec)
	return sha256.Sum256(raw), nil
}

// tunnelTenantPrefixes is what a TUN adds to its tenant's isolation
// prefixes: its routes and addresses, except server addresses. Every TUN
// network on a server uses the server's own address and routes to its
// peers' addresses, so those are no tenant's.
//
// A bridge route (BridgeRoutes) is the other network's pool, reached across
// an open virtual bridge: it is that network's tenant's, never this one's,
// and its exception is the bridge's own (isolationAcross). Counting it here
// claimed another tenant's pool for this tenant, and a cross-tenant bridge
// stopped the whole isolation with ErrPolicy (lab B5 2026-12-07, jay4).
func tunnelTenantPrefixes(tenant string, tunnel network.TunnelSpec) []network.TenantPrefix {
	var out []network.TenantPrefix
	for _, prefix := range append(withoutBridgeRoutes(tunnel.Clone().Routes, tunnel), tunnel.Addresses...) {
		if !network.SharedServerPrefix(prefix) {
			out = append(out, network.TenantPrefix{Tenant: tenant, Prefix: prefix})
		}
	}
	return out
}

// withoutBridgeRoutes leaves the TUN's bridge routes out of prefixes. A
// journal written by either layout (bridge routes in Routes, #1668, or in
// HostRoutes) names them in BridgeRoutes.
func withoutBridgeRoutes(prefixes []netip.Prefix, tunnel network.TunnelSpec) []netip.Prefix {
	return slices.DeleteFunc(prefixes, func(p netip.Prefix) bool { return slices.Contains(tunnel.BridgeRoutes, p) })
}

// isolationAcross are the exceptions an open virtual bridge needs in this
// server's isolation (virtual-bridge.md 6 nft): for each of its managed
// Bridges in a bridged network, the other network's pools its TUN routes,
// with what each side may start. A server in both networks reaches the
// other one through its own Bridge and TUN there.
func (r *Runtime) isolationAcross(v cluster.View, projection control.ResourceProjection, tunnels map[string]string, bridges map[string][]string) ([]network.IsolationAcross, error) {
	if len(projection.Resources.Networks.OpenBridgePackets()) == 0 {
		return nil, nil
	}
	views, err := managedTunnelViews(r.controlPolicy.Cluster, v.State, projection)
	if err != nil {
		return nil, err
	}
	var out []network.IsolationAcross
	for namespace, local := range bridges {
		view := views[namespace]
		skip := view.localAcross(r.owner)
		type key struct{ network, via string }
		entries := map[key]*network.IsolationAcross{}
		var order []key
		add := func(peer acrossPeer, via string, prefixes []netip.Prefix) {
			if via == "" || len(prefixes) == 0 {
				return
			}
			k := key{peer.Network, via}
			a := entries[k]
			if a == nil {
				a = &network.IsolationAcross{Tunnel: via, Start: peer.Side.Start, Accept: peer.Side.Accept, Protocol: peer.Side.Protocol, Ports: peer.Side.Ports}
				entries[k] = a
				order = append(order, k)
			}
			a.Prefixes = append(a.Prefixes, prefixes...)
		}
		for _, peer := range view.Across {
			switch {
			case !skip[peer.Network]:
				// through this network's TUN
				if peer.Owner != r.owner {
					add(peer, tunnels[namespace], peer.Prefixes)
				}
			case peer.Owner == r.owner:
				// a server in both: its own Bridge in the other network
				for _, bridge := range bridges[peer.Network] {
					add(peer, bridge, peer.Prefixes)
				}
			default:
				// a server in both: the other network's TUN
				add(peer, tunnels[peer.Network], peer.Prefixes)
			}
		}
		for _, k := range order {
			for _, bridge := range local {
				a := *entries[k]
				a.Bridge = bridge
				a.Prefixes = slices.Clone(a.Prefixes)
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// unreadableTunnels remembers the journal records already reported, so a
// record that stays unreadable is logged once, not on every pass.
var unreadableTunnels sync.Map

func warnUnreadableTunnel(key string, generation uint64, err error) {
	if _, seen := unreadableTunnels.LoadOrStore(fmt.Sprintf("%s@%d", key, generation), true); !seen {
		logsub.Warnf(logsub.Network, "isolation: TUN journal record %s (generation %d) cannot be read by this build, left out of the isolation; the other TUNs keep theirs: %v", key, generation, err)
	}
}

func (r *Runtime) buildIsolationSpec(v cluster.View, projection control.ResourceProjection, includeOriginal bool) (network.IsolationSpec, error) {
	spec := network.IsolationSpec{Schema: 1, Owner: r.owner}
	if r.Identity == nil {
		return spec, network.ErrPolicy
	}
	// Each Bridge and TUN's own network (isolationNetworkOf), so a Bridge
	// can be told its whole network: its members' committed pools, the
	// pools of its network's Bridges here and what its network's TUNs reach
	// (IsolationBridge.Network).
	bridgeNetwork, networkPrefixes := map[string]string{}, map[string][]netip.Prefix{}
	for _, definition := range projection.Resources.Networks.AllNetworks() {
		identity := "managed/" + definition.Scope() + "/" + definition.Logical
		for _, pool := range definition.Pools {
			spec.Prefixes = append(spec.Prefixes, network.TenantPrefix{Tenant: definition.Scope(), Prefix: pool.Prefix})
			if definition.Logical != "" {
				networkPrefixes[identity] = append(networkPrefixes[identity], pool.Prefix)
			}
		}
		// A tunnel address is the server's address, shared by every network
		// on the server inside each network's own namespace: no tenant's.
	}
	// The committed pools are every tenant's base: no one tenant's fault
	// (ContainIsolation).
	base := len(spec.Prefixes)
	previous := r.appliedIsolation()
	addBridge := func(tenant, key string, generation uint64, native reconcile.Resource) error {
		bridge, err := network.DecodeBridge(native.Spec)
		if err != nil || bridge.Owner != r.owner || generation == 0 || tenant == "" {
			return errors.New("isolation Bridge lost its original source ownership")
		}
		device, err := network.BridgeDeviceName(r.owner, key, generation, sha256.Sum256([]byte(native.Spec)))
		if err != nil {
			return err
		}
		binding := network.IsolationBridge{Tenant: tenant, Device: device, Managed: bridge.GatewayMode == network.ManagedGatewayMode}
		for _, pool := range bridge.Pools {
			spec.Prefixes = append(spec.Prefixes, network.TenantPrefix{Tenant: tenant, Prefix: pool.Prefix})
			binding.Prefixes = append(binding.Prefixes, pool.Prefix)
		}
		if r.isolation.built != nil {
			r.isolation.built[device] = isolatedBridge{key, generation}
		}
		identity := isolationNetworkOf(tenant, key)
		bridgeNetwork[device] = identity
		networkPrefixes[identity] = append(networkPrefixes[identity], binding.Prefixes...)
		spec.Bridges = append(spec.Bridges, binding)
		return nil
	}
	addDesired := func(tenant, key string, bridge network.BridgeSpec) error {
		raw, err := json.Marshal(bridge)
		if err != nil {
			return err
		}
		object := v.State.Object(key)
		return addBridge(tenant, key, object.Generation, reconcile.Resource{Generation: object.Generation, Present: true, Spec: string(raw)})
	}
	addTunnel := func(tenant, key string, native reconcile.Resource) error {
		tunnel, err := network.DecodeTunnel(native.Spec)
		if err != nil || tunnel.Owner != r.owner || native.Generation == 0 || tenant == "" {
			return errors.New("isolation TUN lost its original source ownership")
		}
		if tunnel.RoutePolicy != nil {
			return nil // Bilateral route exceptions use their own exact contract.
		}
		device, err := network.TunnelDeviceName(key, native.Generation, tunnel)
		if err != nil {
			return err
		}
		spec.Tunnels = append(spec.Tunnels, network.IsolationTunnel{Tenant: tenant, Device: device, Prefixes: withoutBridgeRoutes(tunnel.Overlay(), tunnel)})
		identity := isolationNetworkOf(tenant, key)
		networkPrefixes[identity] = append(networkPrefixes[identity], spec.Tunnels[len(spec.Tunnels)-1].Prefixes...)
		spec.Prefixes = append(spec.Prefixes, tunnelTenantPrefixes(tenant, tunnel)...)
		return nil
	}
	// This server's managed TUN and Bridges per packet network: an open
	// virtual bridge's exceptions join them (isolationAcross).
	localTunnels, localBridges := map[string]string{}, map[string][]string{}
	for key, source := range projection.ManagedSources {
		namespace := tenancy.PacketNamespace(source.Network.Tenant, source.Network.Logical)
		if source.Tunnel != nil && source.Network.Owner == r.Identity.Public && source.Closed == nil && !source.Network.Draining {
			tunnel := source.Tunnel.Clone()
			tunnel.Lifecycle = schema.Lifecycle{}
			raw, _ := json.Marshal(tunnel)
			object := v.State.Object(key)
			before := len(spec.Tunnels)
			if err := addTunnel(source.Network.Scope(), key, reconcile.Resource{Generation: object.Generation, Present: true, Spec: string(raw)}); err != nil {
				return spec, err
			}
			if len(spec.Tunnels) > before {
				localTunnels[namespace] = spec.Tunnels[len(spec.Tunnels)-1].Device
			}
		}
		if source.Bridge == nil || source.Network.Owner != r.Identity.Public || source.Closed != nil || source.Network.Draining {
			continue
		}
		bridge := *source.Bridge
		bridge.Lifecycle = schema.Lifecycle{}
		if err := addDesired(source.Network.Scope(), key, bridge); err != nil {
			return spec, err
		}
		if b := spec.Bridges[len(spec.Bridges)-1]; b.Managed {
			localBridges[namespace] = append(localBridges[namespace], b.Device)
		}
	}
	across, acrossErr := r.isolationAcross(v, projection, localTunnels, localBridges)
	if acrossErr != nil {
		// The open bridges' view failed: keep the across exceptions last
		// applied, add none (the closed side), and go on for the rest.
		across = nil
		if previous != nil {
			across = previous.Across
		}
	}
	spec.Across = across
	for key, goal := range projection.Goals {
		if goal.Bridge != nil && goal.Goal.Owner == r.Identity.Public && !goal.Bridge.Lifecycle.Drain {
			if err := addDesired(goal.Goal.Tenant, key, *goal.Bridge); err != nil {
				return spec, err
			}
		}
		if goal.Tunnel != nil && goal.Goal.Owner == r.Identity.Public && !goal.Tunnel.Lifecycle.Drain {
			raw, _ := json.Marshal(goal.Tunnel)
			object := v.State.Object(key)
			if err := addTunnel(goal.Goal.Tenant, key, reconcile.Resource{Generation: object.Generation, Present: true, Spec: string(raw)}); err != nil {
				return spec, err
			}
		}
	}
	if includeOriginal && r.tunnel != nil && r.tunnel.manager != nil {
		for _, key := range r.tunnel.manager.Keys() {
			row, err := r.tunnel.manager.View(key)
			if err != nil {
				return spec, err
			}
			tenant := row.Scope.Tenant
			if source, exists := projection.ManagedSources[key]; exists {
				if tenant != "" && tenant != source.Network.Scope() {
					return spec, errors.New("original isolation TUN tenant changed")
				}
				tenant = source.Network.Scope()
			} else if goal, exists := projection.Goals[key]; exists {
				if tenant != "" && tenant != goal.Goal.Tenant {
					return spec, errors.New("original app TUN tenant changed")
				}
				tenant = goal.Goal.Tenant
			}
			resources := []reconcile.Resource{row.State.Desired.Resource, row.State.Applied}
			if row.State.Pending != nil {
				resources = append(resources, row.State.Pending.Target)
			}
			for _, native := range resources {
				if !native.Present {
					continue
				}
				if _, err := network.DecodeTunnel(native.Spec); err != nil {
					// A journal record this build cannot read (lab
					// 2026-12-07: #1668-layout records stopped jay4's whole
					// isolation, sfc-system with it). Only this record is
					// left out and reported; every other TUN keeps its
					// isolation, and the record is never a removal target.
					warnUnreadableTunnel(key, native.Generation, err)
					continue
				}
				if err := addTunnel(tenant, key, native); err != nil {
					return spec, err
				}
			}
		}
	}
	// Historical Applied/pending resources stay protected until their actual
	// journal closes. A new source cannot silently erase the old native Bridge.
	if includeOriginal && r.network != nil {
		for _, key := range r.network.Keys() {
			row, err := r.network.View(key)
			if err != nil {
				return spec, err
			}
			tenant := row.Scope.Tenant
			if source, ok := projection.ManagedSources[key]; ok {
				if tenant != "" && tenant != source.Network.Scope() {
					return spec, errors.New("isolation Bridge tenant changed")
				}
				tenant = source.Network.Scope()
			} else if goal, ok := projection.Goals[key]; ok {
				if tenant != "" && tenant != goal.Goal.Tenant {
					return spec, errors.New("isolation app Bridge tenant changed")
				}
				tenant = goal.Goal.Tenant
			}
			resources := []reconcile.Resource{row.State.Desired.Resource, row.State.Applied}
			if row.State.Pending != nil {
				resources = append(resources, row.State.Pending.Target)
			}
			for _, native := range resources {
				if native.Present {
					if err := addBridge(tenant, key, native.Generation, native); err != nil {
						return spec, err
					}
				}
			}
		}
	}
	// Only this node knows its builds' networks: they are no part of what
	// the nodes agree on (isolationSharedHash).
	if includeOriginal {
		builds, err := r.buildNetworkRecords()
		if err != nil {
			logsub.WarnEvery(logsub.Network, "build-isolation", time.Minute, "isolation: %v; the other networks keep theirs", err)
		}
		for _, row := range builds {
			bridge, err := network.BuildBridge(r.owner, row.Job, row.Prefix, buildNetworkMTU)
			if err != nil {
				return spec, err
			}
			raw, err := json.Marshal(bridge)
			if err != nil {
				return spec, err
			}
			if err := addBridge(row.Tenant, network.BuildBridgeKey(row.Job), 1, reconcile.Resource{Generation: 1, Present: true, Spec: string(raw)}); err != nil {
				return spec, err
			}
			spec.Bridges[len(spec.Bridges)-1].Sealed = true
		}
	}
	if projection.NetworkAuthority != nil {
		for _, ref := range projection.NetworkAuthority.RouteReferences() {
			if ref.Native == nil || ref.Local.Owner != r.Identity.Public || ref.Closed != nil {
				continue
			}
			work, err := r.controlPolicy.RouteWork(v.State, r.commandIdentity().Public, control.RouteWorkRequest{Reference: ref.ID})
			if err != nil || !work.PrepareAllowed || ref.Dispatch == nil || work.Peer.Dispatch == nil || work.Tunnel.RoutePolicy == nil || work.Tunnel.RoutePolicy.Bridge == "" {
				continue
			}
			device, err := network.TunnelDeviceName(ref.RouteNativeKey(), ref.Generation, work.Tunnel)
			if err != nil {
				return spec, err
			}
			spec.Routes = append(spec.Routes, network.IsolationRoute{Device: device, Policy: *work.Tunnel.RoutePolicy})
		}
	}
	withBridgeNetworks(&spec, bridgeNetwork, networkPrefixes)
	builds := takeBuildRows(&spec)
	contained, faults, err := network.ContainIsolation(spec, base, previous)
	if err == nil {
		var left []network.IsolationFault
		contained, left = addBuildRows(contained, builds)
		faults = append(faults, left...)
	}
	if acrossErr != nil {
		faults = append(faults, network.IsolationFault{Tenant: "(open bridges)", Err: acrossErr})
	}
	if includeOriginal {
		r.isolationFaults = faults
		for _, f := range faults {
			warnIsolationFault(f)
		}
	}
	return contained, err
}

// isolationNetworkOf names the network a Bridge or TUN source belongs to,
// from its key alone, so desired sources and journal records agree: a
// managed member is its tenant's logical network; an app Bridge or TUN is
// its app network (tenant/app/alias, any server). Any other key is a
// network of its own.
func isolationNetworkOf(tenant, key string) string {
	if id, err := tenancy.ParseSourceIdentity(key); err == nil {
		return "managed/" + tenant + "/" + id.Network
	}
	for _, prefix := range []string{"network/bridge/", "network/tun/"} {
		if rest, ok := strings.CutPrefix(key, prefix); ok {
			if i := strings.LastIndex(rest, "/"); i > 0 {
				return "app/" + tenant + "/" + rest[:i]
			}
		}
	}
	return "key/" + key
}

// withBridgeNetworks fills each Bridge's Network: what its network holds of
// its own tenant (a prefix of another tenant, or a server address, is no
// network's here; those have their own rules).
func withBridgeNetworks(spec *network.IsolationSpec, bridgeNetwork map[string]string, networkPrefixes map[string][]netip.Prefix) {
	for i := range spec.Bridges {
		b := &spec.Bridges[i]
		b.Network = nil
		for _, prefix := range networkPrefixes[bridgeNetwork[b.Device]] {
			if slices.ContainsFunc(spec.Prefixes, func(p network.TenantPrefix) bool {
				return p.Tenant == b.Tenant && p.Prefix.Bits() <= prefix.Bits() && p.Prefix.Contains(prefix.Addr())
			}) {
				b.Network = append(b.Network, prefix)
			}
		}
		if len(b.Network) == 0 {
			b.Network = slices.Clone(b.Prefixes)
		}
	}
}

// appliedIsolation is the isolation spec last applied in this kernel boot,
// or nil: what a tenant kept closed keeps (ContainIsolation).
func (r *Runtime) appliedIsolation() *network.IsolationSpec {
	if r.reports == nil || r.isolationFailed {
		return nil
	}
	boot, err := services.NativeBootID()
	if err != nil {
		return nil
	}
	raw, err := r.reports.GetBounded(isolationRecordKey(boot), 100<<20)
	if err != nil {
		return nil
	}
	record, err := decodeIsolationRecord(raw, r.owner, boot)
	if err != nil || !record.State.Applied.Present {
		return nil
	}
	applied, err := network.DecodeIsolation(record.State.Applied.Spec)
	if err != nil {
		return nil
	}
	return &applied
}

// countGatewayUse keeps the counting of containers' connections to their
// gateway on the applied Bridges. It blocks nothing, so a failure is only
// logged.
func (r *Runtime) countGatewayUse(ctx context.Context) {
	applied := r.appliedIsolation()
	if applied == nil {
		return
	}
	if err := network.CountGatewayUse(ctx, *applied); err != nil {
		logsub.Changed(logsub.Network, "gateway-use", "connections to the gateway are not counted: %v", err)
		return
	}
	logsub.ClearChanged(logsub.Network, "gateway-use")
}

// isolationFaultsSeen remembers the faults already logged, so one that
// stays is logged once, not on every pass. Each pass still reports it.
var isolationFaultsSeen sync.Map

func warnIsolationFault(f network.IsolationFault) {
	if _, seen := isolationFaultsSeen.LoadOrStore(f.Error(), true); !seen {
		logsub.Warnf(logsub.Network, "isolation: %v; the other tenants and sfc-system keep theirs", f)
	}
}

// isolationDesired stamps the wanted spec with a revision past the journal's.
// The view index is only a stamp, not the spec's source: the spec also
// follows this server's own Bridge and TUN journals, which move between
// passes without a new Raft entry (a network draining, a TUN apply that
// failed). A different spec at the same index must still go forward, or every
// later pass stops on ErrDesired until the cluster writes again.
func isolationDesired(old, wanted reconcile.Desired) reconcile.Desired {
	if wanted.Revision > old.Revision {
		return wanted
	}
	wanted.Revision = old.Revision
	if wanted != old {
		wanted.Revision++
	}
	return wanted
}

func (r *Runtime) reconcileTenantIsolation(ctx context.Context, v cluster.View, projection control.ResourceProjection) (failure error) {
	r.isolationMu.Lock()
	defer r.isolationMu.Unlock()
	defer func() {
		if failure == nil {
			r.countGatewayUse(ctx)
		}
	}()
	r.isolation.built = map[string]isolatedBridge{}
	spec, err := r.isolationSpec(v, projection)
	if err != nil {
		return err
	}
	// Only the Bridges the table applied by this call holds open the gate.
	built := r.isolation.built
	defer func() {
		if failure == nil {
			r.isolationOpened(built)
		}
	}()
	if r.reports == nil && len(spec.Bridges) == 0 {
		return nil
	}
	if r.reports == nil || r.isolationFailed {
		return errors.New("original isolation store requires reopening")
	}
	boot, err := services.NativeBootID()
	if err != nil {
		return err
	}
	key := isolationRecordKey(boot)
	raw, err := r.reports.GetBounded(key, 100<<20)
	var record isolationRecord
	if errors.Is(err, storage.ErrMissing) {
		if len(spec.Bridges) == 0 {
			return nil
		} // Blank node has no native policy.
		// No journal for this boot: the first isolation this owner
		// programs. An earlier cluster's table (re-init, new node key)
		// would still drop traffic on the old bridge names.
		// The earlier node keys this sfcd still runs keep their tables.
		if _, err := network.RemoveForeignIsolation(r.owner, r.retainedIsolationOwners()...); err != nil {
			return err
		}
		if present, err := network.IsolationExists(r.owner); err != nil || present {
			return errors.Join(err, errors.New("native isolation has no original kernel-boot journal"))
		}
		record = isolationRecord{Schema: 1, Owner: r.owner, Boot: boot}
	} else if err != nil {
		return err
	} else {
		record, err = decodeIsolationRecord(raw, r.owner, boot)
		if err != nil {
			return err
		}
	}
	wanted := reconcile.Desired{Revision: v.State.Index()}
	record.Source, err = r.isolationSharedHash(v, projection)
	if err != nil {
		return err
	}
	if len(spec.Bridges) != 0 {
		generation := record.State.GenerationFloor
		if generation == 0 || !record.State.Desired.Present {
			if generation == ^uint64(0) {
				return reconcile.ErrDesired
			}
			generation++
		}
		value, _ := json.Marshal(spec)
		wanted.Resource = reconcile.Resource{Generation: generation, Present: true, Spec: string(value)}
	} else {
		wanted.Retiring = record.State.GenerationFloor
	}
	record.State, err = reconcile.SetDesired(record.State, isolationDesired(record.State.Desired, wanted))
	if err != nil {
		return err
	}
	if err := r.saveIsolation(record); err != nil {
		return err
	}
	operation := record.State.Pending
	if operation == nil {
		record.State, operation, err = reconcile.Plan(record.State)
		if err != nil {
			return err
		}
		if operation == nil {
			if !record.State.Applied.Present {
				return nil
			}
			applied, err := network.DecodeIsolation(record.State.Applied.Spec)
			if err != nil {
				return err
			}
			if upgraded, err := network.UpgradeIsolation(ctx, applied); err != nil {
				return fmt.Errorf("tenant isolation table %s: replacing the per-prefix layout: %w", network.IsolationTableName(applied.Owner), err)
			} else if upgraded {
				logsub.Infof(logsub.Network, "tenant isolation table %s: replaced the per-prefix layout by the set layout (same isolation)", network.IsolationTableName(applied.Owner))
			}
			return repairIsolation(ctx, applied, network.InspectIsolation, network.ApplyIsolation)
		}
		if err := r.saveIsolation(record); err != nil {
			return err
		}
	}
	first := operation.Phase == reconcile.Prepared
	if first {
		record.State, err = reconcile.Dispatch(record.State, operation.ID)
		if err != nil {
			return err
		}
		if err := r.saveIsolation(record); err != nil {
			return err
		}
	}
	target, err := network.DecodeIsolation(operation.Target.Spec)
	if err != nil {
		return err
	}
	var effectErr error
	if operation.Kind == reconcile.Remove {
		effectErr = network.RemoveIsolation(ctx, target)
	} else {
		var previous *network.IsolationSpec
		if record.State.Applied.Present {
			old, err := network.DecodeIsolation(record.State.Applied.Spec)
			if err != nil {
				return err
			}
			previous = &old
		}
		effectErr = repairPendingIsolation(ctx, previous, network.IsolationExists, network.InspectIsolation, network.ApplyIsolation)
		if effectErr == nil {
			effectErr = network.ApplyIsolation(ctx, previous, target, first)
		}
	}
	outcome := reconcile.EffectApplied
	if effectErr != nil {
		outcome = reconcile.EffectUnknown
	}
	record.State, err = reconcile.Settle(record.State, operation.ID, outcome)
	if err != nil {
		return errors.Join(effectErr, err)
	}
	if err := r.saveIsolation(record); err != nil {
		return errors.Join(effectErr, err)
	}
	if effectErr != nil {
		return effectErr
	}
	if record.State.Applied != record.State.Desired.Resource {
		return reconcile.ErrPending
	}
	return nil
}

// New route admission cannot use an uninstalled/stale baseline. Existing gate
// reads remain readonly; this native readback runs on the owner/RPC IO path.
func (r *Runtime) tenantIsolationReady(v cluster.View, projection control.ResourceProjection) error {
	r.isolationMu.Lock()
	defer r.isolationMu.Unlock()
	if r.reports == nil || r.isolationFailed {
		return errors.New("isolation store is unavailable")
	}
	spec, err := r.isolationSpec(v, projection)
	if err != nil {
		return err
	}
	boot, err := services.NativeBootID()
	if err != nil {
		return err
	}
	raw, err := r.reports.GetBounded(isolationRecordKey(boot), 100<<20)
	if err != nil {
		return err
	}
	record, err := decodeIsolationRecord(raw, r.owner, boot)
	if err != nil {
		return err
	}
	wanted, _ := json.Marshal(spec)
	if record.State.Pending != nil || !record.State.Applied.Present || record.State.Applied != record.State.Desired.Resource || record.State.Applied.Spec != string(wanted) {
		return reconcile.ErrPending
	}
	return isolationPresent(spec, network.InspectIsolation)
}

// isolationPresent checks that the kernel holds the isolation table of
// spec, and says which table is wrong or missing when it does not.
func isolationPresent(spec network.IsolationSpec, inspect func(network.IsolationSpec) (bool, error)) error {
	present, err := inspect(spec)
	if err != nil {
		return fmt.Errorf("tenant isolation table %s: %w", network.IsolationTableName(spec.Owner), errors.Join(err, network.ErrKernelOwnership))
	}
	if !present {
		return fmt.Errorf("%w: tenant isolation table %s is missing", network.ErrKernelOwnership, network.IsolationTableName(spec.Owner))
	}
	return nil
}

// repairIsolation checks the applied isolation on a pass with nothing to
// apply. A table that is gone (someone deleted it, or a firewall tool
// flushed the ruleset) is made again from the applied spec: it is this
// owner's own table, and without it no tenant is isolated (lab
// 2026-12-01: the pass failed on it for an hour and stopped every app on
// the node). A table that is there but differs is still refused.
func repairIsolation(ctx context.Context, applied network.IsolationSpec, inspect func(network.IsolationSpec) (bool, error), apply func(context.Context, *network.IsolationSpec, network.IsolationSpec, bool) error) error {
	present, err := inspect(applied)
	if err != nil || present {
		return isolationPresent(applied, func(network.IsolationSpec) (bool, error) { return present, err })
	}
	name := network.IsolationTableName(applied.Owner)
	logsub.Warnf(logsub.Network, "tenant isolation table %s was missing; making it again from the applied isolation", name)
	if err := apply(ctx, nil, applied, true); err != nil {
		return fmt.Errorf("%w: tenant isolation table %s is missing and could not be made again: %v", network.ErrKernelOwnership, name, err)
	}
	return isolationPresent(applied, inspect)
}

// repairPendingIsolation runs before an Apply of an owner whose table is
// gone entirely. ApplyIsolation replaces a table in one nft batch, so its own
// effect never leaves the table missing: something else removed it. The
// applied spec (previous) is made again first, exactly as repairIsolation
// does, and the Apply then replaces it as usual. Without it a retry with
// create false fails on every pass (lab 2026-12-01, jay2).
func repairPendingIsolation(ctx context.Context, previous *network.IsolationSpec, exists func(string) (bool, error), inspect func(network.IsolationSpec) (bool, error), apply func(context.Context, *network.IsolationSpec, network.IsolationSpec, bool) error) error {
	if previous == nil {
		return nil
	}
	present, err := exists(previous.Owner)
	if err != nil || present {
		return err
	}
	return repairIsolation(ctx, *previous, inspect, apply)
}

// retainedIsolationOwners are the owners of the other native owners this
// sfcd runs (the current key and the earlier node keys), never this one.
func (r *Runtime) retainedIsolationOwners() []string {
	var owners []string
	for _, o := range r.physicalOwners() {
		if o.owner != "" && o.owner != r.owner {
			owners = append(owners, o.owner)
		}
	}
	return owners
}

// Manager's consumer callback must never reenter Manager/View. Its read-set
// digest covers committed sources; the applied spec additionally retains all
// original native resources. Unrelated app progress does not renew this digest.
func (r *Runtime) tenantIsolationAdmissionReady(v cluster.View, projection control.ResourceProjection) error {
	r.isolationMu.Lock()
	defer r.isolationMu.Unlock()
	if r.reports == nil || r.isolationFailed {
		return errors.New("isolation store is unavailable")
	}
	source, err := r.isolationSharedHash(v, projection)
	if err != nil {
		return err
	}
	boot, err := services.NativeBootID()
	if err != nil {
		return err
	}
	raw, err := r.reports.GetBounded(isolationRecordKey(boot), 100<<20)
	if err != nil {
		return err
	}
	record, err := decodeIsolationRecord(raw, r.owner, boot)
	if err != nil {
		return err
	}
	return isolationAdmission(record, source, network.InspectIsolation)
}

// isolationAdmission admits a new network consumer only when the record has
// applied the current isolation AND the kernel holds exactly that table now
// (inspect reads it back: table, chains and every rule). A record that says
// applied is not enough: while the table is gone or differs, no container of
// any tenant joins a network on this server (fail-closed), even when the
// owner pass failed and the workloads run anyway (reconcileManagedPass).
func isolationAdmission(record isolationRecord, source [32]byte, inspect func(network.IsolationSpec) (bool, error)) error {
	if record.Source != source || record.State.Pending != nil || !record.State.Applied.Present || record.State.Applied != record.State.Desired.Resource {
		return reconcile.ErrPending
	}
	spec, err := network.DecodeIsolation(record.State.Applied.Spec)
	if err != nil {
		return err
	}
	return isolationPresent(spec, inspect)
}
