// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// ImageUsagesQuery pages the tenant's workloads that use the selected
// images.
type ImageUsagesQuery struct {
	Tenant string
	Query  control.ImageUsageQuery
	After  string `json:",omitempty"`
}

func (q ImageUsagesQuery) Valid() bool {
	if q.After != "" {
		if _, _, err := control.ImageUsagesCursor(q.After); err != nil {
			return false
		}
	}
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid()
}

// ImageUsagesMethod needs the tenant's Read or ManageRegistry.
var ImageUsagesMethod = Method[ImageUsagesQuery, control.ImageUsagesPage]{Name: "image-usages"}
