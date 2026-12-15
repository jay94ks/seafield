// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
)

// appFactsEvery is how often the leader checks whether every member has
// buildinfo.AppObservationFactsV1 and the activation is not yet committed.
const appFactsEvery = 10 * time.Second

// appFactsLoop commits the observation-facts activation once
// (control/app_facts.go). Only the leader sends it, and only when every member
// has the feature: the engine's cluster features are their intersection.
func (r *Runtime) appFactsLoop() {
	r.goLoop("app-facts", appFactsEvery, nil, loopRunFirst, func() { r.activateAppFacts() })
}

func (r *Runtime) activateAppFacts() {
	e := r.Engine()
	if e == nil || !e.IsLeader() || !e.ClusterFeatures().Has(buildinfo.AppObservationFactsV1) {
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
	defer cancel()
	v, err := e.Read(ctx, true)
	if err != nil || control.AppFactsActive(v.State) {
		return
	}
	report := control.AppFactsReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: e.ObservedNodeID(), Key: r.Identity.Public, Epoch: v.State.ModuleEpoch(), At: uint64(time.Now().Unix())}
	report.Signature = r.sign(control.AppFactsReportBytes(report))
	cmd, err := report.Command()
	if err != nil {
		return
	}
	committed, err := e.Submit(ctx, cmd)
	if err != nil || committed.Result.Code != state.Applied {
		return
	}
	logsub.Warnf(logsub.Diag, "app observation facts: activated at index %d", committed.Result.Index)
}

// readPolicy is the control policy for node-side permit reads: the granted
// gateway backend verdict (buildinfo.AppGatewayConsumerV1) applies as soon as
// every member has the feature. Replicated verdicts never use it.
func (r *Runtime) readPolicy() control.Policy {
	on, absent := false, false
	if e := r.Engine(); e != nil {
		on = e.ClusterFeatures().Has(buildinfo.AppGatewayConsumerV1)
		absent = e.ClusterFeatures().Has(buildinfo.AppFollowedAbsentV1)
	}
	return r.controlPolicy.ForReads(on).ForAbsentReads(absent)
}
