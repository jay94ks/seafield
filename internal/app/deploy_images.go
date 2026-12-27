// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/logsub"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A deploy whose tasks name image tags resolves each tag once, on the leader,
// before those tasks are prepared, and records the digests in the deploy
// (Execution.ResolveImages); every container the deploy creates uses them.

const deployImageTimeout = 30 * time.Second

// deployImageGiveUp is how long this leader keeps trying a tag it cannot ask
// about before it records the tag as not resolved, so that no deploy waits
// for its tags without end.
const deployImageGiveUp = 10 * time.Minute

// deployImageStall is, per deploy waiting for its tags, when they first could
// not be asked and when this server last tried.
type deployImageStall struct {
	mu    sync.Mutex
	waits map[string]deployImageWait
}

type deployImageWait struct{ failing, tried time.Time }

// next forgets the deploys that no longer wait and picks the one whose last try
// is oldest: there is one image job, and a registry that never answers keeps it
// for the whole of a try.
func (s *deployImageStall) next(waiting []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for op := range s.waits {
		if !slices.Contains(waiting, op) {
			delete(s.waits, op)
		}
	}
	pick := ""
	for _, op := range waiting {
		if pick == "" || s.waits[op].tried.Before(s.waits[pick].tried) {
			pick = op
		}
	}
	return pick
}

func (s *deployImageStall) set(op string, change func(*deployImageWait)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waits == nil {
		s.waits = map[string]deployImageWait{}
	}
	w := s.waits[op]
	change(&w)
	s.waits[op] = w
}

// giveUp reports whether op has waited deployImageGiveUp, noting its first
// failure.
func (s *deployImageStall) giveUp(op string, now time.Time, err error) (give bool) {
	s.set(op, func(w *deployImageWait) {
		if w.failing.IsZero() {
			w.failing = now
			logsub.Warnf(logsub.Registry, "deploy %s: image tags cannot be resolved, trying for %s: %v", op, deployImageGiveUp, err)
		}
		give = now.Sub(w.failing) >= deployImageGiveUp
	})
	return give
}

// resolved notes that op's tags could be asked again.
func (s *deployImageStall) resolved(op string) (stalled bool) {
	s.set(op, func(w *deployImageWait) {
		stalled = !w.failing.IsZero()
		w.failing = time.Time{}
	})
	return stalled
}

// waitingDeploy is a deploy whose tags this leader still has to record.
type waitingDeploy struct {
	app control.AppView
	e   deployment.Execution
}

