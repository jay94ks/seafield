// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

var (
	// TaskRestartPlanMethod needs Read in the tenant; the plan itself checks
	// the action's own permission.
	_ = define(api.TaskRestartPlanMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.TaskRestartPlanQuery) (api.TaskRestartPlanReply, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return api.TaskRestartPlanReply{}, code
		}
		action := q.Action
		if action == "" {
			action = "restart-task"
		}
		plan, err := s.Policy.PlanTaskControl(view.State, session, time.Now().Unix(), q.Tenant, q.Selection, action, s.Engine.ClusterFeatures().Has(buildinfo.AppKeptTaskStartV1))
		if errors.Is(err, access.ErrDenied) {
			return api.TaskRestartPlanReply{}, "denied"
		}
		if err != nil {
			taskControlRefusal(ctx, err, q.Tenant, q.Selection, action, session.User)
			return api.TaskRestartPlanReply{}, "unavailable"
		}
		return api.TaskRestartPlanReply{Plan: plan, ModuleEpoch: max(view.State.ModuleEpoch(), 1)}, "ok"
	})

	// TaskRestartStatusMethod needs Read in the tenant.
	_ = define(api.TaskRestartStatusMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.TaskRestartStatusQuery) (control.TaskRestartStatus, string) {
		apps, err := s.Policy.ReadApps(view.State)
		if err != nil {
			return control.TaskRestartStatus{}, "unavailable"
		}
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return control.TaskRestartStatus{}, code
		}
		scope := q.Selection.App
		if q.Selection.Standalone != "" {
			scope, _ = apps.StandaloneScope(q.Tenant, q.Selection.Standalone)
		}
		status := apps.TaskRestartStatus(q.Tenant, scope, q.Operation)
		if status == nil {
			return control.TaskRestartStatus{}, "unavailable"
		}
		if status.Control == nil || !status.Control.Terminal() {
			status.Waiting = s.restartWaiting(ctx, view, q.Tenant, scope, status.Plan.Container.Instance)
		}
		return *status, "ok"
	})
)

// PlanTaskRestart plans one restart or standalone control and checks that the
// plan is for the target asked for.
func (c Client) PlanTaskRestart(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.TaskRestartQuery) (api.TaskRestartPlanReply, error) {
	if tenant == "" || !q.Valid(true) {
		return api.TaskRestartPlanReply{}, sfcp.ErrAdmission
	}
	reply, err := call(ctx, c, peer, session, api.TaskRestartPlanMethod, api.TaskRestartPlanQuery{Tenant: tenant, TaskRestartQuery: q})
	if err != nil {
		return reply, err
	}
	v := reply.Plan
	if !v.Valid() || v.Tenant != tenant || (q.Selection.Standalone == "" && v.App != q.Selection.App || q.Selection.Standalone != "" && v.Container.Standalone != q.Selection.Standalone) || v.Container.Cluster != c.Cluster || q.Selection.Service != "" && v.Container.Service != q.Selection.Service || q.Selection.Instance != "" && v.Container.Instance != q.Selection.Instance || reply.ModuleEpoch == 0 {
		return api.TaskRestartPlanReply{}, sfcp.ErrFrame
	}
	return reply, nil
}

// TaskRestartStatus reads one accepted operation and checks that it is the
// one asked for.
func (c Client) TaskRestartStatus(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.TaskRestartQuery) (control.TaskRestartStatus, error) {
	if tenant == "" || !q.Valid(false) {
		return control.TaskRestartStatus{}, sfcp.ErrAdmission
	}
	v, err := call(ctx, c, peer, session, api.TaskRestartStatusMethod, api.TaskRestartStatusQuery{Tenant: tenant, TaskRestartQuery: q})
	if err != nil {
		return v, err
	}
	if v.Operation != q.Operation || !v.Plan.Valid() || v.Plan.Container.Cluster != c.Cluster || v.Plan.Tenant != tenant || (q.Selection.Standalone == "" && v.Plan.App != q.Selection.App || q.Selection.Standalone != "" && v.Plan.Container.Standalone != q.Selection.Standalone) {
		return control.TaskRestartStatus{}, sfcp.ErrFrame
	}
	return v, nil
}

// taskControlRefusal says, in the reply and in sfcd's log, why a restart or
// standalone control could not be planned: the check that refused it, or
// that the container target itself could not be read.
func taskControlRefusal(ctx context.Context, err error, tenant string, sel containerops.Selection, action, user string) {
	target := &api.RefusalTarget{Tenant: tenant, Kind: "app", Name: sel.App}
	if sel.Standalone != "" {
		target.Kind, target.Name = "standalone", sel.Standalone
	}
	r := containerTargetRefusal(err, tenant, sel)
	var why *control.TaskControlRefusal
	switch {
	case r != nil:
	case errors.As(err, &why):
		r = &api.Refusal{Code: why.Check, Reason: shortReason(action + ": " + why.Reason), Target: target}
		if why.Operation != "" {
			r.Wait = &api.RefusalWait{On: "op", ID: why.Operation}
		}
	default:
		r = &api.Refusal{Code: api.RefuseTaskControl, Reason: shortReason(action + ": " + err.Error()), Target: target}
	}
	logsub.Infof(logsub.Engine, "%s refused for %q: %s", action, user, r.Text())
	refuseBecause(ctx, *r)
}
