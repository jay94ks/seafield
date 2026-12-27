// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// A refusal leaves nothing in the cluster state, so the owner that was answered
// keeps the code until the stage has a result: a collect report that did not
// arrive is sent again, not turned into "unknown".

func (r *Runtime) rememberRefusal(cmd state.Command, code state.Code) {
	r.appRefusals.Store(state.Digest(cmd), code)
}

func (r *Runtime) refusalOf(cmd state.Command) (state.Code, bool) {
	code, ok := r.appRefusals.Load(state.Digest(cmd))
	if !ok {
		return 0, false
	}
	return code.(state.Code), true
}

func (r *Runtime) forgetRefusal(cmd *state.Command) {
	if cmd != nil {
		r.appRefusals.Delete(state.Digest(*cmd))
		r.appResends.Delete(state.Digest(*cmd))
	}
}

// resend is when the owner may next ask to send a command again.
type resend struct {
	next time.Time
	wait time.Duration
}

const (
	resendFirstWait = 5 * time.Second
	resendLastWait  = 5 * time.Minute
)

// resendDue reports whether the owner should ask to send the command of a
// stage left unknown once more: it holds no answer, the deploy is not paused and
// the command was never resent. A request that is not taken is made again
// after a growing wait.
func (r *Runtime) resendDue(e deployment.Execution, stage deployment.StageRecord) bool {
	switch e.Status() {
	case "Paused", "Closed":
		return false
	}
	if stage.Command == nil || stage.Replay != nil || stage.Journal.Pending == nil || stage.Journal.Pending.Phase != reconcile.RecoveryRequired {
		return false
	}
	digest := state.Digest(*stage.Command)
	last, _ := r.appResends.Load(digest)
	at, _ := last.(resend)
	if time.Now().Before(at.next) {
		return false
	}
	wait := min(max(at.wait*2, resendFirstWait), resendLastWait)
	r.appResends.Store(digest, resend{next: time.Now().Add(wait), wait: wait})
	return true
}

func (r *Runtime) reportRefusal(ctx context.Context, v cluster.View, app control.AppView, key string, code state.Code) error {
	report := r.newAppProgress(v, app, "collect", key, nil)
	report.Refused = &code
	return r.sendAppProgress(ctx, report)
}

// pruneRefusals drops the codes of commands that no stage or removal holds any
// more: their app was deleted or its deploy replaced before this node saw a
// result.
func (r *Runtime) pruneRefusals(apps control.Apps) {
	empty := true
	r.appRefusals.Range(func(any, any) bool { empty = false; return false })
	r.appResends.Range(func(any, any) bool { empty = false; return false })
	if empty {
		return
	}
	held := map[[32]byte]bool{}
	for _, app := range apps.Records() {
		if e, ok := apps.Execution(app.Tenant, app.App); ok {
			for _, step := range e.Steps() {
				if stage, _ := e.Stage(step.Key); stage.Command != nil {
					held[state.Digest(*stage.Command)] = true
				}
			}
		}
		inventory, ok := apps.Inventory(app.Tenant, app.App)
		if !ok {
			continue
		}
		retirement, ok := inventory.Retirement()
		if !ok {
			continue
		}
		for _, target := range retirement.Targets {
			for _, m := range []*deployment.Mutation{target.Drain, target.Proof, target.Delete} {
				if m != nil {
					held[state.Digest(m.Command)] = true
				}
			}
		}
	}
	r.keepRefusals(held)
}

func (r *Runtime) keepRefusals(held map[[32]byte]bool) {
	for _, kept := range []*sync.Map{&r.appRefusals, &r.appResends} {
		kept.Range(func(digest, _ any) bool {
			if !held[digest.([32]byte)] {
				kept.Delete(digest)
			}
			return true
		})
	}
}
