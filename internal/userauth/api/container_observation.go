// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/containerops"
)

// R09 bundle 5c: container-observe (devel/refactor/09-request-reply-union.md).

// ContainerObserveQuery reads one bounded observation of a tenant container.
type ContainerObserveQuery struct {
	Tenant string
	Query  containerops.Query
}

func (q ContainerObserveQuery) Valid() bool { return q.Tenant != "" && q.Query.Validate() == nil }

// ContainerObserveReply is the observation, checked again against the latest
// committed view at ViewIndex; RootRevision is the catalog's at that view.
type ContainerObserveReply struct {
	Container    containerops.Result
	RootRevision uint64
	ViewIndex    uint64
}

// ContainerObserveMethod needs Read in the tenant.
var ContainerObserveMethod = Method[ContainerObserveQuery, ContainerObserveReply]{Name: "container-observe"}
