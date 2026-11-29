// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/moby/moby/client"
)

func nodeJournalActivity(keys []string, read func(string) (reconcile.Record, error), retainedData bool) (lifecycle.Activity, error) {
	var activity lifecycle.Activity
	for _, key := range keys {
		record, err := read(key)
		if err != nil {
			return activity, err
		}
		if record.State.Pending != nil || !retainedData && (record.State.Applied.Present || record.State.Desired.Present) {
			activity.Resources++
		}
		activity.Leases += uint32(len(record.Consumers))
	}
	return activity, nil
}

// nodeLocalActivity consumes the real owners' current journals/IO. It does not
// mutate Desired, rewrite IDs or delete cached/data-only Volume materialization.
// The caller serializes the module pass and holds the existing input/approval/
// provider lifetime barriers while taking and publishing a zero observation.
func (r *Runtime) nodeLocalActivity(ctx context.Context) (lifecycle.Activity, error) {
	activity, _, err := r.nodeLocalActivitySources(ctx)
	return activity, err
}

// nodeLocalActivitySources is nodeLocalActivity plus the names of the owners
// that still hold work, so a waiting isolation can say what it waits for.
func (r *Runtime) nodeLocalActivitySources(ctx context.Context) (activity lifecycle.Activity, sources []string, failed error) {
	note := func(name string, before lifecycle.Activity) {
		if activity != before {
			sources = append(sources, name)
		}
	}
	if !r.historicalOwner {
		before := activity
		for _, owner := range r.nativeOwners {
			next, err := owner.retainedOwnerActivity(ctx)
			if err != nil {
				return activity, sources, err
			}
			activity, err = activity.Add(next)
			if err != nil {
				return activity, sources, err
			}
		}
		note("native-owners", before)
	}
	add := func(name string) func(lifecycle.Activity, error) error {
		return func(next lifecycle.Activity, err error) error {
			if err != nil {
				return err
			}
			before := activity
			var mergeErr error
			activity, mergeErr = activity.Add(next)
			note(name, before)
			return mergeErr
		}
	}
	if r.network != nil {
		if err := add("network-journal")(nodeJournalActivity(r.network.Keys(), r.network.View, false)); err != nil {
			return activity, sources, err
		}
	}
	if r.workload != nil {
		if err := add("workload-journal")(nodeJournalActivity(r.workload.Keys(), r.workload.View, false)); err != nil {
			return activity, sources, err
		}
	}
	if r.nativeVolumes != nil {
		if err := add("volume-journal")(nodeJournalActivity(r.nativeVolumes.Keys(), r.nativeVolumes.View, true)); err != nil {
			return activity, sources, err
		}
	}
	if r.reports != nil {
		rows, err := r.reports.ScanBounded("volume/file/", 256, 32<<20)
		if err != nil {
			return activity, sources, err
		}
		for _, raw := range rows {
			row, err := schema.Decode[volumeFileOwner](raw)
			if err != nil || row.Schema != 1 {
				return activity, sources, errors.New("invalid original Volume file journal")
			}
			switch row.Phase {
			case "intent", "pinned", "applying", "completed":
				activity.Resources++
			case "returned":
			default:
				return activity, sources, errors.New("unknown original Volume file phase")
			}
		}
	}
	if r.volume.restores != nil {
		if err := add("volume-restores")(nodeJournalActivity(r.volume.restores.Keys(), r.volume.restores.Read, true)); err != nil {
			return activity, sources, err
		}
	}
	if r.vaultApprovals != nil {
		if err := add("vault-approvals")(nodeJournalActivity(r.vaultApprovals.Keys(), r.vaultApprovals.Read, true)); err != nil {
			return activity, sources, err
		}
	}
	if r.volume.backups != nil {
		if !r.volume.backups.mu.TryLock() {
			activity.Leases++
		} else {
			if r.volume.backups.closed {
				r.volume.backups.mu.Unlock()
				return activity, sources, errors.New("backup artifact owner is closed")
			}
			err := add("backup-artifacts")(nodeJournalActivity(r.volume.backups.journal.Keys(), r.volume.backups.journal.Read, true))
			r.volume.backups.mu.Unlock()
			if err != nil {
				return activity, sources, err
			}
		}
	}
	if r.activations != nil {
		if err := add("activations")(r.activations.Activity()); err != nil {
			return activity, sources, err
		}
	}
	if r.projections != nil {
		if err := add("projections")(r.projections.Activity()); err != nil {
			return activity, sources, err
		}
	}
	if r.checkers.sources != nil {
		if err := add("checker-sources")(r.checkers.sources.Activity()); err != nil {
			return activity, sources, err
		}
	}
	if owner := r.dnsOwner(); owner != nil {
		if err := add("dns")(owner.Activity()); err != nil {
			return activity, sources, err
		}
	}
	if r.ingress != nil {
		if err := add("ingress")(r.ingress.Activity()); err != nil {
			return activity, sources, err
		}
	}
	if r.tunnel != nil {
		if err := add("tunnel-journal")(nodeJournalActivity(r.tunnel.manager.Keys(), r.tunnel.manager.View, false)); err != nil {
			return activity, sources, err
		}
		if err := add("tunnel-io")(r.tunnel.activity()); err != nil {
			return activity, sources, err
		}
	}
	if active := r.deliverySourceActive.Load(); active < 0 {
		return activity, sources, errors.New("invalid active Git source count")
	} else if active > 0 {
		activity.CDJobs++
		sources = append(sources, "git-sources")
	}
	before := activity
	if !r.registry.mu.TryLock() {
		activity.Resources++
	} else {
		if r.registry.failed.Load() {
			r.registry.mu.Unlock()
			return activity, sources, errors.New("registry owner requires recovery")
		}
		activity.Resources += uint32(len(r.registry.sessions))
		for _, row := range r.registry.records {
			if row.Run != nil && (row.Phase != "closed" || !row.IOClosed || !row.PinReturned) {
				activity.Writers++
			}
		}
		r.registry.mu.Unlock()
	}
	note("registry", before)
	// These read-only SDK inventories also catch owner-labelled native objects
	// not represented by a terminal local journal. Error is unknown, not empty.
	if r.docker != nil {
		filters := client.Filters{}.Add("label", "org.sfc.owner="+r.docker.Owner)
		containers, err := r.docker.API.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
		if err != nil {
			return activity, sources, err
		}
		networks, err := r.docker.API.NetworkList(ctx, client.NetworkListOptions{Filters: filters})
		if err != nil {
			return activity, sources, err
		}
		activity.Resources += uint32(len(containers.Items) + len(networks.Items))
		if len(containers.Items) != 0 {
			sources = append(sources, fmt.Sprintf("engine-containers(%d)", len(containers.Items)))
		}
		if len(networks.Items) != 0 {
			sources = append(sources, fmt.Sprintf("engine-networks(%d)", len(networks.Items)))
		}
	}
	return activity, sources, nil
}

