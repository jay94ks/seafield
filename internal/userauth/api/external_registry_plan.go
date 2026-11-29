// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// ExternalRegistryBindQuery asks for the change that binds an external
// source to the server that reads it.
type ExternalRegistryBindQuery struct {
	Tenant string
	Query  control.ExternalRegistryBindQuery
}

func (q ExternalRegistryBindQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid()
}

// ExternalRegistryBindPlanMethod: the policy planner authorizes the bind.
var ExternalRegistryBindPlanMethod = Method[ExternalRegistryBindQuery, control.ExternalRegistryBindPlan]{Name: "external-registry-bind-plan"}
