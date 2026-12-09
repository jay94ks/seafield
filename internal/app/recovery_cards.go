// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// recoveryReport signs r as this voter on the current state and commits it
// (recovery-report). It returns the committed result code; ConditionFailed
// means the card or the request moved first.
func (r *Runtime) recoveryReport(ctx context.Context, report control.RecoveryReport) (state.Code, error) {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return 0, sfcp.ErrAdmission
	}
	self := r.commandIdentity()
	report.Schema, report.Cluster, report.Reporter = 1, r.controlPolicy.Cluster, self.Public
	report.Epoch, report.RootRevision, report.At = view.State.ModuleEpoch(), view.State.Object(control.CatalogKey).Revision, time.Now().Unix()
	report.Signature = ed25519.Sign(self.Private, control.RecoveryReportBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return 0, err
	}
	reply, err := r.appCall(ctx, "recovery-report", raw)
	if err != nil {
		return 0, err
	}
	if reply.Committed == nil {
		return 0, sfcp.ErrAdmission
	}
	return reply.Committed.Result.Code, nil
}
