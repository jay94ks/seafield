// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

var errIngressRoutableAdvance = errors.New("ingress routable advance not applied")

// reconcileIngressRoutableAdvance moves untagged ingress Routables to a
// newer latest once every member has it (X22). Only the leader sends; the
// FSM checks each move again, so a lost or repeated report is harmless.
// The step wakes on peer contact (a member's features come with its
// handshake) and on the tree book. Records whose Config cannot follow stay
// on their tag; PlanIngressRoutables names them for readers.
func (r *Runtime) reconcileIngressRoutableAdvance(ctx context.Context, v cluster.View) error {
	if !r.Engine().IsLeader() {
		return nil
	}
	plan, err := r.controlPolicy.PlanIngressRoutables(v.State, r.Engine().ClusterFeatures())
	if err != nil || len(plan.Advances) == 0 {
		return err
	}
	report := control.IngressRoutableAdvanceReport{Schema: 1, Type: control.IngressRoutableAdvanceAction, Cluster: r.controlPolicy.Cluster, Owner: r.Identity.Public, Advances: plan.Advances, Expected: v.State.Object(control.IngressTreeKey).Revision, Epoch: v.State.ModuleEpoch(), At: uint64(time.Now().Unix())}
	report.Signature = r.sign(control.IngressRoutableAdvanceReportBytes(report))
	_, err = r.report(ctx, "ingress-routable-advance-report", report, errIngressRoutableAdvance)
	return err
}
