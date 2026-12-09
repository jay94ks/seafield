// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// A deploy op is applied once sfcd takes begin-app; the app operation it
// starts then runs (Applying, Verifying) and settles (Succeeded, Failed).
// The watcher reads the app of each pending deploy every round and tells
// "배포 완료" or "배포 실패" only then (qa4: a modify stuck Applying was
// told as deployed and listed as done).

const (
	rolloutApplying   = "applying"
	rolloutSucceeded  = "succeeded"
	rolloutFailed     = "failed"
	rolloutSuperseded = "superseded"
	rolloutGone       = "gone"
	rolloutUnknown    = "unknown"
	rolloutGiveUp     = 7 * 24 * time.Hour
)

// rolloutOf maps the app's operation to a rollout state for upload.
func rolloutOf(cur sfc.AppView, found bool, upload string) (state, status string) {
	op := cur.Operation
	switch {
	case !found || cur.Retiring:
		return rolloutGone, ""
	case op.ID != upload:
		return rolloutSuperseded, op.Status
	case op.Failed || strings.EqualFold(op.Status, "Failed"):
		return rolloutFailed, op.Status
	case strings.EqualFold(op.Status, "Succeeded") || strings.EqualFold(op.Status, "Closed"):
		return rolloutSucceeded, op.Status
	}
	return rolloutApplying, op.Status
}

// rolloutPoll settles the pending deploys as the watcher's session.
func (s *Server) rolloutPoll(ctx context.Context, ws *webSession) {
	rows, err := s.opt.Store.ListPendingRollouts()
	if err != nil {
		s.log.Error("deploy rollouts", "err", err)
		return
	}
	now := s.now()
	for _, p := range rows {
		var cur sfc.AppView
		var found bool
		err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
			var err error
			cur, found, err = s.appState(ctx, c, p.Tenant, p.App)
			return err
		})
		state, status := rolloutApplying, ""
		switch {
		case err == nil:
			state, status = rolloutOf(cur, found, p.Upload)
		case now.Sub(p.Since) >= rolloutGiveUp:
			state = rolloutUnknown
		default:
			continue
		}
		s.rolloutSettle(p, state, status, now)
	}
}

// rolloutSettle records what was read on the op, and on a settled state
// tells its user and drops the index row.
func (s *Server) rolloutSettle(p *store.PendingRollout, state, status string, now time.Time) {
	o, err := s.opt.Store.GetOp(p.User, p.Op)
	if err != nil || o.Deploy == nil || o.Deploy.Rollout == nil {
		_ = s.opt.Store.DeletePendingRollout(p.User, p.Op)
		return
	}
	r := o.Deploy.Rollout
	if state == rolloutApplying && now.Sub(p.Since) >= rolloutGiveUp {
		state = rolloutUnknown
	}
	if r.State == state && r.Status == status && state == rolloutApplying {
		return
	}
	r.State, r.Status, r.CheckedAt = state, status, now
	if err := s.opt.Store.UpdateOp(o); err != nil {
		s.log.Error("deploy rollout", "err", err, "op", o.ID)
		return
	}
	if state == rolloutApplying {
		return
	}
	link := "/ops/" + o.ID
	switch state {
	case rolloutSucceeded:
		s.notify(&store.Notification{User: o.User, Kind: NotifyDeployDone, Tenant: o.Tenant,
			Text: notice("deploy-done", map[string]string{"target": o.Target}), Link: link})
	case rolloutFailed:
		s.notify(&store.Notification{User: o.User, Kind: NotifyDeployFailed, Severity: "error", Tenant: o.Tenant,
			Text: notice("deploy-failed", map[string]string{"target": o.Target, "status": status}), Link: link})
	}
	if err := s.opt.Store.DeletePendingRollout(p.User, p.Op); err != nil {
		s.log.Error("deploy rollout", "err", err, "op", o.ID)
	}
}
