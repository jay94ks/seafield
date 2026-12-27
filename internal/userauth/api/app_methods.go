// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// R09 bundle 5a: apps, app-operation, app-uploads, app-plan and
// app-plan-stream (devel/refactor/09-request-reply-union.md).

// AppsPage is one page of a tenant's apps with their observed health and CD.
// Revision is the apps book's own revision, RootRevision the committed apps
// object's and CatalogRevision the catalog's; a reader joining pages requires
// all three to stay the same.
type AppsPage struct {
	Items           []control.AppView
	Next            string `json:",omitempty"`
	Revision        uint64
	RootRevision    uint64
	CatalogRevision uint64
}

// AppUploadsPage is one page of a tenant's open app uploads.
type AppUploadsPage struct {
	Items           []control.AppUploadView
	Next            string `json:",omitempty"`
	Revision        uint64
	RootRevision    uint64
	CatalogRevision uint64
}

// AppOperationQuery selects one exact app or standalone operation.
type AppOperationQuery struct {
	Tenant string
	control.AppOperationRequest
}

func (q AppOperationQuery) Valid() bool { return q.Tenant != "" && q.ID != "" }

// AppOperationReply is the exact operation and the apps object's revision
// it was read at.
type AppOperationReply struct {
	Operation    control.AppOperationView
	RootRevision uint64
}

// AppPlanQuery plans one part of an app (or standalone) inline.
type AppPlanQuery struct {
	Tenant string
	Plan   control.AppPlanRequest
}

func (q AppPlanQuery) Valid() bool { return q.Tenant != "" }

// AppPlanStreamQuery is the header of a streamed plan: the request without
// its document, and the length and digest of the input frames that follow
// "continue". Each reply after the input carries one control.AppPlanPart.
type AppPlanStreamQuery struct {
	Tenant string
	Plan   control.AppPlanRequest
	Input  AppPlanInput
}

func (q AppPlanStreamQuery) Valid() bool {
	p := q.Plan
	return q.Tenant != "" && q.Input.ValidSources(p.SourceEnvelope) && p.Document == nil && p.Part == 0 &&
		!(p.SourceEnvelope && (len(p.CheckerSources) != 0 || p.PrepareSources || p.Move != nil))
}

// AppsMethod needs Read in the tenant.
var AppsMethod = Method[TenantPageQuery, AppsPage]{Name: "apps"}

// AppOperationMethod needs Read in the tenant.
var AppOperationMethod = Method[AppOperationQuery, AppOperationReply]{Name: "app-operation"}

// AppDeleteQuery asks what deleting one app would do.
type AppDeleteQuery struct{ Tenant, App string }

func (q AppDeleteQuery) Valid() bool { return q.Tenant != "" && q.App != "" }

// AppDeleteMethod needs Deploy in the tenant; it reads, it never writes.
var AppDeleteMethod = Method[AppDeleteQuery, control.AppDeleteView]{Name: "app-delete"}

// AppUploadsMethod needs Read in the tenant.
var AppUploadsMethod = Method[TenantPageQuery, AppUploadsPage]{Name: "app-uploads"}

// AppPlanMethod needs Deploy in the tenant.
var AppPlanMethod = Method[AppPlanQuery, control.AppPlanPart]{Name: "app-plan"}

// AppPlanStreamMethod has its own stream path (streamAppPlan); it needs
// Deploy in the tenant (checked in execute).
var AppPlanStreamMethod = Method[AppPlanStreamQuery, control.AppPlanPart]{Name: "app-plan-stream"}

// NodePauseStatusQuery names a paused node.
type NodePauseStatusQuery struct{ Node string }

func (q NodePauseStatusQuery) Valid() bool { return q.Node != "" }

// NodePauseStatusMethod needs ManageCluster.
var NodePauseStatusMethod = Method[NodePauseStatusQuery, control.PauseStatus]{Name: "node-pause-status"}
