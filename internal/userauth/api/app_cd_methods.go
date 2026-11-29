// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/deployment"
)

// R09 bundle 5b: the app CD reads, app source and revisions, the CD toggle
// plan and the standalone reads (devel/refactor/09-request-reply-union.md).

// AppCDFieldQuery reads one overridable field of an app's CD source; Part
// and Digest page its values.
type AppCDFieldQuery struct {
	Tenant string
	Field  control.AppCDFieldRequest
}

func (q AppCDFieldQuery) Valid() bool {
	f := q.Field
	return q.Tenant != "" && (control.AppCDReadRequest{App: f.App, Part: f.Part, Digest: f.Digest}).Valid(false) && deployment.AllowedAppOverride(f.Path)
}

// AppCDHistoryQuery reads one page of an app's CD history.
type AppCDHistoryQuery struct {
	Tenant string
	App    string
	After  string `json:",omitempty"`
}

func (q AppCDHistoryQuery) Valid() bool {
	return q.Tenant != "" && (control.AppCDReadRequest{App: q.App}).Valid(true) && len(q.After) <= 1536
}

// AppCDDiffQuery reads one part of an app's CD diff snapshot.
type AppCDDiffQuery struct {
	Tenant string
	Read   control.AppCDReadRequest
}

func (q AppCDDiffQuery) Valid() bool { return q.Tenant != "" && q.Read.Valid(false) }

// AppCDRegistrationQuery reads the approval registration of a CD app.
type AppCDRegistrationQuery struct {
	Tenant   string
	Approval control.AppCDApprovalRequest
}

func (q AppCDRegistrationQuery) Valid() bool { return q.Tenant != "" && q.Approval.Selection.Valid() }

// AppSourceQuery reads one part of a retained app or standalone document.
type AppSourceQuery struct {
	Tenant    string
	Selection control.AppSourceSelection
}

func (q AppSourceQuery) Valid() bool { return q.Tenant != "" && q.Selection.Valid(false) }

// AppRevisionsQuery reads one page of an app's or standalone's versions.
type AppRevisionsQuery struct {
	Tenant    string
	Selection control.AppSourceSelection
	After     string `json:",omitempty"`
}

func (q AppRevisionsQuery) Valid() bool {
	return q.Tenant != "" && q.Selection.Valid(true) && len(q.After) <= 512
}

// CDTogglePlanQuery plans pausing or resuming an app's CD.
type CDTogglePlanQuery struct {
	Tenant string
	Toggle control.CDToggleQuery
}

func (q CDTogglePlanQuery) Valid() bool { return q.Tenant != "" && q.Toggle.Valid() }

// StandaloneListQuery reads one page of a tenant's standalone containers.
type StandaloneListQuery struct {
	Tenant string
	After  string `json:",omitempty"`
}

func (q StandaloneListQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && (q.After == "" || lifecycle.ValidID(q.After))
}

// StandaloneGetQuery reads one standalone container by name.
type StandaloneGetQuery struct {
	Tenant string
	Name   string
}

func (q StandaloneGetQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && lifecycle.ValidID(q.Name)
}

// StandalonesPage is standalone rows, the cursor of the next page, the
// apps object's revision they were read at and the module epoch a change
// of one of them is signed with.
type StandalonesPage struct {
	Items        []control.StandaloneView
	Next         string `json:",omitempty"`
	RootRevision uint64
	ModuleEpoch  uint64
}

// StandalonePlanQuery plans one part of a standalone inline; Plan names the
// standalone.
type StandalonePlanQuery struct {
	Tenant string
	Plan   control.AppPlanRequest
}

func (q StandalonePlanQuery) Valid() bool { return q.Tenant != "" && q.Plan.Standalone != nil }

// AppCDFieldMethod needs Read in the tenant.
var AppCDFieldMethod = Method[AppCDFieldQuery, control.AppCDField]{Name: "app-cd-field"}

// AppCDHistoryMethod needs Read in the tenant.
var AppCDHistoryMethod = Method[AppCDHistoryQuery, control.AppCDHistoryPage]{Name: "app-cd-history"}

// AppCDDiffMethod needs Read in the tenant.
var AppCDDiffMethod = Method[AppCDDiffQuery, control.AppCDSnapshotPart]{Name: "app-cd-diff"}

// AppCDRegistrationMethod needs Read in the tenant.
var AppCDRegistrationMethod = Method[AppCDRegistrationQuery, control.AppCDApprovalRegistration]{Name: "app-cd-registration"}

// AppSourceMethod needs Read in the tenant.
var AppSourceMethod = Method[AppSourceQuery, control.AppSourcePart]{Name: "app-source"}

// AppRevisionsMethod needs Read in the tenant.
var AppRevisionsMethod = Method[AppRevisionsQuery, control.AppRevisionsPage]{Name: "app-revisions"}

// CDTogglePlanMethod: control.Policy.PlanCDToggle checks the authority.
var CDTogglePlanMethod = Method[CDTogglePlanQuery, control.CDTogglePlan]{Name: "app-cd-toggle-plan"}

// StandaloneListMethod needs Read in the tenant.
var StandaloneListMethod = Method[StandaloneListQuery, StandalonesPage]{Name: "standalone-list"}

// StandaloneGetMethod needs Read in the tenant.
var StandaloneGetMethod = Method[StandaloneGetQuery, StandalonesPage]{Name: "standalone-get"}

// StandalonePlanMethod needs Deploy in the tenant.
var StandalonePlanMethod = Method[StandalonePlanQuery, control.AppPlanPart]{Name: "standalone-plan"}
