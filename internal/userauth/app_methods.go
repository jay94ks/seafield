// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

var (
	// AppsMethod needs Read in the tenant.
	_ = define(api.AppsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.TenantPageQuery) (api.AppsPage, string) {
		apps, err := s.Policy.Apps(view.State)
		if err != nil {
			return api.AppsPage{}, "unavailable"
		}
		c, code := s.authorize(view, session, q.Tenant, access.Read, false)
		if code != "ok" {
			return api.AppsPage{}, code
		}
		now := uint64(time.Now().Unix())
		items, next, err := apps.ObservedPage(c, session.User, q.Tenant, q.After, now)
		for i := 0; err == nil && i < len(items); i++ {
			if err = s.Policy.ObserveAppReplicaHealth(view.State, apps, &items[i], now); err == nil {
				s.Policy.ObserveAppCD(view.State, apps, c, &items[i], now)
			}
		}
		if err != nil {
			return api.AppsPage{}, "denied"
		}
		s.fillVolumeWaits(ctx, view, q.Tenant, items)
		return api.AppsPage{Items: items, Next: next, Revision: apps.Revision, RootRevision: view.State.Object(control.AppsKey).Revision, CatalogRevision: view.State.Object(control.CatalogKey).Revision}, "ok"
	})

	// AppOperationMethod needs Read in the tenant.
	_ = define(api.AppOperationMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.AppOperationQuery) (api.AppOperationReply, string) {
		apps, err := s.Policy.Apps(view.State)
		if err != nil {
			return api.AppOperationReply{}, "unavailable"
		}
		c, code := s.authorize(view, session, q.Tenant, access.Read, false)
		if code != "ok" {
			return api.AppOperationReply{}, code
		}
		op, err := apps.Operation(c, session.User, q.Tenant, q.AppOperationRequest)
		if err != nil {
			return api.AppOperationReply{}, "denied"
		}
		if op.Current && op.App != "" {
			op.Failures = append(op.Failures, s.appStepFailures(ctx, view, q.Tenant, op.App)...)
		}
		if len(op.Waiting) > 0 {
			op.Waiting = s.appWaitReasons(ctx, view, q.Tenant, op.App, op.Waiting)
			op.Waiting = append(op.Waiting, s.tunnelWaits(ctx, view, q.Tenant)...)
		}
		if s.ListenerWaits != nil && op.Current && op.App != "" && op.Operation != nil && op.Operation.Status != "Succeeded" {
			op.Waiting = append(op.Waiting, s.ListenerWaits(ctx, view, q.Tenant, op.App)...)
		}
		return api.AppOperationReply{Operation: op, RootRevision: view.State.Object(control.AppsKey).Revision}, "ok"
	})

	// AppDeleteMethod needs Deploy in the tenant (the dry run of delete-app).
	_ = define(api.AppDeleteMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppDeleteQuery) (control.AppDeleteView, string) {
		c, code := s.authorize(view, session, q.Tenant, access.Deploy, false)
		if code != "ok" {
			return control.AppDeleteView{}, code
		}
		out, err := s.Policy.AppDeleteView(view.State, c, session.User, q.Tenant, q.App)
		if err != nil {
			return control.AppDeleteView{}, "denied"
		}
		return out, "ok"
	})

	// AppUploadsMethod needs Read in the tenant.
	_ = define(api.AppUploadsMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.TenantPageQuery) (api.AppUploadsPage, string) {
		apps, err := s.Policy.Apps(view.State)
		if err != nil {
			return api.AppUploadsPage{}, "unavailable"
		}
		c, code := s.authorize(view, session, q.Tenant, access.Read, false)
		if code != "ok" {
			return api.AppUploadsPage{}, code
		}
		items, next, err := apps.Uploads(c, session.User, q.Tenant, q.After)
		if err != nil {
			return api.AppUploadsPage{}, "denied"
		}
		return api.AppUploadsPage{Items: items, Next: next, Revision: apps.Revision, RootRevision: view.State.Object(control.AppsKey).Revision, CatalogRevision: view.State.Object(control.CatalogKey).Revision}, "ok"
	})

	// AppPlanMethod needs Deploy in the tenant.
	_ = define(api.AppPlanMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppPlanQuery) (control.AppPlanPart, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Deploy, false); code != "ok" {
			return control.AppPlanPart{}, code
		}
		part, err := s.Policy.PlanAppWith(view.State, session, time.Now().Unix(), q.Tenant, q.Plan, s.appPlanOptions())
		if err != nil {
			return control.AppPlanPart{}, planRefusal(err)
		}
		return part, "ok"
	})

	// AppPlanStreamMethod has its own stream path (streamAppPlan); it needs
	// Deploy in the tenant (checked in execute).
	_ = defineRoute(api.AppPlanStreamMethod, false)
)

