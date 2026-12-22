// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// sealReportNeeded reports whether the committed state lacks the node's seal
// public key (published says whether it holds one): the node has not published
// one, or published another (after a re-key).
func sealReportNeeded(published, seal [32]byte, ok bool) bool {
	return !ok || published != seal
}

// advanceSealKey publishes this node's seal public key (a signed report on its
// own object, control/node-seals, so it never takes part in the members
// object's CAS) once, and again whenever it changes. It sends only while every
// node announces MemberNodeSealV1: a build without it cannot apply the report.
// Only a full member may report. A refused report is logged once per change,
// with the key's fingerprint and never its bytes; the member loop backs off and
// asks again.
func (r *Runtime) advanceSealKey(ctx context.Context, view cluster.View, d membership.Directory) error {
	if r.historicalOwner || r.installation == nil || r.reports == nil || r.Identity == nil {
		return nil
	}
	if !r.Engine().ClusterFeatures().Has(buildinfo.MemberNodeSealV1) || !d.MemberKey(r.Identity.Public) {
		return nil
	}
	key, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return fmt.Errorf("seal key: %w", err)
	}
	seal := key.Public()
	published, ok := r.controlPolicy.NodeSealKey(view.State, r.Identity.Public)
	if !sealReportNeeded(published, seal, ok) {
		logsub.ClearChanged(logsub.Engine, "seal-key-report")
		return nil
	}
	err = r.reportSealKey(ctx, view, seal)
	if err != nil {
		logsub.Changed(logsub.Engine, "seal-key-report", "this node's seal key %s is not published: %v", nodeseal.Fingerprint(seal), err)
		return err
	}
	logsub.ClearChanged(logsub.Engine, "seal-key-report")
	return nil
}

func (r *Runtime) reportSealKey(ctx context.Context, view cluster.View, seal [32]byte) error {
	report := control.NodeSealReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Reporter: r.Identity.Public, RootRevision: view.State.Object(control.NodeSealsKey).Revision, Epoch: view.State.ModuleEpoch(), At: uint64(time.Now().Unix()), Seal: seal}
	report.Signature = ed25519.Sign(r.Identity.Private, control.NodeSealBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	reply, err := r.appCall(ctx, "node-seal-report", raw)
	if err != nil {
		return err
	}
	if reply.Committed == nil {
		return sfcp.ErrAdmission
	}
	switch reply.Committed.Result.Code {
	case state.Applied:
		return nil
	case state.NotMet:
		return nil // already published: another report of the same key won
	}
	return fmt.Errorf("the seal key report was not applied (code %d); asking again", reply.Committed.Result.Code)
}
