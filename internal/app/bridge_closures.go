// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/tenancy"
)

var errBridgeClosedRefused = errors.New("virtual bridge closed report refused")

// bridgeClosureOwed is the first closing bridge this server carries and has
// not reported closed yet.
func bridgeClosureOwed(networks tenancy.Networks, node string) (tenancy.VirtualBridge, bool) {
	for _, b := range networks.AllBridges() {
		if b.Phase != tenancy.BridgeClosing || !slices.Contains(networks.BridgeServers(b), node) {
			continue
		}
		if !slices.ContainsFunc(b.Closures, func(c tenancy.BridgeClosure) bool { return c.Node == node }) {
			return b, true
		}
	}
	return tenancy.VirtualBridge{}, false
}

// reconcileBridgeClosures sends at most one virtual-bridge-closed report per
// pass, once this server carries the bridge no more: its TUNs route neither
// network's pools for the other and its isolation lets neither through.
func (r *Runtime) reconcileBridgeClosures(ctx context.Context, v cluster.View) error {
	if r.historicalOwner || !r.networkEnabled || r.installation == nil {
		return nil
	}
	node := r.installation.record.Root.Self.ID
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return err
	}
	b, owed := bridgeClosureOwed(resources.Networks, node)
	if !owed {
		return nil
	}
	if err := r.bridgeCarried(ctx, resources.Networks, b); err != nil {
		return err
	}
	closure := tenancy.BridgeClosure{Cluster: r.controlPolicy.Cluster, Owner: b.A.Tenant, ID: b.ID, Generation: b.Generation, Node: node, Key: r.Identity.Public}
	closure.Signature = ed25519.Sign(r.Identity.Private, tenancy.BridgeClosureBytes(closure))
	report := control.BridgeClosedReport{Schema: 1, Kind: "virtual-bridge-closed", Cluster: r.controlPolicy.Cluster, Reporter: r.Identity.Public,
		Epoch: v.State.ModuleEpoch(), RootRevision: v.State.Object(control.ResourcesKey).Revision, Closure: closure}
	report.Signature = ed25519.Sign(r.Identity.Private, control.BridgeClosedReportBytes(report))
	raw, _ := json.Marshal(report)
	reply, err := r.appCall(ctx, "virtual-bridge-closed", raw)
	if err != nil {
		return err
	}
	switch {
	case reply.Committed == nil:
		return errBridgeClosedRefused
	case reply.Committed.Result.Code == state.ConditionFailed:
		return nil // the view moved meanwhile; the next pass reads again
	case reply.Committed.Result.Code != state.Applied:
		return errBridgeClosedRefused
	}
	return nil
}

// errBridgeStillCarried: the closing bridge's routes or rules are still on
// this server; the next pass, after the TUN and isolation passes took them
// off, reports.
var errBridgeStillCarried = fmt.Errorf("%w: virtual bridge still carried here", reconcile.ErrPending)

// bridgeCarried reads what this server applied: its TUN journals (applied
// and desired) and its isolation, and asks bridgeCarriedBy.
func (r *Runtime) bridgeCarried(ctx context.Context, networks tenancy.Networks, b tenancy.VirtualBridge) error {
	var tunnels []network.TunnelSpec
	if r.tunnel != nil && r.tunnel.manager != nil {
		for _, key := range r.tunnel.manager.Keys() {
			row, err := r.tunnel.manager.View(key)
			if err != nil {
				return err
			}
			for _, resource := range []reconcile.Resource{row.State.Applied, row.State.Desired.Resource} {
				if !resource.Present {
					continue
				}
				spec, err := network.DecodeTunnel(resource.Spec)
				if err != nil {
					return err
				}
				tunnels = append(tunnels, spec)
			}
		}
	}
	var isolation *network.IsolationSpec
	boot, err := services.NativeBootID()
	if err != nil {
		return err
	}
	stored, err := r.reports.GetBounded(isolationRecordKey(boot), 100<<20)
	if err != nil && !errors.Is(err, storage.ErrMissing) {
		return err
	}
	if err == nil {
		record, err := decodeIsolationRecord(stored, r.owner, boot)
		if err != nil {
			return err
		}
		if record.State.Pending != nil {
			return errBridgeStillCarried
		}
		if record.State.Applied.Present {
			spec, err := network.DecodeIsolation(record.State.Applied.Spec)
			if err != nil {
				return err
			}
			isolation = &spec
		}
	}
	if bridgeCarriedBy(networks, b, tunnels, isolation) {
		return errBridgeStillCarried
	}
	return ctx.Err()
}

// bridgeCarriedBy: a TUN of one side whose bridge routes cover the other
// side's pools, or an isolation exception from a Bridge of one side to the
// other side's pools. Another bridge of the same network is not this one.
func bridgeCarriedBy(networks tenancy.Networks, b tenancy.VirtualBridge, tunnels []network.TunnelSpec, isolation *network.IsolationSpec) bool {
	pools := func(e tenancy.BridgeEnd) []netip.Prefix {
		var out []netip.Prefix
		for _, n := range networks.AllNetworks() {
			logical := n.Logical
			if logical == "" {
				logical = n.ID
			}
			if n.Tenant == e.Tenant && logical == e.Network {
				for _, p := range n.Pools {
					out = append(out, p.Prefix)
				}
			}
		}
		return out
	}
	overlaps := func(a, b []netip.Prefix) bool {
		return slices.ContainsFunc(a, func(p netip.Prefix) bool { return slices.ContainsFunc(b, p.Overlaps) })
	}
	sides := [2]struct {
		namespace string
		pools     []netip.Prefix
	}{{tenancy.PacketNamespace(b.A.Tenant, b.A.Network), pools(b.A)}, {tenancy.PacketNamespace(b.B.Tenant, b.B.Network), pools(b.B)}}
	for _, spec := range tunnels {
		for i, side := range sides {
			if spec.Network == side.namespace && overlaps(spec.BridgeRoutes, sides[1-i].pools) {
				return true
			}
		}
	}
	if isolation == nil {
		return false
	}
	for _, a := range isolation.Across {
		for _, bridge := range isolation.Bridges {
			if bridge.Device != a.Bridge {
				continue
			}
			for i, side := range sides {
				if overlaps(bridge.Prefixes, side.pools) && overlaps(a.Prefixes, sides[1-i].pools) {
					return true
				}
			}
		}
	}
	return false
}