// appPlanOptions is this node's view of the cluster for a plan.
func (s Service) appPlanOptions() control.AppPlanOptions {
	return control.AppPlanOptions{Takeover: s.Engine.ClusterFeatures().Has(buildinfo.AppDeploymentTakeoverV1), IngressSharedRuntime: s.Engine.ClusterFeatures().Has(buildinfo.AppIngressSharedRuntimeV1), IngressRouteSet: s.Engine.ClusterFeatures().Has(buildinfo.AppIngressRouteSetV1), IngressLineClose: s.Engine.ClusterFeatures().Has(buildinfo.AppIngressLineCloseV1), IngressDomainPermit: s.Engine.ClusterFeatures().Has(buildinfo.AppIngressDomainPermitV1), MemoryBudget: s.Engine.ClusterFeatures().Has(buildinfo.AppWorkloadMemoryBudgetV1), IngressGatewayGrant: s.Engine.ClusterFeatures().Has(buildinfo.AppIngressGatewayGrantV1), NetworkRefOwnShare: s.Engine.ClusterFeatures().Has(buildinfo.AppNetworkRefOwnShareV1), GatewayStepNode: s.Engine.ClusterFeatures().Has(buildinfo.AppGatewayStepNodeV1), GatewayApproval: s.Engine.ClusterFeatures().Has(buildinfo.AppGatewayApprovalV1), GatewayBackendGrant: s.Engine.ClusterFeatures().Has(buildinfo.AppGatewayBackendGrantV1), ReplaceAll: s.Engine.ClusterFeatures().Has(buildinfo.AppReplaceAllV1), BindingNeeds: s.Engine.ClusterFeatures().Has(buildinfo.AppBindingNeedsV1), IngressDefaults: s.Engine.ClusterFeatures().Has(buildinfo.AppIngressDefaultsV1), SurgeInputs: s.Engine.ClusterFeatures().Has(buildinfo.AppSurgeInputsV1)}
}

// planRefusal is a plan error as a refusal: denied, conflict, or invalid
// with the plan's symbolic input code.
func planRefusal(err error) string {
	reply := appPlanErrorReply(err)
	// One line on the serving node, so a refusal is never silent there. The
	// code is symbolic; the error text itself can carry private input.
	logsub.Infof(logsub.Diag, "app plan refused: code=%s input=%s", reply.Code, reply.InputCode)
	if reply.InputCode != "" {
		if s := (deployment.Shortage{Resource: reply.Resource, Needed: reply.Needed, Free: reply.Free}); s.Known() {
			return refuseCapacity(reply.Code, reply.InputCode, s)
		}
		return refuse(reply.Code, reply.InputCode)
	}
	return reply.Code
}

// AppPage reads one page of a tenant's apps.
func (c Client) AppPage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.AppsPage, error) {
	return call(ctx, c, target, session, api.AppsMethod, api.TenantPageQuery{Tenant: tenant, After: after})
}

// AppDeletePreview reads what deleting tenant/app would do; it writes nothing.
func (c Client) AppDeletePreview(ctx context.Context, target sfcp.Peer, session access.Session, tenant, app string) (control.AppDeleteView, error) {
	return call(ctx, c, target, session, api.AppDeleteMethod, api.AppDeleteQuery{Tenant: tenant, App: app})
}

// AppUploadPage reads one page of a tenant's open app uploads.
func (c Client) AppUploadPage(ctx context.Context, target sfcp.Peer, session access.Session, tenant, after string) (api.AppUploadsPage, error) {
	return call(ctx, c, target, session, api.AppUploadsMethod, api.TenantPageQuery{Tenant: tenant, After: after})
}

// AppOperation reads one exact operation and checks that the answer is the
// one asked for.
func (c Client) AppOperation(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, request control.AppOperationRequest) (api.AppOperationReply, error) {
	reply, err := call(ctx, c, target, session, api.AppOperationMethod, api.AppOperationQuery{Tenant: tenant, AppOperationRequest: request})
	if err != nil {
		return reply, err
	}
	v := reply.Operation
	if v.Tenant != tenant || (request.Standalone == "" && v.App != request.App || request.Standalone != "" && v.Standalone != request.Standalone) || v.ID != request.ID || v.Found != (v.Operation != nil) || !v.Found && v.Current || v.Found && (v.Operation.ID != request.ID || v.Operation.Plan == ([32]byte{}) || v.Operation.Epoch == 0 || v.Operation.Submitter == "" || v.Deployment == "" || v.Revision == 0) {
		return api.AppOperationReply{}, sfcp.ErrAdmission
	}
	return reply, nil
}

// PlanApp plans one part of an app inline.
func (c Client) PlanApp(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, request control.AppPlanRequest) (control.AppPlanPart, error) {
	return call(ctx, c, target, session, api.AppPlanMethod, api.AppPlanQuery{Tenant: tenant, Plan: request})
}

// StreamAppPlan transfers a complete input and one frozen result. No candidate
// is published until all ordered frames, the digest, and stream EOF validate.
func (c Client) StreamAppPlan(ctx context.Context, target sfcp.Peer, session access.Session, tenant string, q control.AppPlanRequest) ([]byte, error) {
	if c.Verify(session) != nil || q.SourceEnvelope || q.Part != 0 || len(q.Document) == 0 || len(q.Document) > deployment.ArtifactMaxBytes {
		return nil, sfcp.ErrAdmission
	}
	document := q.Document
	if len(q.CheckerSources) != 0 {
		if q.PrepareSources || q.Move != nil {
			return nil, sfcp.ErrAdmission
		}
		var err error
		document, err = encodeAppSourceInput(document, q.CheckerSources, c.Cluster, tenant)
		if err != nil {
			return nil, err
		}
		defer clear(document)
		q.CheckerSources, q.SourceEnvelope = nil, true
	}
	q.Document = nil
	header := api.AppPlanStreamQuery{Tenant: tenant, Plan: q, Input: api.AppPlanInput{Length: len(document), Digest: sha256.Sum256(document)}}
	if !header.Valid() {
		return nil, sfcp.ErrAdmission
	}
	request, err := paramsRequest(api.AppPlanStreamMethod, header)
	if err != nil {
		return nil, err
	}
	body, err := requestBody(request)
	if err != nil {
		return nil, err
	}
	raw, _, err := c.planExchange(ctx, target, document, 1, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))}, nil
	})
	return raw, err
}

// paramsRequest is the wire request of m with p as Params.
func paramsRequest[P, R any](m api.Method[P, R], p P) (Request, error) {
	params, err := json.Marshal(p)
	return Request{Method: m.Name, Params: params}, err
}
