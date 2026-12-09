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

	"github.com/jay94ks/seafield/internal/imagebuild"
)

// imageBuildCode maps a build error to a reply code: denied, invalid,
// conflict or unavailable.
func imageBuildCode(err error) string {
	switch {
	case errors.Is(err, access.ErrDenied):
		return "denied"
	case errors.Is(err, access.ErrInvalid) || errors.Is(err, imagebuild.ErrInvalid):
		return "invalid"
	case errors.Is(err, access.ErrConflict) || errors.Is(err, imagebuild.ErrConflict) || errors.Is(err, imagebuild.ErrExpired):
		return "conflict"
	}
	return "unavailable"
}

func imageBuildError(err error) Reply { return Reply{Schema: 1, Code: imageBuildCode(err)} }

// mayRegistry says whether session may manage the tenant's registry.
func (s Service) mayRegistry(view cluster.View, session access.Session, tenant string) bool {
	return s.mayAny(view, session, tenant, access.ManageRegistry)
}

// mayReadBuilds says whether session may read the tenant's builds.
func (s Service) mayReadBuilds(view cluster.View, session access.Session, tenant string) bool {
	return s.mayAny(view, session, tenant, access.Read, access.ManageRegistry)
}

var (
	// ImageBuildJobPlanMethod needs the begin-image-build operation and the
	// tenant's ManageRegistry. A fresh report from the build server can rule
	// it out with build-disabled.
	_ = define(api.ImageBuildJobPlanMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ImageBuildJobPlanQuery) (control.ImageBuildJobPlan, string) {
		c, err := s.Policy.Catalog(view.State)
		if err != nil {
			return control.ImageBuildJobPlan{}, "unavailable"
		}
		if c.OperationAllowed(session, "begin-image-build") != nil || !s.mayRegistry(view, session, q.Tenant) {
			return control.ImageBuildJobPlan{}, "denied"
		}
		now := time.Now().Unix()
		plan, err := s.Policy.ImageBuildJobPlan(view.State, session, now, q.Tenant, q.Query)
		if err == nil && s.NodeObservations != nil {
			if reports, _, rerr := s.NodeObservations(ctx, view); rerr == nil {
				err = s.Policy.CheckBuildNode(view.State, plan.Spec.Context.Root.Node, reports, now)
			}
		}
		if errors.Is(err, control.ErrBuildDisabled) {
			return control.ImageBuildJobPlan{}, "build-disabled"
		}
		var conflict *control.BuildPlanConflict
		if errors.As(err, &conflict) {
			return control.ImageBuildJobPlan{}, refuse("conflict", conflict.Code)
		}
		if err != nil {
			return control.ImageBuildJobPlan{}, imageBuildCode(err)
		}
		return plan, "ok"
	})

	// ImageBuildsMethod needs the tenant's Read or ManageRegistry. The caches
	// part is read from the servers that hold them.
	_ = define(api.ImageBuildsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ImageBuildsQuery) (control.ImageBuildPage, string) {
		if !s.mayReadBuilds(view, session, q.Tenant) {
			return control.ImageBuildPage{}, "denied"
		}
		page, err := s.Policy.ImageBuildPage(view.State, session, time.Now().Unix(), q.Tenant, q.Query, q.After)
		if err == nil && q.Query.Part == "caches" {
			if s.ImageBuildCaches == nil {
				err = imagebuild.ErrStorage
			} else {
				page, err = s.ImageBuildCaches(ctx, session, q.Tenant, q.Query, q.After)
				if err == nil && (page.Tenant != q.Tenant || !control.ValidImageBuildCacheInventoryPage(page, q.Query, q.After, true)) {
					err = imagebuild.ErrStorage
				}
			}
		}
		if err != nil {
			return control.ImageBuildPage{}, imageBuildCode(err)
		}
		return page, "ok"
	})

	// ImageBuildCacheMethod needs the tenant's Read or ManageRegistry.
	_ = define(api.ImageBuildCacheMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ImageBuildCacheQuery) (control.ImageBuildCachePage, string) {
		if !s.mayReadBuilds(view, session, q.Tenant) {
			return control.ImageBuildCachePage{}, "denied"
		}
		read, err := s.Policy.ImageBuildCacheRead(view.State, session, time.Now().Unix(), q.Tenant, q.Query, q.After)
		if err != nil {
			return control.ImageBuildCachePage{}, imageBuildCode(err)
		}
		if s.ImageBuildCache == nil {
			return control.ImageBuildCachePage{}, "unavailable"
		}
		out, err := s.ImageBuildCache(ctx, read)
		if err != nil {
			return control.ImageBuildCachePage{}, imageBuildCode(err)
		}
		if !out.Valid(read) {
			return control.ImageBuildCachePage{}, "unavailable"
		}
		return out, "ok"
	})

	// ImageBuildLogsMethod needs the tenant's Read or ManageRegistry.
	_ = define(api.ImageBuildLogsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.ImageBuildLogsQuery) (control.ImageBuildLogPage, string) {
		if !s.mayReadBuilds(view, session, q.Tenant) {
			return control.ImageBuildLogPage{}, "denied"
		}
		read, err := s.Policy.ImageBuildLogRead(view.State, session, time.Now().Unix(), q.Tenant, q.Query, q.After)
		if err != nil {
			return control.ImageBuildLogPage{}, imageBuildCode(err)
		}
		if s.ImageBuildLogs == nil {
			return control.ImageBuildLogPage{}, "unavailable"
		}
		out, err := s.ImageBuildLogs(ctx, read)
		if err != nil {
			return control.ImageBuildLogPage{}, imageBuildCode(err)
		}
		if !out.Valid(read) {
			return control.ImageBuildLogPage{}, "unavailable"
		}
		return out, "ok"
	})

	// BuildContextContentMethod needs the tenant's Read or ManageRegistry.
	_ = define(api.BuildContextContentMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.BuildContextContentQuery) (control.ImageBuildContentPage, string) {
		if !s.mayReadBuilds(view, session, q.Tenant) {
			return control.ImageBuildContentPage{}, "denied"
		}
		read, err := s.Policy.ImageBuildContentRead(view.State, session, time.Now().Unix(), q.Tenant, q.Query, q.After)
		if err != nil {
			return control.ImageBuildContentPage{}, imageBuildCode(err)
		}
		if s.ImageBuildContent == nil {
			return control.ImageBuildContentPage{}, "unavailable"
		}
		out, err := s.ImageBuildContent(ctx, read)
		if err != nil {
			return control.ImageBuildContentPage{}, imageBuildCode(err)
		}
		if !out.Valid(read) {
			return control.ImageBuildContentPage{}, "unavailable"
		}
		return out, "ok"
	})

	// CheckBuildContextMethod needs the tenant's ManageRegistry.
	_ = define(api.CheckBuildContextMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.CheckBuildContextQuery) (control.ImageBuildSourceResult, string) {
		if !s.mayRegistry(view, session, q.Tenant) {
			return control.ImageBuildSourceResult{}, "denied"
		}
		read, err := s.Policy.ImageBuildSourceRead(view.State, session, time.Now().Unix(), q.Tenant, q.Query)
		if err != nil {
			return control.ImageBuildSourceResult{}, imageBuildCode(err)
		}
		if s.ImageBuildSource == nil {
			return control.ImageBuildSourceResult{}, "unavailable"
		}
		out, err := s.ImageBuildSource(ctx, read)
		if err != nil {
			return control.ImageBuildSourceResult{}, imageBuildCode(err)
		}
		if !out.Valid(read) {
			return control.ImageBuildSourceResult{}, "unavailable"
		}
		return out, "ok"
	})

	// SaveBuildGitMethod needs the tenant's ManageRegistry and the user's
	// signed proof over the plan.
	_ = define(api.SaveBuildGitMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.SaveBuildGitQuery) (imagebuild.GitSaveResponse, string) {
		if !s.mayRegistry(view, session, q.Tenant) {
			return imagebuild.GitSaveResponse{}, "denied"
		}
		call := control.ImageBuildGitCall{Session: session, Tenant: q.Tenant, Request: q.Request, At: time.Now().Unix()}
		if _, err := s.Policy.ImageBuildGitWork(view.State, call); err != nil {
			return imagebuild.GitSaveResponse{}, imageBuildCode(err)
		}
		if s.ImageBuildGit == nil {
			return imagebuild.GitSaveResponse{}, "unavailable"
		}
		out, err := s.ImageBuildGit(ctx, call)
		if err != nil {
			return imagebuild.GitSaveResponse{}, imageBuildCode(err)
		}
		if !out.Valid(call.Request) {
			return imagebuild.GitSaveResponse{}, "unavailable"
		}
		return out, "ok"
	})

	// BuildDraftMethod needs the tenant's ManageRegistry; edits also carry
	// the user's signed proof.
	_ = define(api.BuildDraftMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.BuildDraftQuery) (imagebuild.DraftResponse, string) {
		if !s.mayRegistry(view, session, q.Tenant) {
			return imagebuild.DraftResponse{}, "denied"
		}
		call := control.ImageBuildDraftCall{Session: session, Tenant: q.Tenant, Request: q.Request, At: time.Now().Unix()}
		work, err := s.Policy.ImageBuildDraftWork(view.State, call)
		if err != nil {
			return imagebuild.DraftResponse{}, imageBuildCode(err)
		}
		if s.ImageBuildDraft == nil {
			return imagebuild.DraftResponse{}, "unavailable"
		}
		out, err := s.ImageBuildDraft(ctx, call)
		if err != nil {
			return imagebuild.DraftResponse{}, imageBuildCode(err)
		}
		if !out.Valid(call.Request) || out.Scope != work.Scope {
			return imagebuild.DraftResponse{}, "unavailable"
		}
		return out, "ok"
	})

	// BuildZIPTransferMethod needs the tenant's ManageRegistry; parts carry
	// the user's signed proof.
	_ = define(api.BuildZIPTransferMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.BuildZIPTransferQuery) (control.ImageBuildIOResult, string) {
		if !s.mayRegistry(view, session, q.Tenant) {
			return control.ImageBuildIOResult{}, "denied"
		}
		if s.ImageBuildTransfer == nil {
			return control.ImageBuildIOResult{}, "unavailable"
		}
		out, err := s.ImageBuildTransfer(ctx, view, control.ImageBuildIOCall{Session: session, Tenant: q.Tenant, Request: q.Request, At: time.Now().Unix()})
		if err != nil {
			return control.ImageBuildIOResult{}, imageBuildCode(err)
		}
		return out, "ok"
	})
)