// resolveDeployImages starts the resolution of one waiting deploy's tags
// unless one is already running on this server.
func (r *Runtime) resolveDeployImages(waiting []waitingDeploy) {
	ops := make([]string, len(waiting))
	for i, w := range waiting {
		ops[i] = w.app.Operation.ID
	}
	pick := r.deployImageStall.next(ops)
	i := slices.Index(ops, pick)
	if i < 0 {
		return
	}
	app, tags := waiting[i].app, waiting[i].e.TagImages()
	r.startJob(&r.deployImageJob, app.Operation.ID, func(op string) {
		r.deployImageStall.set(op, func(w *deployImageWait) { w.tried = time.Now() })
		ctx, cancel := context.WithTimeout(r.ctx, deployImageTimeout*time.Duration(len(tags)))
		defer cancel()
		images, err := r.deployImageResolutions(ctx, app, op, tags)
		if err != nil {
			if r.ctx.Err() != nil || !r.deployImageStall.giveUp(op, time.Now(), err) {
				return
			}
			code := "UNREACHABLE"
			if errors.Is(err, access.ErrDenied) {
				code = "DENIED"
			}
			logsub.Warnf(logsub.Registry, "deploy %s/%s: image tags recorded as %s after %s: %v", app.Tenant, app.App, code, deployImageGiveUp, err)
			images = nil
			for _, ref := range tags {
				images = append(images, deployment.ImageResolution{Ref: ref, Code: code})
			}
		} else if r.deployImageStall.resolved(op) {
			logsub.Infof(logsub.Registry, "deploy %s/%s: image tags resolved", app.Tenant, app.App)
		}
		// A registry that never answers uses up the whole of ctx, and what
		// was found must still be recorded.
		ctx, cancel = context.WithTimeout(r.ctx, deployImageTimeout)
		defer cancel()
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			logsub.Warnf(logsub.Registry, "deploy %s/%s: image tag resolutions not recorded: %v", app.Tenant, app.App, err)
			return
		}
		latest, ok := r.appView(v, app.Tenant, app.App)
		if !ok || latest.Operation.ID != op {
			return
		}
		report := r.newAppProgress(v, latest, "resolve-images", "", nil)
		report.Images = images
		report.IngressShared = r.Engine().ClusterFeatures().Has(buildinfo.AppIngressSharedRuntimeV1)
		report.RouteSet = r.Engine().ClusterFeatures().Has(buildinfo.AppIngressRouteSetV1)
		report.ServiceSet = report.RouteSet && r.Engine().ClusterFeatures().Has(buildinfo.AppIngressServiceSetV1)
		report.ReplicaSet = report.ServiceSet && r.Engine().ClusterFeatures().Has(buildinfo.AppIngressReplicaSetV1)
		report.LineClose = r.Engine().ClusterFeatures().Has(buildinfo.AppIngressLineCloseV1)
		report.PauseWait = r.Engine().ClusterFeatures().Has(buildinfo.AppPauseWaitV1)
		report.HoldPlan = r.Engine().ClusterFeatures().Has(buildinfo.AppTagHoldPlanV1)
		report.HeldReplan = r.Engine().ClusterFeatures().Has(buildinfo.AppHeldReplanV1)
		report.FailedBase = r.Engine().ClusterFeatures().Has(buildinfo.AppFailedBaseV1)
		report.BindingNeeds = r.Engine().ClusterFeatures().Has(buildinfo.AppBindingNeedsV1)
		if err = r.sendAppProgress(ctx, report); err != nil {
			logsub.Warnf(logsub.Registry, "deploy %s/%s: image tag resolutions not recorded: %v", app.Tenant, app.App, err)
		}
	})
}

var errDeployImageRetry = errors.New("image resolve was cancelled")

func (r *Runtime) deployImageResolutions(ctx context.Context, app control.AppView, op string, tags []string) ([]deployment.ImageResolution, error) {
	out := make([]deployment.ImageResolution, 0, len(tags))
	for _, ref := range tags {
		v, err := r.Engine().Read(ctx, false)
		if err != nil {
			return nil, err
		}
		read, err := r.controlPolicy.PlanDeployImageResolve(v.State, time.Now().Unix(), app.Tenant, control.ImageResolveDeploy{App: app.App, Operation: op}, control.ImageResolveQuery{Ref: ref}, r.Identity.Public)
		if err != nil {
			return nil, err
		}
		got := deployment.ImageResolution{Ref: ref}
		code := read.Target.Code
		if code == "" {
			result, err := r.resolveImage(ctx, read)
			switch {
			case err != nil:
				code = "UNAVAILABLE" // the reader could not be asked
			case result.Code == "OK" && result.Image != nil:
				got.Digest = result.Image.Pinned
			default:
				code = result.Code
			}
		}
		if got.Digest == "" {
			if got.Code = deployment.ResolutionCode(code); got.Code == "" {
				return nil, errDeployImageRetry
			}
		}
		out = append(out, got)
	}
	return out, nil
}

// appView is app's current view in v.
func (r *Runtime) appView(v cluster.View, tenant, app string) (control.AppView, bool) {
	apps, err := r.controlPolicy.ReadApps(v.State)
	if err != nil {
		return control.AppView{}, false
	}
	for _, a := range apps.Records() {
		if a.Tenant == tenant && a.App == app {
			return a, true
		}
	}
	return control.AppView{}, false
}
