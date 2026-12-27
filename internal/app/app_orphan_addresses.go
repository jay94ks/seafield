// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// releaseOrphanAddresses advances, by at most one report, the release of the
// addresses a takeover left with no holder: fence, the DNS consumers close,
// release on this server's proof. It reads only the stored state, so it goes
// on after a restart or a new leader. The leader releases those of a server a
// node cleanup removed.
//
// uses buildinfo.AppTakeoverAddressesV1.
func (r *Runtime) releaseOrphanAddresses(ctx context.Context, v cluster.View, apps control.Apps) (bool, error) {
	if !r.Engine().ClusterFeatures().Has(buildinfo.AppTakeoverAddressesV1) {
		return false, nil
	}
	a, _, known := apps.NetworkDNS(r.Identity.Public)
	if !known {
		return false, nil
	}
	cleaned := r.controlPolicy.CleanedKey(v.State)
	var failures []error
	for _, app := range apps.Records() {
		for _, alloc := range apps.OrphanAddresses(v.State, app.Tenant, app.App) {
			owner, err := identity.ParseKey(alloc.Owner)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			abandoned := cleaned(owner) && r.Engine().IsLeader()
			native, local := r.nativeOwner(owner)
			if !abandoned && !local {
				continue
			}
			parts := strings.Split(alloc.Endpoint, "/")
			key := strings.Join(parts[:len(parts)-2], "/")
			fence, fenced := a.AddressRetirement(alloc)
			detail := control.AppRetirementProgress{}
			switch {
			case abandoned:
				if fenced {
					// Ask what the reducer will ask before sending: a report
					// it can only refuse is a Raft entry for nothing.
					book, err := r.controlPolicy.NodeCleanups(v.State)
					if err != nil {
						failures = append(failures, err)
						continue
					}
					if _, err := a.ReleaseAbandoned(alloc, book.Revision, cleaned, time.Now().Unix()); err != nil {
						r.noteAppWait(app, app.Revision, "address/"+alloc.Endpoint, fmt.Sprintf("the address %s of generation %d waits for the DNS of %s to close", alloc.Address, alloc.Generation, openConsumers(a, fence, cleaned)))
						continue
					}
				}
				detail.Phase = "orphan-abandon"
			case !fenced:
				detail.Phase = "orphan-fence"
			case !a.AddressConsumersSettled(alloc):
				r.noteAppWait(app, app.Revision, "address/"+alloc.Endpoint, fmt.Sprintf("the address %s of generation %d waits for its DNS consumers to close", alloc.Address, alloc.Generation))
				continue
			default:
				proof, err := r.orphanAddressProof(ctx, key, alloc, fence, native)
				if errors.Is(err, reconcile.ErrPending) {
					r.noteAppWait(app, app.Revision, "address/"+alloc.Endpoint, fmt.Sprintf("the address %s of generation %d waits until its container is gone", alloc.Address, alloc.Generation))
					continue
				}
				if err != nil {
					failures = append(failures, fmt.Errorf("app %s/%s: address %s generation %d: %w", app.Tenant, app.App, alloc.Address, alloc.Generation, err))
					continue
				}
				detail.Phase, detail.Addresses = "orphan-release", []services.AddressOwnerClose{proof}
			}
			r.noteAppWait(app, app.Revision, "address/"+alloc.Endpoint, "")
			report := r.newAppProgress(v, app, "retire-addresses", key, nil)
			report.Retire, report.OrphanAddresses = &detail, true
			// A report that was not committed, or is held after a rejection,
			// uses up nothing: the pass goes on to the other steps.
			if err := r.sendAppProgress(ctx, report); err != nil {
				if !errors.Is(err, reconcile.ErrPending) {
					failures = append(failures, fmt.Errorf("app %s/%s: %s %s: %w", app.Tenant, app.App, detail.Phase, alloc.Address, err))
				}
				continue
			}
			return true, errors.Join(failures...)
		}
	}
	return false, errors.Join(failures...)
}

