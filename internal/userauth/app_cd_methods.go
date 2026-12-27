// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"cmp"
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// cdReadCode maps a CD read error to a refusal code.
func cdReadCode(err error) string {
	switch {
	case errors.Is(err, access.ErrDenied):
		return "denied"
	case errors.Is(err, access.ErrInvalid):
		return "invalid"
	case errors.Is(err, access.ErrConflict):
		return "conflict"
	}
	return "unavailable"
}

// appSourceCode maps an app source read error to a refusal code.
func appSourceCode(err error) string {
	switch {
	case errors.Is(err, control.ErrAppSourceUnavailable):
		return "original-not-retained"
	case errors.Is(err, control.ErrAppSourceReclaimed):
		return "version-reclaimed"
	case errors.Is(err, control.ErrAppSourceSection):
		return "section-unavailable"
	case errors.Is(err, access.ErrConflict):
		return "conflict"
	case errors.Is(err, access.ErrDenied), errors.Is(err, access.ErrInvalid):
		return "denied"
	}
	return "unavailable"
}

var (
	// AppCDFieldMethod needs Read in the tenant.
	_ = define(api.AppCDFieldMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppCDFieldQuery) (control.AppCDField, string) {
		c, code := s.authorize(view, session, q.Tenant, access.Read, false)
		if code != "ok" {
			return control.AppCDField{}, code
		}
		field, err := s.Policy.AppDeliveryField(view.State, c, session.User, q.Tenant, q.Field)
		if err != nil {
			return control.AppCDField{}, planCode(err)
		}
		return field, "ok"
	})

	// AppCDHistoryMethod needs Read in the tenant.
	_ = define(api.AppCDHistoryMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppCDHistoryQuery) (control.AppCDHistoryPage, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return control.AppCDHistoryPage{}, code
		}
		page, err := s.Policy.AppDeliveryHistory(view.State, session, time.Now().Unix(), q.Tenant, control.AppCDReadRequest{App: q.App}, q.After)
		if err != nil {
			return control.AppCDHistoryPage{}, cdReadCode(err)
		}
		return page, "ok"
	})

	// AppCDDiffMethod needs Read in the tenant.
	_ = define(api.AppCDDiffMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppCDDiffQuery) (control.AppCDSnapshotPart, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return control.AppCDSnapshotPart{}, code
		}
		part, err := s.Policy.AppDeliveryDiff(view.State, session, time.Now().Unix(), q.Tenant, q.Read)
		if err != nil {
			return control.AppCDSnapshotPart{}, cdReadCode(err)
		}
		return part, "ok"
	})

	// AppCDRegistrationMethod needs Read in the tenant.
	_ = define(api.AppCDRegistrationMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppCDRegistrationQuery) (control.AppCDApprovalRegistration, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return control.AppCDApprovalRegistration{}, code
		}
		registration, err := s.Policy.AppDeliveryApprovalRegistration(view.State, session, time.Now().Unix(), q.Tenant, q.Approval)
		if err != nil {
			return control.AppCDApprovalRegistration{}, planCode(err)
		}
		return registration, "ok"
	})

	// AppSourceMethod needs Read in the tenant.
	_ = define(api.AppSourceMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.AppSourceQuery) (control.AppSourcePart, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return control.AppSourcePart{}, code
		}
		part, err := s.Policy.AppSource(view.State, session, time.Now().Unix(), q.Tenant, q.Selection)
		if err != nil {
			return control.AppSourcePart{}, appSourceCode(err)
		}
		return part, "ok"
	})

	// AppRevisionsMethod needs Read in the tenant.
	_ = define(api.AppRevisionsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.AppRevisionsQuery) (control.AppRevisionsPage, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Read, false); code != "ok" {
			return control.AppRevisionsPage{}, code
		}
		page, err := s.Policy.AppRevisions(view.State, session, time.Now().Unix(), q.Tenant, q.Selection, q.After)
		if err != nil {
			if errors.Is(err, access.ErrDenied) {
				// The session may read the tenant: what is left is no such app.
				refuseBecause(ctx, api.Refusal{Code: api.RefuseNotFound, Reason: "this tenant has no such app with a history (sfcli app list)", Target: &api.RefusalTarget{Tenant: q.Tenant, Kind: "app", Name: cmp.Or(q.Selection.App, q.Selection.Standalone)}})
			}
			return control.AppRevisionsPage{}, appSourceCode(err)
		}
		return page, "ok"
	})

	// CDTogglePlanMethod: control.Policy.PlanCDToggle checks the authority.
	_ = define(api.CDTogglePlanMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.CDTogglePlanQuery) (control.CDTogglePlan, string) {
		plan, err := s.Policy.PlanCDToggle(view.State, session, time.Now().Unix(), q.Tenant, q.Toggle)
		switch {
		case err == nil:
			return plan, "ok"
		case errors.Is(err, access.ErrDenied):
			return control.CDTogglePlan{}, "denied"
		case errors.Is(err, access.ErrConflict):
			return control.CDTogglePlan{}, "conflict"
		}
		return control.CDTogglePlan{}, "unavailable"
	})

	// StandaloneListMethod needs Read in the tenant.
	_ = define(api.StandaloneListMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.StandaloneListQuery) (api.StandalonesPage, string) {
		return s.standalonePage(view, session, q.Tenant, "", q.After)
	})

	// StandaloneGetMethod needs Read in the tenant.
	_ = define(api.StandaloneGetMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.StandaloneGetQuery) (api.StandalonesPage, string) {
		return s.standalonePage(view, session, q.Tenant, q.Name, "")
	})

	// StandalonePlanMethod needs Deploy in the tenant.
	_ = define(api.StandalonePlanMethod, false, func(_ context.Context, s Service, view cluster.View, session access.Session, q api.StandalonePlanQuery) (control.AppPlanPart, string) {
		if _, code := s.authorize(view, session, q.Tenant, access.Deploy, false); code != "ok" {
			return control.AppPlanPart{}, code
		}
		part, err := s.Policy.PlanAppWith(view.State, session, time.Now().Unix(), q.Tenant, q.Plan, s.appPlanOptions())
		if err != nil {
			return control.AppPlanPart{}, planRefusal(err)
		}
		return part, "ok"
	})
)

func (s Service) standalonePage(view cluster.View, session access.Session, tenant, name, after string) (api.StandalonesPage, string) {
	if _, code := s.authorize(view, session, tenant, access.Read, false); code != "ok" {
		return api.StandalonesPage{}, code
	}
	rows, next, err := s.Policy.StandalonePage(view.State, session, time.Now().Unix(), tenant, name, after)
	if err != nil {
		return api.StandalonesPage{}, planCode(err)
	}
	return api.StandalonesPage{Items: rows, Next: next, RootRevision: view.State.Object(control.AppsKey).Revision, ModuleEpoch: max(view.State.ModuleEpoch(), 1)}, "ok"
}
