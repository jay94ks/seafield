// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

var errIngressTreeAuto = errors.New("ingress tree Auto sync not applied")

// reconcileIngressTreeAuto keeps every app's Auto records in the ingress
// tree in line with its settled ingress step (handoff 2.A). Only the leader
// sends, so two servers never race the same sync; the FSM derives the ops
// from the committed app record, so a lost or repeated report is harmless
// and a refused one (root moved, app moved on) is planned again next pass.
// One sync per pass: each moves the book root, so they are serial anyway,
// and its commit wakes the next pass.
func (r *Runtime) reconcileIngressTreeAuto(ctx context.Context, v cluster.View) error {
	if !r.Engine().IsLeader() {
		return nil
	}
	apps, err := r.controlPolicy.IngressAutoApps(v.State)
	if err != nil {
		return err
	}
	var failed error
	var plans []control.IngressAutoPlan
	for _, app := range apps {
		plan, err := r.controlPolicy.PlanIngressAuto(v.State, app[0], app[1], true)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if !plan.InSync {
			plans = append(plans, plan)
		}
	}
	// One report a pass; a refused one does not hold the other apps.
	id := func(i int) (string, string) {
		return plans[i].Tenant + "/" + plans[i].App, fmt.Sprint(plans[i].AppRevision)
	}
	for _, i := range r.ingressAutoReports.order(len(plans), id) {
		plan := plans[i]
		report := control.IngressTreeAutoReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Owner: r.Identity.Public, Tenant: plan.Tenant, App: plan.App, AppRevision: plan.AppRevision, Expected: v.State.Object(control.IngressTreeKey).Revision, Epoch: v.State.ModuleEpoch(), At: uint64(time.Now().Unix())}
		report.Signature = r.sign(control.IngressTreeAutoReportBytes(report))
		_, err = r.report(ctx, "ingress-tree-auto-report", report, errIngressTreeAuto)
		key, mark := id(i)
		r.ingressAutoReports.sent(key, mark, err)
		return errors.Join(failed, err)
	}
	return failed
}
