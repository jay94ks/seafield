// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ContainerObserveMethod needs Read in the tenant.
var _ = define(api.ContainerObserveMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ContainerObserveQuery) (api.ContainerObserveReply, string) {
	if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
		return api.ContainerObserveReply{}, code
	}
	if s.ContainerObserver == nil {
		return api.ContainerObserveReply{}, "unavailable"
	}
	target, err := s.Policy.ContainerTarget(view.State, session, time.Now().Unix(), q.Tenant, q.Query)
	if err != nil {
		if errors.Is(err, containerops.ErrTarget) {
			if why := containerTargetRefusal(err, q.Tenant, q.Query.Selection); why != nil {
				refuseBecause(ctx, *why)
			}
			return api.ContainerObserveReply{}, "unavailable"
		}
		return api.ContainerObserveReply{}, "denied"
	}
	result, err := s.ContainerObserver(ctx, control.ContainerRead{Session: session, Target: target, Query: q.Query})
	if err != nil {
		refuseBecause(ctx, ownerUnreachable(target, q, "the server that runs this container could not be asked: "+readFailureKind(err)))
		return api.ContainerObserveReply{}, "unavailable"
	}
	if err = result.Validate(q.Query, target); err != nil {
		refuseBecause(ctx, ownerUnreachable(target, q, "the server's answer does not match this container"))
		return api.ContainerObserveReply{}, "unavailable"
	}
	latest, err := s.Engine.Read(ctx, true)
	if err != nil || latest.Local {
		why := "this server cannot reach the cluster leader to confirm the read"
		if err != nil {
			why += ": " + readFailureKind(err)
		}
		refuseBecause(ctx, api.Refusal{Code: api.RefuseOwnerUnreachable, Reason: shortReason(why), Wait: &api.RefusalWait{On: "leader"}})
		return api.ContainerObserveReply{}, "unavailable"
	}
	current, err := s.Policy.ContainerTarget(latest.State, session, time.Now().Unix(), q.Tenant, q.Query)
	if err != nil || !current.Matches(target) || result.Validate(q.Query, current) != nil {
		return api.ContainerObserveReply{}, "denied"
	}
	if result.LogCode != "" {
		return api.ContainerObserveReply{}, refuse("invalid", result.LogCode)
	}
	if result.DetailCode != "" {
		return api.ContainerObserveReply{}, refuse("invalid", result.DetailCode)
	}
	return api.ContainerObserveReply{Container: result, RootRevision: latest.State.Object(control.CatalogKey).Revision, ViewIndex: latest.State.Index()}, "ok"
})

// InspectContainer collects one immutable bounded snapshot; an interrupted or
// inconsistent assembly never returns partial detail as a complete result.
func (c Client) InspectContainer(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q containerops.Query) (api.ContainerObserveReply, error) {
	assembly, err := containerops.NewDetailAssembly(q)
	if err != nil {
		return api.ContainerObserveReply{}, err
	}
	defer assembly.Destroy()
	var reply api.ContainerObserveReply
	for {
		reply, err = c.ObserveContainer(ctx, peer, session, tenant, q)
		if err != nil {
			return api.ContainerObserveReply{}, err
		}
		if assembly.Accept(q, reply.Container) != nil {
			return api.ContainerObserveReply{}, sfcp.ErrFrame
		}
		var more bool
		q, more = assembly.Next()
		if !more {
			break
		}
	}
	result, err := assembly.Result()
	if err != nil {
		return api.ContainerObserveReply{}, sfcp.ErrFrame
	}
	reply.Container = result
	return reply, nil
}

func (c Client) ObserveContainer(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q containerops.Query) (api.ContainerObserveReply, error) {
	if tenant == "" || q.Validate() != nil {
		return api.ContainerObserveReply{}, sfcp.ErrAdmission
	}
	reply, err := call(ctx, c, peer, session, api.ContainerObserveMethod, api.ContainerObserveQuery{Tenant: tenant, Query: q})
	if err != nil {
		return reply, err
	}
	r := reply.Container
	if reply.ViewIndex == 0 || r.Target.Cluster != c.Cluster || r.Target.Tenant != tenant || !q.Selection.Matches(r.Target) || r.Validate(q, r.Target) != nil {
		return api.ContainerObserveReply{}, sfcp.ErrFrame
	}
	return reply, nil
}

// ownerUnreachable explains a container read that reached no usable answer
// from the container's server, naming that server.
func ownerUnreachable(target containerops.Target, q api.ContainerObserveQuery, why string) api.Refusal {
	kind, name := "app", q.Query.Selection.App
	if q.Query.Selection.Standalone != "" {
		kind, name = "standalone", q.Query.Selection.Standalone
	}
	return api.Refusal{Code: api.RefuseOwnerUnreachable, Reason: shortReason("server " + target.Node + ": " + why), Target: &api.RefusalTarget{Tenant: q.Tenant, Kind: kind, Name: name}}
}

// readFailureKind names a read failure without its text: a transport error
// can carry cluster-internal addresses a tenant user must not see.
func readFailureKind(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, sfcp.ErrAdmission):
		return "refused by that server"
	case errors.Is(err, sfcp.ErrFrame):
		return "malformed answer"
	}
	return "transport error"
}
