// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/imagebuild"
)

// ImageBuildJobPlanQuery plans one build job of a saved context version.
type ImageBuildJobPlanQuery struct {
	Tenant string
	Query  control.ImageBuildJobQuery
}

func (q ImageBuildJobPlanQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid()
}

// ImageBuildsQuery pages one part of the tenant's build metadata.
type ImageBuildsQuery struct {
	Tenant string
	Query  control.ImageBuildQuery
	After  string `json:",omitempty"`
}

func (q ImageBuildsQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid() && len(q.After) <= 512
}

// ImageBuildCacheQuery pages one server's build cache usage.
type ImageBuildCacheQuery struct {
	Tenant string
	Query  imagebuild.CacheQuery
	After  string `json:",omitempty"`
}

func (q ImageBuildCacheQuery) Valid() bool {
	_, _, _, _, err := control.ImageBuildCacheOffset(q.After)
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid() && err == nil
}

// ImageBuildLogsQuery pages one build job's log. A tail read has no cursor.
type ImageBuildLogsQuery struct {
	Tenant string
	Query  imagebuild.LogQuery
	After  string `json:",omitempty"`
}

func (q ImageBuildLogsQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid() && !(q.Query.Tail && q.After != "") && len(q.After) <= 512
}

// BuildContextContentQuery pages one directory or file of a build context.
type BuildContextContentQuery struct {
	Tenant string
	Query  imagebuild.ContentQuery
	After  string `json:",omitempty"`
}

func (q BuildContextContentQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid() && len(q.After) <= 512
}

// CheckBuildContextQuery inspects a build context's source.
type CheckBuildContextQuery struct {
	Tenant string
	Query  control.ImageBuildSourceQuery
}

func (q CheckBuildContextQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid()
}

// SaveBuildGitQuery saves, or reads the result of saving, a Git context.
type SaveBuildGitQuery struct {
	Tenant  string
	Request imagebuild.GitSaveRequest
}

func (q SaveBuildGitQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Request.Valid()
}

// BuildDraftQuery reads or edits a build context draft.
type BuildDraftQuery struct {
	Tenant  string
	Request imagebuild.DraftRequest
}

func (q BuildDraftQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Request.Valid()
}

// BuildZIPTransferQuery sends one part of, or seals, a build ZIP upload.
type BuildZIPTransferQuery struct {
	Tenant  string
	Request imagebuild.Transfer
}

func (q BuildZIPTransferQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Request.Valid()
}

// ImageBuildJobPlanMethod needs the begin-image-build operation and the
// tenant's ManageRegistry. A fresh report from the build server can rule
// it out with build-disabled.
var ImageBuildJobPlanMethod = Method[ImageBuildJobPlanQuery, control.ImageBuildJobPlan]{Name: "image-build-job-plan"}

// ImageBuildsMethod needs the tenant's Read or ManageRegistry. The caches
// part is read from the servers that hold them.
var ImageBuildsMethod = Method[ImageBuildsQuery, control.ImageBuildPage]{Name: "image-builds"}

// ImageBuildCacheMethod needs the tenant's Read or ManageRegistry.
var ImageBuildCacheMethod = Method[ImageBuildCacheQuery, control.ImageBuildCachePage]{Name: "image-build-cache"}

// ImageBuildLogsMethod needs the tenant's Read or ManageRegistry.
var ImageBuildLogsMethod = Method[ImageBuildLogsQuery, control.ImageBuildLogPage]{Name: "image-build-logs"}

// BuildContextContentMethod needs the tenant's Read or ManageRegistry.
var BuildContextContentMethod = Method[BuildContextContentQuery, control.ImageBuildContentPage]{Name: "build-context-content"}

// CheckBuildContextMethod needs the tenant's ManageRegistry.
var CheckBuildContextMethod = Method[CheckBuildContextQuery, control.ImageBuildSourceResult]{Name: "check-build-context"}

// SaveBuildGitMethod needs the tenant's ManageRegistry and the user's
// signed proof over the plan.
var SaveBuildGitMethod = Method[SaveBuildGitQuery, imagebuild.GitSaveResponse]{Name: "save-build-git"}

// BuildDraftMethod needs the tenant's ManageRegistry; edits also carry
// the user's signed proof.
var BuildDraftMethod = Method[BuildDraftQuery, imagebuild.DraftResponse]{Name: "build-draft"}

// BuildZIPTransferMethod needs the tenant's ManageRegistry; parts carry
// the user's signed proof.
var BuildZIPTransferMethod = Method[BuildZIPTransferQuery, control.ImageBuildIOResult]{Name: "build-zip-transfer"}
