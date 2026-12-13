// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/observability"
)

// The leader removes the deleted blob parts the control books left in the
// state (control/tombstone_purge.go). One batch (control.TombstonePurgeBatch
// part tombstones in key order, once TombstonePurgeBetween are present) is submitted and applied before the next, at
// most one per tombstonePurgeEvery, so a follower that is behind is not pushed
// further. When none is left it looks again every tombstonePurgeIdle (the
// books leave a few per rewrite). Only the leader sends; a new leader starts
// from the committed state, and a batch that races another changes nothing.
const (
	tombstonePurgeEvery = 2 * time.Second
	tombstonePurgeIdle  = time.Minute
)

type tombstonePurgeRun struct {
	batches, keys int
	started       time.Time
	next          time.Time
	// index is the Raft index of the last batch; the next one waits until
	// every live member has reported it applied.
	index uint64
}

func (r *Runtime) tombstonePurgeLoop() {
	var run tombstonePurgeRun
	r.goLoop("tombstone-purge", tombstonePurgeEvery, nil, loopRunFirst, func() {
		r.purgeTombstones(&run)
	})
}

func (r *Runtime) purgeTombstones(run *tombstonePurgeRun) {
	e := r.Engine()
	if e == nil || !e.IsLeader() || !e.ClusterFeatures().Has(buildinfo.StateTombstonePurgeV1) {
		*run = tombstonePurgeRun{}
		return
	}
	now := time.Now()
	if now.Before(run.next) {
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
	defer cancel()
	v, err := e.Read(ctx, true)
	if err != nil {
		return
	}
	if run.index != 0 {
		if waiting := r.purgeLagging(ctx, v, run.index); len(waiting) != 0 {
			return
		}
	}
	keys := control.PurgeBatch(v.State)
	if len(keys) == 0 {
		if run.batches > 0 {
			logsub.Warnf(logsub.Diag, "tombstone purge: removed %d part tombstones in %d batches over %s", run.keys, run.batches, now.Sub(run.started).Round(time.Second))
		}
		*run = tombstonePurgeRun{next: now.Add(tombstonePurgeIdle)}
		return
	}
	report := control.TombstonePurgeReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: e.ObservedNodeID(), Key: r.Identity.Public, RootRevision: control.TombstonePurgeRevision(v.State), Epoch: v.State.ModuleEpoch(), At: uint64(now.Unix())}
	report.Signature = r.sign(control.TombstonePurgeReportBytes(report))
	cmd, err := report.Command()
	if err != nil {
		return
	}
	committed, err := e.Submit(ctx, cmd)
	if err != nil || committed.Result.Code != state.Applied {
		// Another change of the root, or a leader change: look again later.
		run.next = now.Add(tombstonePurgeIdle)
		return
	}
	if run.batches == 0 {
		run.started = now
	}
	run.index = committed.RaftIndex
	run.batches++
	run.keys += len(keys)
}

// purgeLagging names the members that have not yet reported index applied.
// A batch costs a member far more than the leader's commit shows (a node with a
// large state applied one in seconds), so the next one waits for them. A member
// whose report is not fresh counts as down by the same rule the status page
// uses and never holds the purge, and neither does one that never reported.
func (r *Runtime) purgeLagging(ctx context.Context, v cluster.View, index uint64) []string {
	d, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return []string{"members"}
	}
	reports, err := r.storedNodeObservations(ctx, v)
	if err != nil {
		return []string{"reports"}
	}
	var members []string
	for _, entry := range d.Entries {
		if _, gone := d.GonePhase(entry.Peer.ID); !gone {
			members = append(members, entry.Peer.ID)
		}
	}
	return laggingMembers(members, reports, r.Engine().ObservedNodeID(), index, uint64(time.Now().UnixMilli()))
}

func laggingMembers(members []string, reports []observability.Report, self string, index, now uint64) []string {
	latest := map[string]observability.Report{}
	for _, report := range reports {
		if report.Consensus == nil {
			continue
		}
		if old, ok := latest[report.Node]; !ok || old.At < report.At {
			latest[report.Node] = report
		}
	}
	var waiting []string
	for _, node := range members {
		report, ok := latest[node]
		if node == self || !ok || !observability.Fresh(report.At, now) {
			continue
		}
		if report.Consensus.AppliedIndex < index {
			waiting = append(waiting, node)
		}
	}
	return waiting
}