func (t *tunnelRuntime) activity() (lifecycle.Activity, error) {
	var activity lifecycle.Activity
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return activity, errTunnelPending
	}
	instances := make([]*tunnelInstance, 0, len(t.instances)+len(t.routes))
	for _, instance := range t.instances {
		instances = append(instances, instance)
	}
	for _, instance := range t.routes {
		instances = append(instances, instance)
	}
	t.mu.Unlock()
	for _, instance := range instances {
		if !instance.mu.TryLock() {
			activity.Flows++
			continue
		}
		if instance.plane != nil || instance.serving.Load() != nil || instance.routeReading.Load() {
			activity.Flows++
		}
		instance.mu.Unlock()
	}
	return activity, nil
}

func (r *Runtime) retainedOwnerActivity(ctx context.Context) (lifecycle.Activity, error) {
	if !r.inputLife.TryLock() {
		return lifecycle.Activity{Leases: 1}, nil
	}
	defer r.inputLife.Unlock()
	if !r.vaultApprovalLife.TryLock() {
		return lifecycle.Activity{Leases: 1}, nil
	}
	defer r.vaultApprovalLife.Unlock()
	if !r.life.TryLock() {
		return lifecycle.Activity{Leases: 1}, nil
	}
	defer r.life.Unlock()
	if r.closed {
		return lifecycle.Activity{}, errors.New("retained owner is closed")
	}
	return r.nodeLocalActivity(ctx)
}
