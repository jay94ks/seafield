// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// ImageResolveQuery resolves one image reference for the tenant.
type ImageResolveQuery struct {
	Tenant string
	Query  control.ImageResolveQuery
}

func (q ImageResolveQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && q.Query.Valid() }

// ImageResolveMethod needs the tenant's Read or ManageRegistry; the source
// read can take a while, so the tenant's authority is checked again on a
// fresh view after it.
var ImageResolveMethod = Method[ImageResolveQuery, control.ImageResolveResult]{Name: "image-resolve"}