// abandonedReleaseWaits says why the release of a removed server's addresses
// would be refused: every one is fenced, and a DNS of a server still in the
// cluster has one open. Empty: send the report.
//
// uses buildinfo.AppAbandonedFenceV1.
func (r *Runtime) abandonedReleaseWaits(v cluster.View, apps control.Apps, allocations []network.Allocation) (string, error) {
	a, _, known := apps.NetworkDNS(r.Identity.Public)
	if !known || !r.Engine().ClusterFeatures().Has(buildinfo.AppAbandonedFenceV1) {
		return "", nil
	}
	book, err := r.controlPolicy.NodeCleanups(v.State)
	if err != nil {
		return "", err
	}
	cleaned := r.controlPolicy.CleanedKey(v.State)
	for _, alloc := range allocations {
		fence, fenced := a.AddressRetirement(alloc)
		if !fenced {
			return "", nil
		}
		if _, err := a.ReleaseAbandoned(alloc, book.Revision, cleaned, time.Now().Unix()); err != nil {
			return fmt.Sprintf("the address %s of generation %d waits for the DNS of %s to close", alloc.Address, alloc.Generation, openConsumers(a, fence, cleaned)), nil
		}
	}
	return "", nil
}

// openConsumers names the servers still in the cluster whose DNS has not
// closed what fence waits for.
func openConsumers(a services.Authority, fence services.ReferenceRetirement, cleaned func([32]byte) bool) string {
	var out []string
	for _, need := range fence.Required {
		closed := slices.ContainsFunc(fence.Closures, func(p services.ReferenceClose) bool { return p.Consumer == need.Consumer })
		c, ok := a.ReferenceConsumer(need.Consumer)
		if ok && !closed && !cleaned(c.Local.Owner) && !slices.Contains(out, c.Local.Node) {
			out = append(out, c.Local.Node)
		}
	}
	if len(out) == 0 {
		return "its consumers"
	}
	return strings.Join(out, ", ")
}

// blockingOrphan is the left-behind address the next generation of the Task
// key has to wait for. A takeover that abandoned a generation of it (taken)
// needs the slot an earlier one set aside. Without one, the write fails only
// when both slots of an endpoint are full (room), which a generation left by
// an earlier deploy causes until it is released.
func blockingOrphan(rows []network.Allocation, key string, taken bool, room func(string) bool) (network.Allocation, bool) {
	for _, row := range rows {
		if strings.HasPrefix(row.Endpoint, key+"/") && (taken || !room(row.Endpoint)) {
			return row, true
		}
	}
	return network.Allocation{}, false
}

// orphanOf is the first of rows that belongs to the Task key.
func orphanOf(rows []network.Allocation, key string) (network.Allocation, bool) {
	for _, row := range rows {
		if strings.HasPrefix(row.Endpoint, key+"/") {
			return row, true
		}
	}
	return network.Allocation{}, false
}

func (r *Runtime) orphanAddressProof(ctx context.Context, key string, alloc network.Allocation, f services.ReferenceRetirement, native *Runtime) (services.AddressOwnerClose, error) {
	for _, owner := range r.physicalOwners() {
		if owner.workload == nil {
			continue
		}
		gone, err := owner.supersededGone(ctx, key, alloc.Generation)
		if err != nil || !gone {
			return services.AddressOwnerClose{}, errors.Join(err, reconcile.ErrPending)
		}
	}
	boot, err := services.NativeBootID()
	if err != nil {
		return services.AddressOwnerClose{}, err
	}
	proof := services.AddressOwnerClose{Cluster: r.controlPolicy.Cluster, Target: f.ID, Epoch: f.Epoch, Owner: native.Identity.Public, Boot: boot, At: time.Now().Unix(), Native: fmt.Sprintf("generation/%d", alloc.Generation), Fenced: true, Stopped: true}
	proof.Signature = ed25519.Sign(native.Identity.Private, services.AddressOwnerCloseBytes(proof))
	return proof, nil
}
